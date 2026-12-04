package racing

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestScheduleVersionsAndSearchTrace(t *testing.T) {
	master, err := GenerateMaster(21)
	if err != nil {
		t.Fatal(err)
	}
	week := WeekStart(time.Date(2027, 1, 4, 3, 0, 0, 0, time.UTC))
	old, err := GenerateScheduleVersion(t.Context(), master, week, 40, nil, LegacyScheduleVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	history := []Schedule{old}
	for _, version := range []string{LegacyScheduleVersion, OptimizedScheduleVersion} {
		var trace ScheduleSearchTrace
		second := week.AddDate(0, 0, 7)
		plain, err := GenerateScheduleVersion(t.Context(), master, second, 41, history, version, nil)
		if err != nil {
			t.Fatal(err)
		}
		observed, err := GenerateScheduleVersion(t.Context(), master, second, 41, history, version, &trace)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(plain, observed) || observed.Version != version {
			t.Fatalf("trace changed generation for version %s", version)
		}
		if len(trace.Pools) == 0 || trace.WeeklyAttempts < 8 || trace.WeeklyAttempts > 100 || trace.LocalAttempts > 40 {
			t.Fatalf("invalid search trace for version %s", version)
		}
		if (trace.LineupAlternatives > 0) != (version == OptimizedScheduleVersion) {
			t.Fatalf("unexpected alternative search for version %s", version)
		}
		if err := ValidateSchedule(master, observed, history); err != nil {
			t.Fatal(err)
		}
	}
	unknown := old
	unknown.Version = "unknown"
	if err := ValidateSchedule(master, unknown, nil); err == nil {
		t.Fatal("unknown version accepted by validation")
	}
	if _, err := GenerateScheduleVersion(t.Context(), master, week.AddDate(0, 0, 7), 41, []Schedule{unknown}, OptimizedScheduleVersion, nil); err == nil {
		t.Fatal("unknown history accepted by generation")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := GenerateScheduleVersion(ctx, master, week, 40, nil, OptimizedScheduleVersion, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled search returned %v", err)
	}
}
