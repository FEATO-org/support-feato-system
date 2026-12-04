package usecase

import (
	"context"
	"fmt"
	"math"
	"sort"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// P3Bin stores numerators and denominators so consumers can recompute rates.
// ExpectedPayout is the fixed-odds model expectation for a 10 F$ stake.
type P3Bin struct {
	Starts         int64
	Wins           int64
	ProbabilitySum float64
	BrierSum       float64
	ExpectedPayout float64
	Stake          int64
	Payout         int64
}

type P3OddsReport struct {
	Seed                                                                                        int64
	Weeks                                                                                       int
	MasterVersion, ScheduleVersion, ConditionVersion, EngineVersion, ConfigVersion, OddsVersion string
	Races, Starts, LowerLimit, UpperLimit                                                       int64
	RaceBrierSum, RaceLogLossSum                                                                float64
	Bins                                                                                        map[string]map[string]*P3Bin
	Economy                                                                                     *P3EconomyReport `json:",omitempty"`
	Candidates                                                                                  map[string]*P3Candidate
}

// Candidates are exploratory recalculations, never prices used by the game.
type P3Candidate struct {
	Races                int64
	BrierSum, LogLossSum float64
	Bins                 map[string]*P3Bin
}

func (r *P3OddsReport) add(dimension, key string, probability float64, odds int, won bool) {
	if r.Bins[dimension] == nil {
		r.Bins[dimension] = make(map[string]*P3Bin)
	}
	b := r.Bins[dimension][key]
	if b == nil {
		b = &P3Bin{}
		r.Bins[dimension][key] = b
	}
	b.Starts++
	b.Stake += 10
	b.ProbabilitySum += probability
	b.ExpectedPayout += probability * float64(odds)
	y := 0.0
	if won {
		y = 1
		b.Wins++
		b.Payout += int64(odds)
	}
	b.BrierSum += (probability - y) * (probability - y)
}

// SimulateRacingP3 evaluates the same generated races and saved input as V9.
// Each invocation has its own independently generated master and schedule.
func SimulateRacingP3(ctx context.Context, seed int64, weeks int) (P3OddsReport, error) {
	return simulateRacingP3(ctx, seed, weeks, false)
}

func SimulateRacingP3Economy(ctx context.Context, seed int64, weeks int) (P3OddsReport, error) {
	return simulateRacingP3(ctx, seed, weeks, true)
}

func simulateRacingP3(ctx context.Context, seed int64, weeks int, economy bool) (P3OddsReport, error) {
	report := P3OddsReport{Seed: seed, Weeks: weeks, MasterVersion: racing.V9MasterVersion,
		ScheduleVersion: racing.V9ScheduleVersion, ConditionVersion: racing.ConditionVersion,
		EngineVersion: racing.EngineVersion, ConfigVersion: racing.EngineConfigVersion2,
		Bins: make(map[string]map[string]*P3Bin), Candidates: map[string]*P3Candidate{
			"T10":  {Bins: make(map[string]*P3Bin)},
			"T7.5": {Bins: make(map[string]*P3Bin)},
		}}
	profile, err := RacingV9Profile("V9")
	if err != nil {
		return report, err
	}
	var economic *p3Economy
	var cancelRace func() bool
	if economy {
		economic, err = newP3Economy(seed)
		if err != nil {
			return report, err
		}
		slots := 0
		cancelRace = func() bool { slots++; return slots%113 == 0 }
	}
	season, err := simulateRacingV9(ctx, profile, seed, weeks, func(input racing.EngineInput, result racing.EngineResult) error {
		odds, err := racing.CalculateOdds(input)
		if err != nil {
			return err
		}
		if economic != nil {
			if err := economic.race(input, result, odds); err != nil {
				return err
			}
		}
		report.OddsVersion = odds.Version
		report.Races++
		rank := make(map[int]int, len(odds.Entries))
		ordered := append([]racing.OddsEntry(nil), odds.Entries...)
		sort.Slice(ordered, func(i, j int) bool {
			if ordered[i].Tenths != ordered[j].Tenths {
				return ordered[i].Tenths < ordered[j].Tenths
			}
			return ordered[i].HorseID < ordered[j].HorseID
		})
		for i, entry := range ordered {
			rank[entry.HorseID] = i + 1
		}
		byHorse := make(map[int]racing.EngineEntry, len(input.Entries))
		styles := make(map[int]int, len(input.Entries))
		for _, e := range input.Entries {
			byHorse[e.Horse.ID] = e
		}
		for _, horse := range result.Phases[0].Horses {
			styles[horse.HorseID] = horse.Style
		}
		winner := result.Finish[0].HorseID
		for name, candidate := range report.Candidates {
			temperature := 10.0
			if name == "T7.5" {
				temperature = 7.5
			}
			candidate.Races++
			maximum := math.Inf(-1)
			for _, o := range odds.Entries {
				maximum = math.Max(maximum, o.Rating)
			}
			sum := 0.0
			for _, o := range odds.Entries {
				sum += math.Exp((o.Rating - maximum) / temperature)
			}
			for _, o := range odds.Entries {
				p := math.Exp((o.Rating-maximum)/temperature) / sum
				price := int(math.Floor(math.Max(11, math.Min(1000, 9/p))))
				won := o.HorseID == winner
				y := 0.0
				if won {
					y = 1
					candidate.LogLossSum -= math.Log(p)
				}
				candidate.BrierSum += (p - y) * (p - y)
				keys := []string{"all", fmt.Sprintf("popularity_%d", rank[o.HorseID])}
				if input.Race.Division == 1 && byHorse[o.HorseID].Horse.Division == 2 {
					keys = append(keys, "challenge")
				}
				for _, key := range keys {
					b := candidate.Bins[key]
					if b == nil {
						b = &P3Bin{}
						candidate.Bins[key] = b
					}
					b.Starts++
					b.Stake += 10
					b.ProbabilitySum += p
					b.BrierSum += (p - y) * (p - y)
					b.ExpectedPayout += p * float64(price)
					if won {
						b.Wins++
						b.Payout += int64(price)
					}
				}
			}
		}
		for _, o := range odds.Entries {
			report.Starts++
			if o.Tenths == 11 {
				report.LowerLimit++
			}
			if o.Tenths == 1000 {
				report.UpperLimit++
			}
			e := byHorse[o.HorseID]
			won := o.HorseID == winner
			y := 0.0
			if won {
				y = 1
				report.RaceLogLossSum -= math.Log(o.Probability)
			}
			report.RaceBrierSum += (o.Probability - y) * (o.Probability - y)
			report.add("all", "all", o.Probability, o.Tenths, won)
			report.add("rank", o.Rank, o.Probability, o.Tenths, won)
			band := "10.0+"
			switch {
			case o.Tenths < 20:
				band = "1.1-1.9"
			case o.Tenths < 50:
				band = "2.0-4.9"
			case o.Tenths < 100:
				band = "5.0-9.9"
			case o.Tenths < 200:
				band = "10.0-19.9"
			case o.Tenths < 500:
				band = "20.0-49.9"
			case o.Tenths < 1000:
				band = "50.0-99.9"
			default:
				band = "100.0"
			}
			report.add("odds", band, o.Probability, o.Tenths, won)
			report.add("probability_decile", fmt.Sprintf("%02d", min(int(o.Probability*10), 9)), o.Probability, o.Tenths, won)
			report.add("race_division", fmt.Sprint(input.Race.Division), o.Probability, o.Tenths, won)
			report.add("horse_division", fmt.Sprint(e.Horse.Division), o.Probability, o.Tenths, won)
			challenge := "no"
			if input.Race.Division == 1 && e.Horse.Division == 2 {
				challenge = "yes"
			}
			report.add("challenge", challenge, o.Probability, o.Tenths, won)
			report.add("distance_group", fmt.Sprint(racing.DistanceGroup(input.Race.Distance)), o.Probability, o.Tenths, won)
			report.add("field_size", fmt.Sprint(len(input.Entries)), o.Probability, o.Tenths, won)
			report.add("primary_style", fmt.Sprint(styles[o.HorseID]), o.Probability, o.Tenths, won)
			report.add("popularity", fmt.Sprint(rank[o.HorseID]), o.Probability, o.Tenths, won)
		}
		return nil
	}, cancelRace)
	if err != nil {
		return report, err
	}
	if season.Quality.FailedWeeks != 0 || season.Quality.InvalidWeeks != 0 {
		return report, fmt.Errorf("failed or invalid schedules")
	}
	if economic != nil {
		report.Economy = economic.report()
	}
	return report, nil
}
