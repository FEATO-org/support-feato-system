package usecase

import (
	"context"
	"math"
	"reflect"
	"testing"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

func TestEngineBalanceDiagnostics(t *testing.T) {
	options := EngineSimulationOptions{Seed: 12, Weeks: 2, Races: 100, Comparisons: 30, Diagnostics: true, ConfigVersion: "1"}
	report, err := SimulateRacingEngine(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	again, err := SimulateRacingEngine(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(report, again) {
		t.Fatal("diagnostics do not replay")
	}
	d := report.Diagnostics
	if d == nil || d.ScheduleFields != report.Schedule.Races || d.UniqueEntrantFields > d.ScheduleFields ||
		d.UniqueConditionFields > d.ScheduleFields || d.UniqueEntrantFields > d.UniqueConditionFields {
		t.Fatalf("incorrect independent counts: %+v", d)
	}
	races := 0
	for n, sample := range d.FieldTargets {
		races += sample.Races
		totalStarts, wins := 0, 0
		weightedTarget := 0.0
		for i := 0; i < 4; i++ {
			totalStarts += sample.Starts[i]
			wins += sample.Wins[i]
			weightedTarget += float64(sample.Starts[i]) * sample.Targets[i]
		}
		if totalStarts != sample.Races*n || wins != sample.Races || math.Abs(weightedTarget-float64(wins)) > 1e-8 {
			t.Fatalf("normalization field=%d starts=%d wins=%d expected=%d target=%f", n, totalStarts, wins, sample.Races, weightedTarget)
		}
	}
	if races != options.Races {
		t.Fatalf("got %d races", races)
	}
	for _, name := range []string{"trait/timing", "trait/early"} {
		comp := report.Comparisons[name]
		pairs := 0
		changed := 0
		for _, v := range comp.Context {
			pairs += v.Pairs
			changed += v.ChangedTiming
			transitions := 0
			for from := range v.TimingTransitions {
				for to, count := range v.TimingTransitions[from] {
					if from != to {
						transitions += count
					}
				}
			}
			if v.BaselineTiming[0]+v.BaselineTiming[1]+v.BaselineTiming[2] != v.Pairs ||
				v.VariantTiming[0]+v.VariantTiming[1]+v.VariantTiming[2] != v.Pairs ||
				v.ChangedTiming != transitions {
				t.Fatalf("%s: missing timing event", name)
			}
		}
		if pairs != options.Comparisons || comp.Activation == nil ||
			comp.Activation.ChangedConditions != 0 || comp.Activation.ChangedResults != changed {
			t.Fatalf("%s: contexts=%d timing changes=%d activation=%+v", name, pairs, changed, comp.Activation)
		}
	}
}

func TestEngineBalanceRejectsUnknownVersionWithoutRaces(t *testing.T) {
	_, err := SimulateRacingEngine(t.Context(), EngineSimulationOptions{Weeks: 1, ConfigVersion: "unknown"})
	if err == nil {
		t.Fatal("accepted unknown configuration for an empty run")
	}
}

func TestEngineBalanceUpsetRecordsRatingAndMargin(t *testing.T) {
	a := racing.EngineEntry{
		Horse:     racing.Horse{ID: 1, Division: 1, Abilities: [5]int{65, 65, 65, 65, 65}, Turf: 3},
		Condition: racing.ConditionNormal,
	}
	b := racing.EngineEntry{
		Horse:     racing.Horse{ID: 2, Division: 2, Abilities: [5]int{60, 60, 60, 60, 60}, Turf: 3, Distance: [4]int{4, 0, 0, 0}},
		Condition: racing.ConditionNormal,
	}
	input := racing.EngineInput{Entries: []racing.EngineEntry{a, b}, Race: racing.Race{Division: 1, Distance: 1200, Going: "good"}}
	d := newEngineBalanceDiagnostics()
	d.observeRace(engineTemplate{}, input, racing.EngineResult{Finish: []racing.EngineFinish{
		{HorseID: 2, Rank: 1}, {HorseID: 1, Rank: 2, Gap: .25},
	}})
	if len(d.UpsetWinners) != 1 {
		t.Fatalf("upset records: %+v", d.UpsetWinners)
	}
	got := d.UpsetWinners[0]
	if math.Abs(got.WeightedDifference+5) > 1e-8 || math.Abs(got.RatingDifference-1) > 1e-8 || got.WinMargin != .25 || got.Going != "good" {
		t.Fatalf("incorrect winning evidence: %+v", got)
	}
	if g := d.Strata["d2/top_d1_rating=0_to_5"].GapSum; g != 0 {
		t.Fatalf("winner's distance from itself was %g", g)
	}
}

func TestEngineBalanceRatingAndFieldIdentity(t *testing.T) {
	h := racing.Horse{ID: 1, Abilities: [5]int{100, 20, 20, 20, 20}, Style: [4]int{1, 2, 1, 1}, StylePrimary: 1, Turf: 3, Distance: [4]int{3, 1, 0, 1}}
	entry := racing.EngineEntry{Horse: h, Condition: racing.ConditionNormal}
	short := racing.EngineInput{Race: racing.Race{CourseID: 1, Distance: 1200, Going: "good"}, Course: racing.Course{ID: 1, Direction: "left"}, Entries: []racing.EngineEntry{entry}}
	long := short
	long.Race.Distance = 3200
	if weightedAbility(short, entry) <= weightedAbility(long, entry) {
		t.Fatal("distance-specific weights missing")
	}
	if matchupRating(short, entry) <= matchupRating(long, entry) {
		t.Fatal("distance suitability missing")
	}
	d := newEngineBalanceDiagnostics()
	d.observeField(engineTemplate{input: short})
	d.observeField(engineTemplate{input: short})
	d.observeField(engineTemplate{input: long})
	if d.ScheduleFields != 3 || d.UniqueEntrantFields != 1 || d.UniqueConditionFields != 2 {
		t.Fatalf("%+v", d)
	}
}
