package usecase

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

type V9Profile struct {
	Name, MasterVersion, ScheduleVersion string
}

func RacingV9Profile(name string) (V9Profile, error) {
	switch name {
	case "BASE":
		return V9Profile{name, racing.LegacyMasterVersion, racing.OptimizedScheduleVersion}, nil
	case "M":
		return V9Profile{name, racing.V9MasterVersion, racing.OptimizedScheduleVersion}, nil
	case "V9":
		return V9Profile{name, racing.V9MasterVersion, racing.V9ScheduleVersion}, nil
	default:
		return V9Profile{}, fmt.Errorf("unknown V9 comparison profile %q", name)
	}
}

type V9MasterMetrics struct {
	Seeds, OverlapHorses, LegacyAttributeMatches, D1ReferenceDraws int
	OverlapMasters                                                 [25]int
	Totals                                                         [2][501]int
	AbilityValues                                                  [2][5][101]int
}

// InspectV9Masters validates a fixed cohort against the original generator.
func InspectV9Masters(ctx context.Context, firstSeed int64, count int) (V9MasterMetrics, error) {
	var m V9MasterMetrics
	for i := range count {
		if err := ctx.Err(); err != nil {
			return m, err
		}
		seed := firstSeed + int64(i)
		old, err := racing.GenerateMasterVersion(seed, racing.LegacyMasterVersion)
		if err != nil {
			return m, err
		}
		next, err := racing.GenerateMasterVersion(seed, racing.V9MasterVersion)
		if err != nil {
			return m, err
		}
		overlap := 0
		for j, horse := range next.Horses {
			division := horse.Division - 1
			total := abilityTotal(horse)
			m.Totals[division][total]++
			for axis, value := range horse.Abilities {
				m.AbilityValues[division][axis][value]++
			}
			if division == 1 && total >= 300 {
				overlap++
			}
			if division == 0 && racing.V9ReferenceD1Draw(seed, horse.ID) {
				m.D1ReferenceDraws++
			}
			horse.Abilities = old.Horses[j].Abilities
			if horse != old.Horses[j] {
				return m, fmt.Errorf("master seed %d changed horse %d attributes", seed, horse.ID)
			}
			m.LegacyAttributeMatches++
		}
		m.Seeds++
		m.OverlapHorses += overlap
		m.OverlapMasters[overlap]++
	}
	return m, nil
}

type V9HorseSeason struct {
	Division, Total                  int
	Starts, Wins, LongestStreak      [2]int // racing division
	ChallengeStarts, GeneralD2Starts int
}

type V9Year struct {
	Weeks, DivisionOne, D2Races, D2Starts, D2Wins int
}

type V9Upset struct {
	Start                                             time.Time
	HorseID, Total, BestD1, LeastD1, Course, Distance int
	Style, DistanceAptitude                           int
	Condition                                         racing.Condition
	Rest                                              racing.RestInterval
	Pace, Going                                       string
	WeightedGap, RatingGap, WinMargin                 float64
	Selected                                          bool
}

type V9ChallengeMetrics struct {
	Proposals, Invalidated, BeforeOptimization, Final, Replaced, Fallbacks int
	FallbackReasons                                                        map[string]int
}

type V9Season struct {
	Profile                                        V9Profile
	Seed                                           int64
	ConditionVersion, EngineVersion, ConfigVersion string
	Quality                                        RacingMetrics
	Outcomes                                       EngineOutcomeMetrics
	Diagnostics                                    *EngineBalanceDiagnostics
	Horses                                         map[int]*V9HorseSeason
	Years                                          []V9Year
	Upsets                                         []V9Upset
	Challenge                                      V9ChallengeMetrics
	ConditionByDivision                            [2][6]int
	RestByDivision                                 [2]map[racing.RestInterval]int
	ChallengeByBand, DivisionTwoByBand             map[string]*BalanceCount
	GenerationTime                                 time.Duration `json:"-"`
}

func SimulateRacingV9(ctx context.Context, profile V9Profile, seed int64, weeks int) (V9Season, error) {
	return simulateRacingV9(ctx, profile, seed, weeks, nil, nil)
}

