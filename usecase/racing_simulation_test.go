package usecase

import (
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

func TestRacingMetricsCountEligibilityAndRestSeparately(t *testing.T) {
	week := racing.WeekStart(time.Date(2027, 1, 4, 3, 0, 0, 0, time.UTC))
	master := racing.Master{Horses: []racing.Horse{
		{ID: 1, Division: 1, Sex: "female"},
		{ID: 2, Division: 2, Sex: "male"},
	}}
	history := []racing.Schedule{{Races: []racing.Race{{
		Start: week.Add(-3 * time.Hour), Entries: []racing.Entry{{HorseID: 1}},
	}}}}
	schedule := racing.Schedule{Races: []racing.Race{{
		Start: week.Add(12*time.Hour + 30*time.Minute), Division: 2, FilliesOnly: true,
		Entries: []racing.Entry{{HorseID: 1}, {HorseID: 2}},
	}, {
		Start: week.Add(21 * time.Hour), Division: 2, Cancelled: true,
	}}}
	metrics := newRacingMetrics()
	metrics.observeEntryRules(master, schedule, history)
	if metrics.EligibilityViolations != 2 || metrics.RestViolations != 1 {
		t.Fatalf("got %d eligibility and %d rest violations", metrics.EligibilityViolations, metrics.RestViolations)
	}
	metrics.observeWeek(master, 1, schedule, nil)
	if metrics.Races != 1 || metrics.CancelledSlots != 1 || metrics.FullWeeks != 0 {
		t.Fatalf("got %d races, %d cancellations and %d full weeks", metrics.Races, metrics.CancelledSlots, metrics.FullWeeks)
	}
}
