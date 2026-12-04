package infrastructure

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"time"

	"github.com/FEATO-org/support-feato-system/db/sqlc"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/domain/repository"
	"github.com/FEATO-org/support-feato-system/usecase"
)

var _ usecase.RacingOperationsStore = (*RacingFinanceRepository)(nil)

func (t *racingFinanceTx) FirstManagedWeek() (string, error) {
	var week string
	err := t.tx.QueryRowContext(t.ctx, "SELECT CAST(first_week AS CHAR) FROM racing_operations WHERE id=1").Scan(&week)
	return week, financeRowError(err)
}

func (r *RacingFinanceRepository) ActivateOperations(ctx context.Context, week string) error {
	return r.Transact(ctx, func(generic usecase.RacingFinanceTx) error {
		t := generic.(*racingFinanceTx)
		first, err := t.FirstManagedWeek()
		if err == nil {
			if first == week {
				return nil
			}
			return usecase.ErrFinanceConflict
		}
		if !errors.Is(err, usecase.ErrFinanceMissing) {
			return err
		}
		start, err := time.ParseInLocation(racingDate, week, racing.WeekStart(t.now).Location())
		if err != nil || !start.Equal(racing.WeekStart(start)) || t.now.Before(start.Add(-3*time.Hour)) || !t.now.Before(start.AddDate(0, 0, 7)) {
			return usecase.ErrFinanceState
		}
		schedule, err := t.Schedule(week)
		if err != nil {
			return err
		}
		if len(schedule.Races) != 14 || schedule.Week.In(start.Location()).Format(racingDate) != week {
			return usecase.ErrFinanceInvariant
		}
		var firstID string
		err = t.tx.QueryRowContext(ctx, "SELECT id FROM racing_finance_races ORDER BY week_start,slot LIMIT 1").Scan(&firstID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil && firstID != usecase.FinanceRaceID(week, 1) {
			return usecase.ErrFinanceConflict
		}
		if errors.Is(err, sql.ErrNoRows) && !t.now.Before(schedule.Races[0].Start.Add(-5*time.Minute)) {
			return usecase.ErrFinanceState
		}
		_, err = t.tx.ExecContext(ctx, "INSERT INTO racing_operations (id,first_week,activated_us) VALUES (1,?,?)", week, financeMicros(t.now))
		return err
	})
}

func (r *RacingFinanceRepository) OperationsStatus(ctx context.Context) (out usecase.RacingOperationsStatus, err error) {
	readTx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer readTx.Rollback()
	now, err := r.clock(ctx, readTx)
	if err != nil {
		return out, err
	}
	err = func(t *racingFinanceTx) error {
		out.DatabaseTime = t.now
		out.FirstWeek, err = t.FirstManagedWeek()
		if errors.Is(err, usecase.ErrFinanceMissing) {
			err = nil
			return nil
		}
		if err != nil {
			return err
		}
		out.Active = true
		if _, err := t.Master(); err != nil {
			return err
		}
		latest, e := t.LatestRace()
		if e != nil && !errors.Is(e, usecase.ErrFinanceMissing) {
			return e
		}
		week, slot := out.FirstWeek, 1
		if e == nil {
			if latest.Week < out.FirstWeek {
				return usecase.ErrFinanceInvariant
			}
			out.LatestRace = usecase.PublicFinanceRaceFromStored(latest)
			week, slot = latest.Week, latest.Slot
			if latest.State == usecase.Settled || latest.State == usecase.Refunded {
				if slot == 14 {
					_, e = t.Receipt("weekly:" + week)
					if errors.Is(e, usecase.ErrFinanceMissing) {
						out.WeeklyPending = true
						out.WeeklyDueAt = latest.Scheduled
						if latest.SettledAt.After(out.WeeklyDueAt) {
							out.WeeklyDueAt = latest.SettledAt
						}
					} else if e != nil {
						return e
					}
					date, e := time.ParseInLocation(racingDate, week, racing.WeekStart(t.now).Location())
					if e != nil {
						return e
					}
					week, slot = date.AddDate(0, 0, 7).Format(racingDate), 1
				} else {
					slot++
				}
			}
		}
		out.NextRaceID = usecase.FinanceRaceID(week, slot)
		schedule, e := t.Schedule(week)
		if errors.Is(e, usecase.ErrFinanceMissing) {
			out.ScheduleMissing = true
		} else if e != nil {
			return e
		} else {
			if len(schedule.Races) != 14 || schedule.Week.In(racing.WeekStart(t.now).Location()).Format(racingDate) != week {
				return usecase.ErrFinanceInvariant
			}
			out.NextScheduled, out.NextCancelled = schedule.Races[slot-1].Start, schedule.Races[slot-1].Cancelled
		}
		_, e = t.Receipt("daily:" + t.now.In(racing.WeekStart(t.now).Location()).Format(racingDate))
		out.DailyPending = errors.Is(e, usecase.ErrFinanceMissing)
		if e != nil && !out.DailyPending {
			return e
		}
		return nil
	}(&racingFinanceTx{tx: readTx, ctx: ctx, now: now})
	return
}

func actualScheduleInput(t *racingFinanceTx, week string) (racing.Master, []racing.Schedule, time.Time, error) {
	var master racing.Master
	first, err := t.FirstManagedWeek()
	if err != nil {
		return master, nil, time.Time{}, err
	}
	latest, err := t.LatestRace()
	if err != nil {
		return master, nil, time.Time{}, err
	}
	if latest.Week < first || latest.Slot != 14 || (latest.State != usecase.Settled && latest.State != usecase.Refunded) {
		return master, nil, time.Time{}, usecase.ErrFinanceState
	}
	if _, err := t.Receipt("weekly:" + latest.Week); err != nil {
		return master, nil, time.Time{}, err
	}
	previous, err := time.ParseInLocation(racingDate, latest.Week, racing.WeekStart(t.now).Location())
	if err != nil || previous.AddDate(0, 0, 7).Format(racingDate) != week {
		return master, nil, time.Time{}, usecase.ErrFinanceState
	}
	master, err = t.Master()
	if err != nil {
		return master, nil, time.Time{}, err
	}
	history, err := recentSchedules(t.ctx, sqlc.New(t.tx))
	if err != nil {
		return master, nil, time.Time{}, err
	}
	if len(history) == 0 || !history[len(history)-1].Week.Equal(previous) {
		return master, nil, time.Time{}, repository.ErrRacingHistoryChanged
	}
	for i := range history {
		key := history[i].Week.In(racing.WeekStart(t.now).Location()).Format(racingDate)
		if key < first {
			history[i].Races = nil
			continue
		}
		if len(history[i].Races) != 14 {
			return master, nil, time.Time{}, usecase.ErrFinanceInvariant
		}
		for j := range history[i].Races {
			race, err := t.Race(usecase.FinanceRaceID(key, j+1))
			if err != nil {
				return master, nil, time.Time{}, err
			}
			switch race.State {
			case usecase.Refunded:
				history[i].Races[j].Cancelled, history[i].Races[j].Entries = true, nil
			case usecase.Settled:
				if race.Input == nil || race.Result == nil || race.ActualStart.IsZero() {
					return master, nil, time.Time{}, usecase.ErrFinanceInvariant
				}
				history[i].Races[j] = race.Input.Race
				history[i].Races[j].ScheduledStart = race.Scheduled
				history[i].Races[j].Start = race.ActualStart
			default:
				return master, nil, time.Time{}, usecase.ErrFinanceState
			}
		}
	}
	return master, history, previous, nil
}

func (r *RacingFinanceRepository) ActualScheduleInput(ctx context.Context, week string) (master racing.Master, history []racing.Schedule, previous time.Time, err error) {
	err = r.Transact(ctx, func(generic usecase.RacingFinanceTx) error {
		master, history, previous, err = actualScheduleInput(generic.(*racingFinanceTx), week)
		return err
	})
	return
}

func (r *RacingFinanceRepository) ConfirmActualSchedule(ctx context.Context, schedule racing.Schedule, previous time.Time, expected []racing.Schedule) error {
	return r.Transact(ctx, func(generic usecase.RacingFinanceTx) error {
		t := generic.(*racingFinanceTx)
		week := schedule.Week.In(racing.WeekStart(t.now).Location()).Format(racingDate)
		if _, err := t.Schedule(week); err == nil {
			return repository.ErrRacingWeekExists
		} else if !errors.Is(err, usecase.ErrFinanceMissing) {
			return err
		}
		master, history, current, err := actualScheduleInput(t, week)
		if err != nil {
			return err
		}
		if !current.Equal(previous) || !reflect.DeepEqual(expected, history) {
			return repository.ErrRacingHistoryChanged
		}
		if err := racing.ValidateSchedule(master, schedule, history); err != nil {
			return err
		}
		raw, err := json.Marshal(schedule)
		if err != nil {
			return err
		}
		_, err = t.tx.ExecContext(ctx, "INSERT INTO racing_schedules (week_start,master_id,generation_version,generation_seed,snapshot) VALUES (?,1,?,?,?)", week, schedule.Version, schedule.Seed, raw)
		if duplicateKey(err) {
			return repository.ErrRacingWeekExists
		}
		return err
	})
}