// simulateRacingV9 permits validation to observe the exact production inputs
// and results without changing the generated schedule or engine random streams.
func simulateRacingV9(ctx context.Context, profile V9Profile, seed int64, weeks int, observe func(racing.EngineInput, racing.EngineResult) error, cancelRace func() bool) (V9Season, error) {
	master, err := racing.GenerateMasterVersion(seed, profile.MasterVersion)
	if err != nil {
		return V9Season{}, err
	}
	if !racing.SupportsScheduleVersion(profile.ScheduleVersion) || weeks < 1 {
		return V9Season{}, fmt.Errorf("invalid schedule version or week count")
	}
	report := V9Season{
		Profile: profile, Seed: seed,
		ConditionVersion: racing.ConditionVersion, EngineVersion: racing.EngineVersion, ConfigVersion: racing.EngineConfigVersion2,
		Quality: newRacingMetrics(), Outcomes: newEngineOutcomeMetrics(), Diagnostics: newEngineBalanceDiagnostics(),
		Horses: make(map[int]*V9HorseSeason, len(master.Horses)), Years: make([]V9Year, (weeks+51)/52),
		RestByDivision:  [2]map[racing.RestInterval]int{{}, {}},
		ChallengeByBand: map[string]*BalanceCount{}, DivisionTwoByBand: map[string]*BalanceCount{},
		Challenge: V9ChallengeMetrics{FallbackReasons: map[string]int{}},
	}
	horses := make(map[int]racing.Horse, len(master.Horses))
	trainers := make(map[int]racing.Trainer, len(master.Trainers))
	courses := make(map[int]racing.Course, len(master.Courses))
	for _, horse := range master.Horses {
		horses[horse.ID] = horse
		report.Horses[horse.ID] = &V9HorseSeason{Division: horse.Division, Total: abilityTotal(horse)}
	}
	for _, trainer := range master.Trainers {
		trainers[trainer.ID] = trainer
	}
	for _, course := range master.Courses {
		courses[course.ID] = course
	}
	random := rand.New(rand.NewSource(seed))
	week := racing.WeekStart(time.Date(2027, 1, 4, 3, 0, 0, 0, time.UTC))
	lastStart := make(map[int]time.Time)
	streak := make(map[int][2]int)
	var history []racing.Schedule
	var recent []racingObservedWeek
	for i := range weeks {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		year := &report.Years[i/52]
		year.Weeks++
		report.Quality.AttemptedWeeks++
		var trace racing.ScheduleSearchTrace
		weekSeed := random.Int63()
		start := time.Now()
		schedule, err := racing.GenerateScheduleVersion(ctx, master, week, weekSeed, history, profile.ScheduleVersion, &trace)
		report.GenerationTime += time.Since(start)
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		report.Quality.Search.observe(trace)
		report.Challenge.Proposals += trace.ChallengeProposals
		report.Challenge.Invalidated += trace.ChallengeInvalidated
		report.Challenge.BeforeOptimization += trace.ChallengeBeforeOptimization
		report.Challenge.Final += trace.ChallengeFinal
		report.Challenge.Replaced += trace.ChallengeReplaced
		report.Challenge.Fallbacks += trace.ChallengeFallbacks
		if err != nil {
			report.Quality.FailedWeeks++
			report.Quality.UnobservedPlans++
			schedule = racing.Schedule{Week: week}
		} else {
			report.Quality.observeEntryRules(master, schedule, history)
			err = racing.ValidateSchedule(master, schedule, history)
			if err != nil {
				report.Quality.InvalidWeeks++
				schedule = racing.Schedule{Week: week}
			}
		}
		if err != nil && report.Quality.FirstWeekError == "" {
			report.Quality.FirstWeekError = err.Error()
		}
		for _, grade := range schedule.PlannedGrades {
			report.Quality.GradePlanned[grade]++
		}
		for slot, race := range schedule.Races {
			if race.FilliesPlanned {
				report.Quality.FilliesPlanned++
			}
			if race.Cancelled {
				continue
			}
			cancelled := cancelRace != nil && cancelRace()
			input := racing.EngineInput{
				RaceID: race.Start.UTC().Format(time.RFC3339), Race: race, Course: courses[race.CourseID],
				EngineVersion: racing.EngineVersion, ConfigVersion: racing.EngineConfigVersion2,
				Seed: seasonDrawSeed(weekSeed, slot, 0, 1),
			}
			template := engineTemplate{previous: make(map[int]*time.Time, len(race.Entries))}
			size := len(race.Entries)
			if report.Quality.AptitudeBySize[size] == nil {
				report.Quality.AptitudeBySize[size] = make(map[int]int)
			}
			for _, entry := range race.Entries {
				h := horses[entry.HorseID]
				trainer := trainers[h.TrainerID]
				if prior, ok := lastStart[h.ID]; ok {
					template.previous[h.ID] = &prior
				}
				previous := template.previous[h.ID]
				snapshot, err := racing.DrawCondition(race.Start, previous, trainer.Traits, seasonDrawSeed(weekSeed, slot, h.ID, 0))
				if err != nil {
					return report, fmt.Errorf("week %d horse %d: %w", i, h.ID, err)
				}
				interval, _ := racing.ClassifyRest(race.Start, previous)
				report.RestByDivision[h.Division-1][interval]++
				report.ConditionByDivision[h.Division-1][snapshot.Condition]++
				report.Quality.AptitudeBySize[size][h.Distance[racing.DistanceGroup(race.Distance)]]++
				if !cancelled {
					lastStart[h.ID] = race.Start
				}
				input.Entries = append(input.Entries, racing.EngineEntry{Horse: h, Trainer: trainer, Number: entry.Number, Condition: snapshot.Condition})
			}
			template.input = input
			result, err := racing.RunRace(input)
			if err != nil {
				return report, fmt.Errorf("week %d slot %d: %w", i, slot, err)
			}
			if observe != nil {
				if err := observe(input, result); err != nil {
					return report, fmt.Errorf("week %d slot %d: %w", i, slot, err)
				}
			}
			if cancelled {
				// History represents actual starts. The frozen odds were observed
				// above, but this slot must not become an actual previous start.
				schedule.Races[slot].Cancelled = true
				schedule.Races[slot].Entries = nil
				continue
			}
			report.Outcomes.observe(input, result)
			report.Diagnostics.observeField(template)
			report.Diagnostics.observeRace(template, input, result)
			report.recordRace(year, template, result, streak)
		}
		recent = append(recent, report.Quality.observeWeek(master, seed, schedule, recent))
		if len(recent) > 3 {
			recent = recent[1:]
		}
		history = append(history, schedule)
		if len(history) > 8 {
			history = history[1:]
		}
		week = week.AddDate(0, 0, 7)
	}
	return report, nil
}

