package racing

import (
	"context"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestScheduleHistoryAndReproducibility(t *testing.T) {
	master, err := GenerateMaster(42)
	if err != nil {
		t.Fatal(err)
	}
	week := time.Date(2026, 12, 7, 0, 0, 0, 0, jst)
	first, err := GenerateSchedule(context.Background(), master, week, 8, nil)
	if err != nil {
		t.Fatal(err)
	}
	again, err := GenerateSchedule(context.Background(), master, week, 8, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, again) {
		t.Fatal("schedule differs for same seed")
	}
	if err := ValidateSchedule(master, first, nil); err != nil {
		t.Fatal(err)
	}
	next, err := GenerateSchedule(context.Background(), master, week.AddDate(0, 0, 7), 9, []Schedule{first})
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateSchedule(master, next, []Schedule{first}); err != nil {
		t.Fatal(err)
	}
	// An actual late Sunday start forbids a Monday midday start.
	horseID := next.Races[0].Entries[0].HorseID
	history := []Schedule{{Races: []Race{{Start: week.AddDate(0, 0, 6).Add(21 * time.Hour), Entries: []Entry{{HorseID: horseID}}}}}}
	if err := ValidateSchedule(master, next, history); err == nil || !strings.Contains(err.Error(), "rest interval") {
		t.Fatalf("expected rest violation, got %v", err)
	}
	// Reusing a horse within a race must be rejected independently of timing.
	next.Races[0].Entries[1].HorseID = horseID
	if err := ValidateSchedule(master, next, nil); err == nil {
		t.Fatal("accepted duplicate horse")
	}

}

func TestInvalidWeekAndCancellation(t *testing.T) {
	m, err := GenerateMaster(10)
	if err != nil {
		t.Fatal(err)
	}
	week := time.Date(2026, 12, 7, 0, 0, 0, 0, jst)
	if _, err = GenerateSchedule(context.Background(), m, week.Add(time.Hour), 1, nil); err == nil {
		t.Fatal("accepted invalid week")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = GenerateSchedule(ctx, m, week, 1, nil); err != context.Canceled {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestImpossibleFieldsCancelAfterRetries(t *testing.T) {
	master := Master{Horses: []Horse{{ID: 1, Division: 1, Sex: "male"}}, Courses: []Course{{ID: 1, Direction: "left", Distances: []int{1600}}}}
	week := time.Date(2026, 12, 7, 0, 0, 0, 0, jst)
	got, err := GenerateSchedule(context.Background(), master, week, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, race := range got.Races {
		if !race.Cancelled || len(race.Entries) != 0 {
			t.Fatalf("expected cancelled empty field, got %+v", race)
		}
	}
	if err := ValidateSchedule(master, got, nil); err != nil {
		t.Fatal(err)
	}
}

func TestD1OnlyRemainsASelectableCandidate(t *testing.T) {
	master := Master{Courses: []Course{{ID: 1, Direction: "left", Distances: []int{1600}}}}
	for i := 1; i <= 16; i++ {
		master.Horses = append(master.Horses, Horse{ID: i, Division: 1, Distance: [4]int{0, 0, 0, 0}})
	}
	for i := 17; i <= 40; i++ {
		master.Horses = append(master.Horses, Horse{ID: i, Division: 2, Distance: [4]int{0, 0, 0, 0}})
	}
	race := Race{Start: time.Date(2026, 12, 7, 12, 30, 0, 0, jst), Division: 1, CourseID: 1, Distance: 1600}
	entries, _ := selectEntries(master, race, nil, nil, rand.New(rand.NewSource(1)), false)
	if len(entries) != 8 {
		t.Fatalf("expected 8 entries, got %d", len(entries))
	}
	for _, entry := range entries {
		if entry.HorseID > 16 {
			t.Fatal("expected D1-only candidate")
		}
	}
}

func TestRaceRestUsesPublishedSlotsAndActualJSTDay(t *testing.T) {
	sunday := time.Date(2027, 1, 10, 21, 0, 0, 0, jst)
	monday := NextRaceSlot(sunday)
	tuesdayMorning := monday.AddDate(0, 0, 1)
	if !raceRestConflict(Race{Start: sunday}, Race{Start: monday}) {
		t.Fatal("ignored adjacent slots across the week boundary")
	}
	if raceRestConflict(Race{Start: monday.Add(time.Second), ScheduledStart: monday}, Race{Start: tuesdayMorning}) {
		t.Fatal("applied the old minimum elapsed time")
	}
	delayedSunday := Race{Start: sunday.Add(4 * time.Hour), ScheduledStart: sunday}
	if !raceRestConflict(delayedSunday, Race{Start: NextRaceSlot(monday)}) {
		t.Fatal("ignored same-day actual start after midnight")
	}
}
