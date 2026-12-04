package infrastructure

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/domain/repository"
)

func TestRacingMariaDBConfirmation(t *testing.T) {
	checkRacingMariaDBConfirmation(t, "SFS_RACING_TEST_DSN", racing.LegacyMasterVersion)
}

func TestRacingMariaDBV9Confirmation(t *testing.T) {
	checkRacingMariaDBConfirmation(t, "SFS_RACING_V9_TEST_DSN", racing.V9MasterVersion)
}

func checkRacingMariaDBConfirmation(t *testing.T, envName, masterVersion string) {
	t.Helper()
	dsn := os.Getenv(envName)
	if dsn == "" {
		t.Skipf("set %s to an empty, disposable schema", envName)
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal("invalid SFS_RACING_TEST_DSN")
	}
	defer db.Close()
	store := NewRacingRepository(db)
	ctx := t.Context()
	if _, err := store.Master(ctx); !errors.Is(err, repository.ErrRacingMasterMissing) {
		t.Fatalf("expected empty racing master, got %v", err)
	}
	if history, err := store.RecentSchedules(ctx); err != nil || len(history) != 0 {
		t.Fatalf("expected empty racing history, got %d weeks, %v", len(history), err)
	}
	master, err := racing.GenerateMasterVersion(1, masterVersion)
	if err != nil {
		t.Fatal(err)
	}
	invalidMaster, err := racing.GenerateMaster(2)
	if err != nil {
		t.Fatal(err)
	}
	invalidMaster.Horses = invalidMaster.Horses[:39]
	if err := store.Initialize(ctx, invalidMaster); err == nil {
		t.Fatal("invalid master was persisted")
	}
	assertRacingConcurrentInsert(t, repository.ErrRacingMasterExists, func() error {
		return store.Initialize(ctx, master)
	})
	storedMaster, err := store.Master(ctx)
	if err != nil || !reflect.DeepEqual(storedMaster, master) {
		t.Fatalf("master round trip failed: %v", err)
	}

	week := racing.WeekStart(time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC))
	first, err := racing.GenerateScheduleVersion(ctx, master, week, 10, nil, racing.LegacyScheduleVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	invalidWeek := first
	invalidWeek.Races = invalidWeek.Races[:13]
	if err := store.Confirm(ctx, invalidWeek, time.Time{}); err == nil {
		t.Fatal("incomplete schedule was persisted")
	}
	assertRacingConcurrentInsert(t, repository.ErrRacingWeekExists, func() error {
		return store.Confirm(ctx, first, time.Time{})
	})

	history, err := store.RecentSchedules(ctx)
	if err != nil || len(history) != 1 || !history[0].Week.Equal(week) || len(history[0].Races) != 14 {
		t.Fatalf("expected one complete week: %d weeks, %v", len(history), err)
	}
	next, err := racing.GenerateScheduleVersion(ctx, master, week.AddDate(0, 0, 7), 20, history, racing.OptimizedScheduleVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Confirm(ctx, next, time.Time{}); !errors.Is(err, repository.ErrRacingHistoryChanged) {
		t.Fatalf("stale history: got %v", err)
	}
	gap := next
	gap.Week = week.AddDate(0, 0, 14)
	if err := store.Confirm(ctx, gap, week); !errors.Is(err, repository.ErrRacingNonconsecutiveWeek) {
		t.Fatalf("nonconsecutive week: got %v", err)
	}
	unknown := next
	unknown.Version = "unknown"
	if err := store.Confirm(ctx, unknown, week); err == nil {
		t.Fatal("unknown schedule version was persisted")
	}
	assertRacingConcurrentInsert(t, repository.ErrRacingWeekExists, func() error {
		return store.Confirm(ctx, next, week)
	})
	history, err = store.RecentSchedules(ctx)
	if err != nil || len(history) != 2 {
		t.Fatalf("week round trip failed: %d weeks, %v", len(history), err)
	}
	// Compare serialized snapshots because SQL/JSON decoding may use a
	// different time.Location even when the original timestamps are preserved.
	for i, want := range []racing.Schedule{first, next} {
		actual, err := json.Marshal(history[i])
		if err != nil {
			t.Fatal(err)
		}
		expected, err := json.Marshal(want)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(actual, expected) {
			t.Fatalf("saved schedule %d changed", i)
		}
	}
	third, err := racing.GenerateScheduleVersion(ctx, master, week.AddDate(0, 0, 14), 30, history, racing.V9ScheduleVersion, nil)
	if err != nil {
		t.Fatalf("generate V9 against mixed schedule history: %v", err)
	}
	if err := store.Confirm(ctx, third, week); !errors.Is(err, repository.ErrRacingHistoryChanged) {
		t.Fatalf("stale V9 generation history accepted: %v", err)
	}
	assertRacingConcurrentInsert(t, repository.ErrRacingWeekExists, func() error { return store.Confirm(ctx, third, next.Week) })
	if err := store.Confirm(ctx, third, next.Week); !errors.Is(err, repository.ErrRacingWeekExists) {
		t.Fatalf("V9 retry: %v", err)
	}
	final, err := store.RecentSchedules(ctx)
	if err != nil || len(final) != 3 {
		t.Fatalf("mixed read: %v", err)
	}
	for i, want := range []racing.Schedule{first, next, third} {
		actual, err := json.Marshal(final[i])
		if err != nil {
			t.Fatal(err)
		}
		expected, err := json.Marshal(want)
		if err != nil || !bytes.Equal(actual, expected) {
			t.Fatalf("saved version %s changed", want.Version)
		}
	}
	if _, err := racing.GenerateScheduleVersion(ctx, master, week.AddDate(0, 0, 21), 40, final, racing.V9ScheduleVersion, nil); err != nil {
		t.Fatal(err)
	}
}

func assertRacingConcurrentInsert(t *testing.T, expectedDuplicate error, insert func() error) {
	t.Helper()
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			results <- insert()
		}()
	}
	close(start)
	var successes, duplicates int
	for range 2 {
		err := <-results
		switch {
		case err == nil:
			successes++
		case errors.Is(err, expectedDuplicate):
			duplicates++
		default:
			t.Errorf("unexpected concurrent result: %v", err)
		}
	}
	if successes != 1 || duplicates != 1 {
		t.Fatalf("got %d successes and %d duplicates", successes, duplicates)
	}
}
