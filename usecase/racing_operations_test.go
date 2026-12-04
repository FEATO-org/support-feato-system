package usecase

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

type operationsStatusFixture struct {
	RacingOperationsStore
	status RacingOperationsStatus
}

func (f operationsStatusFixture) OperationsStatus(context.Context) (RacingOperationsStatus, error) {
	return f.status, nil
}

type unexpectedFinanceTransaction struct{ called bool }

func (f *unexpectedFinanceTransaction) Transact(context.Context, func(RacingFinanceTx) error) error {
	f.called = true
	return ErrFinanceInvariant
}

func TestOperationsDoesNotOriginateBeforeManagedWeek(t *testing.T) {
	first, err := financeWeek("2028-02-28")
	if err != nil {
		t.Fatal(err)
	}
	finance := &unexpectedFinanceTransaction{}
	fixture := operationsStatusFixture{status: RacingOperationsStatus{
		Active: true, FirstWeek: "2028-02-28", DatabaseTime: first.Add(-time.Hour),
		NextRaceID: "2028-02-28/01", NextScheduled: first.Add(12*time.Hour + 30*time.Minute), DailyPending: true,
		LatestRace: PublicFinanceRace{ID: "2028-02-28/01", State: BettingOpen, Cutoff: first.Add(12*time.Hour + 25*time.Minute)},
	}}
	operations := NewRacingOperations(fixture, NewRacingFinance(finance))
	if _, err := operations.Reconcile(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if finance.called {
		t.Fatal("issued finance transaction before managed week")
	}
}

func TestOperationsWaitsForFinalScheduledTime(t *testing.T) {
	week, err := financeWeek("2028-02-28")
	if err != nil {
		t.Fatal(err)
	}
	final := week.AddDate(0, 0, 6).Add(21 * time.Hour)
	finance := &unexpectedFinanceTransaction{}
	fixture := operationsStatusFixture{status: RacingOperationsStatus{
		Active: true, FirstWeek: "2028-02-28", DatabaseTime: final.Add(-time.Nanosecond),
		LatestRace: PublicFinanceRace{ID: "2028-02-28/14", State: Refunded}, WeeklyPending: true, WeeklyDueAt: final,
	}}
	operations := NewRacingOperations(fixture, NewRacingFinance(finance))
	if _, err := operations.Reconcile(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if finance.called {
		t.Fatal("settled week before final scheduled time")
	}
}

type startValidationFixture struct {
	RacingFinanceTx
	now          time.Time
	master       racing.Master
	schedule     racing.Schedule
	followingErr error
	previous     map[int]time.Time
}

func (f startValidationFixture) Now() time.Time                 { return f.now }
func (f startValidationFixture) Master() (racing.Master, error) { return f.master, nil }
func (f startValidationFixture) PreviousStarts([]int) (map[int]time.Time, error) {
	return f.previous, nil
}
func (f startValidationFixture) Race(id string) (FinanceRace, error) {
	if id == FinanceRaceID(f.schedule.Week.Format(financeDate), 1) {
		return FinanceRace{State: Refunded}, nil
	}
	return FinanceRace{}, ErrFinanceMissing
}
func (f startValidationFixture) Schedule(week string) (racing.Schedule, error) {
	if week == f.schedule.Week.Format(financeDate) {
		return f.schedule, nil
	}
	return racing.Schedule{}, f.followingErr
}

func TestLateStartChecksAllConfirmedSlotsAndDependencies(t *testing.T) {
	week, err := financeWeek("2028-02-28")
	if err != nil {
		t.Fatal(err)
	}
	master, err := racing.GenerateMasterVersion(41, racing.V9MasterVersion)
	if err != nil {
		t.Fatal(err)
	}
	schedule, err := racing.GenerateScheduleVersion(t.Context(), master, week, 42, nil, racing.V9ScheduleVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	fixture := startValidationFixture{now: schedule.Races[0].Start.Add(time.Second), master: master, schedule: schedule, followingErr: ErrFinanceMissing}
	service := NewRacingFinanceWithSeedSource(nil, true, func() (int64, error) { return 99, nil })
	race := FinanceRace{ID: FinanceRaceID(week.Format(financeDate), 1), Week: week.Format(financeDate), Slot: 1, Scheduled: schedule.Races[0].Start, ScheduleVersion: schedule.Version}
	if err := service.freezeRace(fixture, &race, schedule.Races[0]); err != nil {
		t.Fatal(err)
	}
	fixture.schedule.Races = append([]racing.Race(nil), schedule.Races...)
	fixture.schedule.Races[2].Entries = append([]racing.Entry(nil), schedule.Races[2].Entries...)
	// The next afternoon is less than 24 hours away and has an intervening slot.
	fixture.schedule.Races[2].Entries[0].HorseID = race.Input.Entries[0].Horse.ID
	if err := validateStart(fixture, race); err != nil {
		t.Fatalf("non-adjacent slot rejected: %v", err)
	}
	night := FinanceRace{ID: FinanceRaceID(week.Format(financeDate), 2), Week: week.Format(financeDate), Slot: 2, Scheduled: schedule.Races[1].Start, ScheduleVersion: schedule.Version}
	fixture.now = night.Scheduled.Add(4 * time.Hour)
	if err := service.freezeRace(fixture, &night, schedule.Races[1]); err != nil {
		t.Fatal(err)
	}
	// Slot 4 is not adjacent to slot 2, but shares the delayed start's day.
	fixture.schedule.Races[3].Entries = append([]racing.Entry(nil), schedule.Races[3].Entries...)
	fixture.schedule.Races[3].Entries[0].HorseID = night.Input.Entries[0].Horse.ID
	if err := validateStart(fixture, night); !errors.Is(err, ErrRaceCannotStart) {
		t.Fatalf("cross-midnight same-day start: %v", err)
	}
	fixture.now = race.Scheduled.Add(time.Second)
	dependencyErr := errors.New("schedule unavailable")
	fixture.followingErr = dependencyErr
	if err := validateStart(fixture, race); !errors.Is(err, dependencyErr) {
		t.Fatalf("dependency failure: %v", err)
	}
	fixture.followingErr = ErrFinanceMissing
	fixture.schedule = schedule
	fixture.previous = map[int]time.Time{race.Input.Entries[0].Horse.ID: week.Add(-48 * time.Hour)}
	if err := validateStart(fixture, race); !errors.Is(err, ErrRaceCannotStart) {
		t.Fatalf("changed previous-start history: %v", err)
	}
}
