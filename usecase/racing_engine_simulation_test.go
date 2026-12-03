package usecase

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

func TestRacingEngineSimulationReproducible(t *testing.T) {
	options := EngineSimulationOptions{Seed: 12, Weeks: 1, Races: 20, Comparisons: 2}
	first, err := SimulateRacingEngine(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	second, err := SimulateRacingEngine(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatal("report differs on identical inputs")
	}
	if first.Schedule.Weeks != 1 || first.Schedule.Races == 0 || first.Outcomes.Races != options.Races {
		t.Fatalf("unexpected sample counts: %+v, races %d", first.Schedule, first.Outcomes.Races)
	}
	for name, comparison := range first.Comparisons {
		if comparison.Pairs != options.Comparisons {
			t.Errorf("%s: got %d pairs", name, comparison.Pairs)
		}
	}
	if len(first.Comparisons) != 51 {
		t.Fatalf("expected 51 scenarios, got %d", len(first.Comparisons))
	}
	for division, count := range first.Schedule.StartsByDivision {
		total := 0
		for _, n := range first.Schedule.IntervalsByDivision[division] {
			total += n
		}
		if total != count {
			t.Errorf("division %d: %d starts, %d intervals", division, count, total)
		}
		conditionTotal := 0
		for _, intervals := range first.Schedule.ConditionsByRest[division] {
			for _, n := range intervals {
				conditionTotal += n
			}
		}
		if conditionTotal != count {
			t.Errorf("division %d: %d starts, %d conditions", division, count, conditionTotal)
		}
	}
}

func TestRacingEngineSimulationErrors(t *testing.T) {
	if _, err := SimulateRacingEngine(context.Background(), EngineSimulationOptions{}); err == nil {
		t.Fatal("expected error for zero weeks")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := SimulateRacingEngine(ctx, EngineSimulationOptions{Weeks: 1}); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestRacingEngineOutcomeUsesObservedStylesAndStarts(t *testing.T) {
	input := racing.EngineInput{
		Race: racing.Race{Division: 1, Distance: 1600}, Course: racing.Course{ID: 2},
		Entries: []racing.EngineEntry{
			{Horse: racing.Horse{ID: 1, Division: 1, StylePrimary: 0}},
			{Horse: racing.Horse{ID: 2, Division: 2, StylePrimary: 0}},
		},
	}
	result := racing.EngineResult{Pace: "high", Phases: []racing.EnginePhase{
		{Name: "start", Horses: []racing.EngineHorseState{{HorseID: 1, Style: 2}, {HorseID: 2, Style: 3}}},
		{Name: "early", Horses: []racing.EngineHorseState{{HorseID: 1, Style: 1}, {HorseID: 2, Style: 3}}},
	}, Finish: []racing.EngineFinish{{HorseID: 1, Rank: 1}, {HorseID: 2, Rank: 2, Gap: 1}}}
	metrics := newEngineOutcomeMetrics()
	metrics.observe(input, result)
	if metrics.StartsByPrimaryStyle[2] != 1 || metrics.WinsByPrimaryStyle[2] != 1 || metrics.StartsByStyle[1] != 1 || metrics.WinsByStyle[1] != 1 {
		t.Fatalf("wrong observed styles: %+v", metrics)
	}
	if metrics.StartsByCourse[2] != 2 || metrics.WinsByCourse[2] != 1 || metrics.StartsByDistance[1] != 2 || metrics.WinsByDistance[1] != 1 {
		t.Fatalf("wrong win denominators: %+v", metrics)
	}
}
