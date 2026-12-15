package infrastructure

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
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
	if r.fixtureUnmanaged {
		return r.activateLegacyFixture(ctx, week)
	}
	// The legacy CLI accepts a week alone. Keep already-confirmed retries
	// idempotent, but require the previewed slot for a new activation.
	return r.Transact(ctx, func(generic usecase.RacingFinanceTx) error {
		t := generic.(*racingFinanceTx)
		first, err := t.FirstManagedWeek()
		if err == nil && first == week {
			return nil
		}
		if err != nil && !errors.Is(err, usecase.ErrFinanceMissing) {
			return err
		}
		return usecase.ErrRacingConfirmationChanged
	})
}

func activationPreview(t *racingFinanceTx) (usecase.RacingActivation, error) {
	week := usecase.RacingFirstScheduleWeek(t.now)
	for attempt := 0; attempt < 2; attempt++ {
		schedule, err := t.Schedule(week.Format(racingDate))
		if err != nil {
			return usecase.RacingActivation{Week: week.Format(racingDate)}, err
		}
		if !schedule.Week.Equal(week) {
			return usecase.RacingActivation{}, usecase.ErrFinanceInvariant
		}
		preview, err := usecase.RacingActivationForSchedule(t.now, schedule)
		if !errors.Is(err, usecase.ErrBettingClosed) {
			return preview, err
		}
		week = week.AddDate(0, 0, 7)
	}
	return usecase.RacingActivation{}, usecase.ErrFinanceState
}

func (r *RacingFinanceRepository) PreviewRacingActivation(ctx context.Context) (out usecase.RacingActivation, err error) {
	err = r.Transact(ctx, func(generic usecase.RacingFinanceTx) error {
		t := generic.(*racingFinanceTx)
		if _, err := t.boundary(); err == nil {
			return usecase.ErrFinanceConflict
		} else if !errors.Is(err, usecase.ErrFinanceMissing) {
			return err
		}
		out, err = activationPreview(t)
		return err
	})
	return
}

func (r *RacingFinanceRepository) ConfirmRacingActivation(ctx context.Context, expected usecase.RacingActivation, actor usecase.RacingAdminActor) error {
	return r.Transact(ctx, func(generic usecase.RacingFinanceTx) error {
		t := generic.(*racingFinanceTx)
		_, replay, err := t.validateAdmin(actor, "activate", false)
		if err != nil || replay {
			return err
		}
		if _, err := t.boundary(); err == nil {
			return usecase.ErrFinanceConflict
		} else if !errors.Is(err, usecase.ErrFinanceMissing) {
			return err
		}
		preview, err := activationPreview(t)
		if errors.Is(err, usecase.ErrFinanceMissing) || errors.Is(err, usecase.ErrFinanceState) {
			return usecase.ErrRacingConfirmationChanged
		}
		if err != nil {
			return err
		}
		master, err := t.Master()
		if err != nil {
			return err
		}
		if _, err = currentOwnerRows(ctx, sqlc.New(t.tx), master); err != nil {
			return err
		}
		if preview != expected {
			return usecase.ErrRacingConfirmationChanged
		}
		var existing bool
		if err := t.tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM racing_finance_races)").Scan(&existing); err != nil {
			return err
		}
		if existing {
			return usecase.ErrFinanceConflict
		}
		schedule, err := t.Schedule(preview.Week)
		if err != nil {
			return err
		}
		if _, err := t.tx.ExecContext(ctx, `INSERT INTO racing_operations
			(id,first_week,first_slot,activated_us,activated_by) VALUES (1,?,?,?,?)`,
			preview.Week, preview.Slot, financeMicros(t.now), actor.UserID); err != nil {
			return err
		}
		for i := 0; i < preview.Skipped; i++ {
			id := usecase.FinanceRaceID(preview.Week, i+1)
			if err := t.SaveRace(usecase.FinanceRace{
				ID: id, Week: preview.Week, Slot: i + 1, State: usecase.Refunded,
				Scheduled: schedule.Races[i].Start, SettledAt: t.now, ScheduleVersion: schedule.Version,
				CancellationReason: "PRE_ACTIVATION_SKIP", PreActivationSkip: true,
			}); err != nil {
				return err
			}
		}
		loc := racing.WeekStart(t.now).Location()
		today := t.now.In(loc).Format(racingDate)
		midnight, err := time.ParseInLocation(racingDate, today, loc)
		if err != nil {
			return err
		}
		if midnight.Before(usecase.RacingLoanStart(t.now, schedule.Week, time.Time{})) {
			if err := t.InsertReceipt(usecase.FinanceReceipt{Key: "daily-skip:" + today,
				Fingerprint: fmt.Sprintf("%x", sha256.Sum256([]byte("before activation"))),
				Response:    json.RawMessage(`"before_activation"`), At: t.now}); err != nil {
				return err
			}
		}
		return t.recordManagement(actor, "activate", nil, preview)
	})
}