func seasonDrawSeed(seed int64, slot, horse, purpose int) int64 {
	x := uint64(seed) ^ uint64(slot+1)*0x9e3779b97f4a7c15 ^ uint64(horse)*0xbf58476d1ce4e5b9 ^ uint64(purpose)*0x94d049bb133111eb
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return int64(x ^ (x >> 31))
}

func v9AbilityBand(total int) string {
	switch {
	case total < 250:
		return "180-249"
	case total < 280:
		return "250-279"
	case total < 300:
		return "280-299"
	default:
		return fmt.Sprintf("%d-%d", total/10*10, total/10*10+9)
	}
}

func recordV9Band(values map[string]*BalanceCount, key string, win bool, gap float64) {
	band := values[key]
	if band == nil {
		band = &BalanceCount{}
		values[key] = band
	}
	band.Starts++
	band.GapSum += gap
	if win {
		band.Wins++
	}
}

func (r *V9Season) recordRace(year *V9Year, template engineTemplate, result racing.EngineResult, streak map[int][2]int) {
	input := template.input
	race := input.Race
	division := race.Division - 1
	if race.Division == 1 {
		year.DivisionOne++
	}
	if race.ChallengeFallback != "" {
		r.Challenge.FallbackReasons[race.ChallengeFallback]++
	}
	gaps := make(map[int]float64, len(result.Finish))
	gap := 0.0
	for _, f := range result.Finish {
		gap += f.Gap
		gaps[f.HorseID] = gap
	}
	winner := result.Finish[0].HorseID
	marked := 0
	for _, entry := range race.Entries {
		if entry.Challenge {
			marked = entry.HorseID
		}
	}
	bestD1, leastD1 := 0, math.MaxInt
	weighted, rating := math.Inf(-1), math.Inf(-1)
	for _, e := range input.Entries {
		if e.Horse.Division == 1 {
			total := r.Horses[e.Horse.ID].Total
			bestD1, leastD1 = max(bestD1, total), min(leastD1, total)
			weighted = math.Max(weighted, weightedAbility(input, e))
			rating = math.Max(rating, matchupRating(input, e))
		}
	}
	styles := make(map[int]int, len(input.Entries))
	for _, state := range result.Phases[1].Horses {
		styles[state.HorseID] = state.Style
	}
	withD2 := false
	for _, e := range input.Entries {
		id, win := e.Horse.ID, e.Horse.ID == winner
		h := r.Horses[id]
		h.Starts[division]++
		run := streak[id]
		if win {
			h.Wins[division]++
			run[division]++
			h.LongestStreak[division] = max(h.LongestStreak[division], run[division])
		} else {
			run[division] = 0
		}
		streak[id] = run
		if h.Division != 2 {
			continue
		}
		band := v9AbilityBand(h.Total)
		if race.Division == 2 {
			recordV9Band(r.DivisionTwoByBand, band, win, gaps[id])
			continue
		}
		withD2 = true
		year.D2Starts++
		if id == marked {
			h.ChallengeStarts++
		} else {
			h.GeneralD2Starts++
		}
		recordV9Band(r.ChallengeByBand, band, win, gaps[id])
		if !win {
			continue
		}
		year.D2Wins++
		rest, _ := racing.ClassifyRest(race.Start, template.previous[id])
		r.Upsets = append(r.Upsets, V9Upset{
			Start: race.Start.UTC(), HorseID: id, Total: h.Total, BestD1: bestD1, LeastD1: leastD1,
			Course: race.CourseID, Distance: race.Distance, Style: styles[id],
			DistanceAptitude: e.Horse.Distance[racing.DistanceGroup(race.Distance)], Condition: e.Condition, Rest: rest,
			Pace: result.Pace, Going: race.Going, WeightedGap: weightedAbility(input, e) - weighted,
			RatingGap: matchupRating(input, e) - rating, WinMargin: result.Finish[1].Gap, Selected: id == marked,
		})
	}
	if withD2 {
		year.D2Races++
	}
}
