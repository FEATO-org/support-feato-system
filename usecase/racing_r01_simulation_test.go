package usecase

import (
	"fmt"
	"math/rand"
	"os"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// Use the same seeds in the Monday control and the other thirteen cohorts.
// Keep first-week statistics out of the 51-week comparison.
func TestRacingR01SeasonComparison(t *testing.T) {
	if os.Getenv("SFS_RACING_R01_SIMULATION") != "1" {
		t.Skip("set SFS_RACING_R01_SIMULATION=1 for the 52-week comparison")
	}
	for seed := int64(7301); seed <= 7303; seed++ {
		for slot := 1; slot <= 14; slot++ {
			t.Run(fmt.Sprintf("%d/slot%02d", seed, slot), func(t *testing.T) {
				t.Parallel()
				master, err := racing.GenerateMasterVersion(seed, racing.V9MasterVersion)
				if err != nil {
					t.Fatal(err)
				}
				random := rand.New(rand.NewSource(seed))
				week := racing.WeekStart(time.Date(2026, 11, 30, 3, 0, 0, 0, time.UTC))
				var history []racing.Schedule
				var recent []racingObservedWeek
				first, later := newRacingMetrics(), newRacingMetrics()
				for i := range 52 {
					schedule, err := racing.GenerateScheduleVersion(t.Context(), master, week, random.Int63(), history, racing.SlotScheduleVersion, nil)
					if err != nil {
						t.Fatalf("week %d generation: %v", i+1, err)
					}
					if err := racing.ValidateSchedule(master, schedule, history); err != nil {
						t.Fatalf("week %d validation: %v", i+1, err)
					}
					metrics := &later
					if i == 0 {
						metrics = &first
						for pos := 0; pos < slot-1; pos++ {
							schedule.Races[pos].Cancelled, schedule.Races[pos].Entries = true, nil
						}
					}
					metrics.observeEntryRules(master, schedule, history)
					recent = append(recent, metrics.observeWeek(master, seed, schedule, recent))
					history = append(history, schedule)
					if len(history) > 8 {
						history = history[1:]
					}
					if len(recent) > 8 {
						recent = recent[1:]
					}
					week = week.AddDate(0, 0, 7)
				}
				if first.RestViolations+later.RestViolations != 0 || first.EligibilityViolations+later.EligibilityViolations != 0 {
					t.Fatalf("entry/rest violations: first %d/%d later %d/%d",
						first.EligibilityViolations, first.RestViolations, later.EligibilityViolations, later.RestViolations)
				}
				t.Logf("seed=%d start=%02d first_races=%d first_division=%v later_races=%d later_division=%v later_grade=%v later_four_week=%d/%d later_identical=%d rest_violations=%d eligibility_violations=%d",
					seed, slot, first.Races, first.RaceDivisions, later.Races, later.RaceDivisions, later.GradeCounts,
					later.AllHorsesRan, later.FourWeekRuns, later.IdenticalFields, later.RestViolations, later.EligibilityViolations)
			})
		}
	}
}