func (r *RacingFinanceRepository) activateLegacyFixture(ctx context.Context, week string) error {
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
		permission, err := t.RacingPermission()
		if err != nil {
			return err
		}
		out.Mode = permission.Mode
		boundary, err := t.boundary()
		if errors.Is(err, usecase.ErrFinanceMissing) {
			return nil
		}
		if err != nil {
			return err
		}
		out.FirstWeek, out.FirstSlot, out.ActivatedAt, out.FaultReason = boundary.week, boundary.slot, boundary.activated, boundary.fault
		out.Active = permission.CanCollect()
		if _, err := t.Master(); err != nil {
			return err
		}
		latest, e := t.LatestRace()
		if e != nil && !errors.Is(e, usecase.ErrFinanceMissing) {
			return e
		}
		if errors.Is(e, usecase.ErrFinanceMissing) && out.FirstSlot > 1 {
			return usecase.ErrFinanceInvariant
		}
		week, slot := out.FirstWeek, out.FirstSlot
		if e == nil {
			if latest.Week < out.FirstWeek || latest.PreActivationSkip != (latest.Week == out.FirstWeek && latest.Slot < out.FirstSlot) {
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
		missing := errors.Is(e, usecase.ErrFinanceMissing)
		day := t.now.In(racing.WeekStart(t.now).Location())
		midnight := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, day.Location())
		out.DailyPending = missing && permission.CanLend(midnight)
		if e != nil && !missing {
			return e
		}
		return nil
	}(&racingFinanceTx{tx: readTx, ctx: ctx, now: now, fixtureUnmanaged: r.fixtureUnmanaged})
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
	history, err := t.racingSchedulesThrough(latest.Week)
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
		if _, err = currentOwnerRows(ctx, sqlc.New(t.tx), master); err != nil {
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

// Read only weeks that have been managed. A preconfirmed successor must be
// validated against the actual preceding races, including a short first week.
func (t *racingFinanceTx) racingSchedulesThrough(week string) ([]racing.Schedule, error) {
	rows, err := t.tx.QueryContext(t.ctx, "SELECT snapshot FROM racing_schedules WHERE week_start<=? ORDER BY week_start DESC LIMIT 8", week)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var history []racing.Schedule
	for rows.Next() {
		var raw []byte
		var schedule racing.Schedule
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &schedule); err != nil {
			return nil, err
		}
		history = append(history, schedule)
	}
	slices.Reverse(history)
	return history, rows.Err()
}

func (t *racingFinanceTx) ValidateRacingSuccessor(schedule racing.Schedule) error {
	if t.fixtureUnmanaged {
		return nil
	}
	week := schedule.Week.Format(racingDate)
	master, history, _, err := actualScheduleInput(t, week)
	if errors.Is(err, usecase.ErrFinanceMissing) || errors.Is(err, repository.ErrRacingHistoryChanged) {
		return usecase.ErrFinanceInvariant
	}
	if err != nil {
		return err
	}
	if err := racing.ValidateSchedule(master, schedule, history); err != nil {
		return fmt.Errorf("%w: next program conflicts with actual history", usecase.ErrFinanceInvariant)
	}
	return nil
}
