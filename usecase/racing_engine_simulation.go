package usecase

import (
	"context"
	"fmt"
	"math/rand"
	"sort"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// EngineSimulationOptions separates real consecutive schedule sampling from
// repeated outcomes and controlled, paired comparisons on those inputs.
type EngineSimulationOptions struct {
	Seed          int64
	Weeks         int
	Races         int
	Comparisons   int
	ConfigVersion string `json:",omitempty"`
	Diagnostics   bool   `json:",omitempty"`
}

type EngineSimulationReport struct {
	Options                                                                        EngineSimulationOptions
	MasterVersion, ScheduleVersion, ConditionVersion, EngineVersion, ConfigVersion string
	Schedule                                                                       ScheduleSample
	Outcomes                                                                       EngineOutcomeMetrics
	Comparisons                                                                    map[string]EngineComparison
	Diagnostics                                                                    *EngineBalanceDiagnostics `json:",omitempty"`
}

type ScheduleSample struct {
	Weeks, Races, Cancelled int
	StartsByDivision        map[int]int
	IntervalsByDivision     map[int]map[string]int
	ConditionsByDivision    map[int]map[racing.Condition]int
	ConditionsByRest        map[int]map[string]map[racing.Condition]int
}

type EngineOutcomeMetrics struct {
	Races, Starts, HigherDivisionWins          int
	WinsByStyle, StartsByStyle                 map[int]int
	WinsByPrimaryStyle, StartsByPrimaryStyle   map[int]int
	WinsByHorseDivision, StartsByHorseDivision map[int]int
	WinsByHorseID, StartsByHorseID             map[int]int
	WinsByRaceDivision, StartsByRaceDivision   map[int]int
	WinsByDistance, StartsByDistance           map[int]int
	WinsByCourse, StartsByCourse               map[int]int
	WinsByPace, StartsByPace                   map[string]int
	WinsByFieldSize, StartsByFieldSize         map[int]int
	Events                                     map[string]int
	StrataStarts, StrataWins                   map[string]int
	GapSum                                     float64
	GapCount                                   int
	GapCategories                              map[string]int
	FinishStaminaSum                           float64
	FinishStaminaCount, FinishZeroStamina      int
}

type EngineComparison struct {
	Pairs                                 int
	BaselineWins, VariantWins             int
	BaselineRankSum, VariantRankSum       float64
	BaselineStaminaSum, VariantStaminaSum float64
	BaselineEvents, VariantEvents         map[string]int
	Context                               map[string]*EngineComparisonContext `json:",omitempty"`
	Activation                            *EngineComparisonActivation         `json:",omitempty"`
}

type engineTemplate struct {
	input          racing.EngineInput
	previous       map[int]*time.Time
	conditionSeeds map[int]int64
}

func newEngineOutcomeMetrics() EngineOutcomeMetrics {
	return EngineOutcomeMetrics{
		WinsByStyle: map[int]int{}, StartsByStyle: map[int]int{}, WinsByPrimaryStyle: map[int]int{}, StartsByPrimaryStyle: map[int]int{},
		WinsByHorseDivision: map[int]int{}, StartsByHorseDivision: map[int]int{}, WinsByHorseID: map[int]int{}, StartsByHorseID: map[int]int{}, GapCategories: map[string]int{},
		WinsByRaceDivision: map[int]int{}, StartsByRaceDivision: map[int]int{},
		WinsByDistance: map[int]int{}, StartsByDistance: map[int]int{},
		WinsByCourse: map[int]int{}, StartsByCourse: map[int]int{},
		WinsByPace: map[string]int{}, StartsByPace: map[string]int{},
		WinsByFieldSize: map[int]int{}, StartsByFieldSize: map[int]int{}, Events: map[string]int{}, StrataStarts: map[string]int{}, StrataWins: map[string]int{},
	}
}

// SimulateRacingEngine creates actual P1 schedules once, then replays their
// frozen inputs with distinct seeds. Only the initial schedule pass counts rest
// intervals and conditions; replay counts are reported separately.
func SimulateRacingEngine(ctx context.Context, options EngineSimulationOptions) (EngineSimulationReport, error) {
	report := EngineSimulationReport{Options: options, MasterVersion: racing.MasterVersion,
		ScheduleVersion: racing.ScheduleVersion, ConditionVersion: racing.ConditionVersion, EngineVersion: racing.EngineVersion,
		ConfigVersion: racing.EngineConfigVersion,
		Schedule:      ScheduleSample{StartsByDivision: map[int]int{}, IntervalsByDivision: map[int]map[string]int{1: {}, 2: {}}, ConditionsByDivision: map[int]map[racing.Condition]int{1: {}, 2: {}}, ConditionsByRest: map[int]map[string]map[racing.Condition]int{1: {}, 2: {}}},
		Outcomes:      newEngineOutcomeMetrics(), Comparisons: map[string]EngineComparison{},
	}
	if options.ConfigVersion == "" {
		options.ConfigVersion = racing.EngineConfigVersion
	}
	if !racing.SupportsEngineConfig(options.ConfigVersion) {
		return report, fmt.Errorf("unsupported engine config version %q", options.ConfigVersion)
	}
	report.ConfigVersion = options.ConfigVersion
	if options.Diagnostics {
		report.Diagnostics = newEngineBalanceDiagnostics()
	}
	if options.Weeks < 1 || options.Races < 0 || options.Comparisons < 0 {
		return report, fmt.Errorf("weeks must be positive and race and comparison counts nonnegative")
	}
	master, err := racing.GenerateMaster(options.Seed)
	if err != nil {
		return report, err
	}
	horses := make(map[int]racing.Horse, len(master.Horses))
	trainers := make(map[int]racing.Trainer, len(master.Trainers))
	courses := make(map[int]racing.Course, len(master.Courses))
	for _, h := range master.Horses {
		horses[h.ID] = h
	}
	for _, t := range master.Trainers {
		trainers[t.ID] = t
	}
	for _, c := range master.Courses {
		courses[c.ID] = c
	}
	random := rand.New(rand.NewSource(options.Seed))
	week := racing.WeekStart(time.Date(2027, 1, 4, 3, 0, 0, 0, time.UTC))
	var history []racing.Schedule
	var templates []engineTemplate
	previous := map[int]time.Time{}
	for i := 0; i < options.Weeks; i++ {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		schedule, err := racing.GenerateSchedule(ctx, master, week, random.Int63(), history)
		if err != nil {
			return report, fmt.Errorf("schedule week %d: %w", i, err)
		}
		if err := racing.ValidateSchedule(master, schedule, history); err != nil {
			return report, fmt.Errorf("schedule week %d: %w", i, err)
		}
		report.Schedule.Weeks++
		for _, race := range schedule.Races {
			if race.Cancelled {
				report.Schedule.Cancelled++
				continue
			}
			if len(race.Entries) < 4 {
				return report, fmt.Errorf("non-cancelled race has only %d entries", len(race.Entries))
			}
			template := engineTemplate{input: racing.EngineInput{RaceID: fmt.Sprintf("%s-%d", race.Start.UTC().Format(time.RFC3339), i), Race: race, Course: courses[race.CourseID], EngineVersion: racing.EngineVersion, ConfigVersion: options.ConfigVersion}, previous: map[int]*time.Time{}, conditionSeeds: map[int]int64{}}
			entries := append([]racing.Entry(nil), race.Entries...)
			sort.Slice(entries, func(i, j int) bool { return entries[i].HorseID < entries[j].HorseID })
			for _, entry := range entries {
				horse := horses[entry.HorseID]
				trainer := trainers[horse.TrainerID]
				var last *time.Time
				if t, ok := previous[horse.ID]; ok {
					copy := t
					last = &copy
				}
				seed := random.Int63()
				snapshot, err := racing.DrawCondition(race.Start, last, trainer.Traits, seed)
				if err != nil {
					return report, fmt.Errorf("condition for horse %d: %w", horse.ID, err)
				}
				template.previous[horse.ID] = last
				template.conditionSeeds[horse.ID] = seed
				template.input.Entries = append(template.input.Entries, racing.EngineEntry{Horse: horse, Trainer: trainer, Number: entry.Number, Condition: snapshot.Condition})
				report.Schedule.StartsByDivision[horse.Division]++
				rest, err := racing.ClassifyRest(race.Start, last)
				if err != nil {
					return report, err
				}
				bucket := string(rest)
				report.Schedule.IntervalsByDivision[horse.Division][bucket]++
				report.Schedule.ConditionsByDivision[horse.Division][snapshot.Condition]++
				byRest := report.Schedule.ConditionsByRest[horse.Division]
				if byRest[bucket] == nil {
					byRest[bucket] = map[racing.Condition]int{}
				}
				byRest[bucket][snapshot.Condition]++
				previous[horse.ID] = race.Start
			}
			templates = append(templates, template)
			if report.Diagnostics != nil {
				report.Diagnostics.observeField(template)
			}
			report.Schedule.Races++
		}
		history = append(history, schedule)
		if len(history) > 8 {
			history = history[1:]
		}
		week = week.AddDate(0, 0, 7)
	}
	if len(templates) == 0 && (options.Races > 0 || options.Comparisons > 0) {
		return report, fmt.Errorf("schedules contain no runnable races")
	}
	for i := 0; i < options.Races; i++ {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		input := templates[i%len(templates)].input
		input.Seed = options.Seed + int64(i)*7919
		result, err := racing.RunRace(input)
		if err != nil {
			return report, fmt.Errorf("outcome %d: %w", i, err)
		}
		report.Outcomes.observe(input, result)
		if report.Diagnostics != nil {
			report.Diagnostics.observeRace(templates[i%len(templates)], input, result)
		}
	}
	if options.Comparisons > 0 {
		if err := compareEngine(ctx, templates, options, report.Comparisons); err != nil {
			return report, err
		}
	}
	return report, nil
}

func engineStrata(input racing.EngineInput, result racing.EngineResult, horse racing.Horse, style, primaryStyle int) []string {
	return []string{
		fmt.Sprintf("style=%d/distance=%d", style, racing.DistanceGroup(input.Race.Distance)),
		fmt.Sprintf("style=%d/course=%d", style, input.Course.ID),
		fmt.Sprintf("style=%d/pace=%s", style, result.Pace),
		fmt.Sprintf("style=%d/field=%d", style, len(input.Entries)),
		fmt.Sprintf("primary_style=%d/distance=%d", primaryStyle, racing.DistanceGroup(input.Race.Distance)),
		fmt.Sprintf("horse_division=%d/race_division=%d", horse.Division, input.Race.Division),
		fmt.Sprintf("horse_division=%d/distance=%d", horse.Division, racing.DistanceGroup(input.Race.Distance)),
	}
}

func (m *EngineOutcomeMetrics) observe(input racing.EngineInput, result racing.EngineResult) {
	m.Races++
	group := racing.DistanceGroup(input.Race.Distance)
	byID := make(map[int]racing.Horse, len(input.Entries))
	primaryStyles := make(map[int]int, len(input.Entries))
	activeStyles := make(map[int]int, len(input.Entries))
	for _, phase := range result.Phases {
		for _, state := range phase.Horses {
			switch phase.Name {
			case "start":
				primaryStyles[state.HorseID] = state.Style
			case "early":
				activeStyles[state.HorseID] = state.Style
			case "finish":
				m.FinishStaminaCount++
				m.FinishStaminaSum += state.Stamina
				if state.Stamina == 0 {
					m.FinishZeroStamina++
				}
			}
		}
	}
	for _, entry := range input.Entries {
		h := entry.Horse
		byID[h.ID] = h
		m.Starts++
		m.StartsByHorseDivision[h.Division]++
		m.StartsByHorseID[h.ID]++
		m.StartsByStyle[activeStyles[h.ID]]++
		m.StartsByPrimaryStyle[primaryStyles[h.ID]]++
		m.StartsByRaceDivision[input.Race.Division]++
		m.StartsByDistance[group]++
		m.StartsByCourse[input.Course.ID]++
		m.StartsByPace[result.Pace]++
		m.StartsByFieldSize[len(input.Entries)]++
		for _, key := range engineStrata(input, result, h, activeStyles[h.ID], primaryStyles[h.ID]) {
			m.StrataStarts[key]++
		}
	}
	for _, event := range result.Events {
		m.Events[event.Type]++
	}
	for _, finish := range result.Finish {
		if finish.Rank > 1 {
			m.GapSum += finish.Gap
			m.GapCount++
			m.GapCategories[finish.GapDisplay]++
			continue
		}
		h := byID[finish.HorseID]
		m.WinsByStyle[activeStyles[h.ID]]++
		m.WinsByPrimaryStyle[primaryStyles[h.ID]]++
		for _, key := range engineStrata(input, result, h, activeStyles[h.ID], primaryStyles[h.ID]) {
			m.StrataWins[key]++
		}
		m.WinsByHorseDivision[h.Division]++
		m.WinsByHorseID[h.ID]++
		m.WinsByRaceDivision[input.Race.Division]++
		m.WinsByDistance[group]++
		m.WinsByCourse[input.Course.ID]++
		m.WinsByPace[result.Pace]++
		m.WinsByFieldSize[len(input.Entries)]++
		if input.Race.Division == 1 && h.Division == 2 {
			m.HigherDivisionWins++
		}
	}
}

type engineScenario struct {
	name         string
	traits       []string
	interval     time.Duration
	going        string
	ability      int
	abilityDelta int
	wetDelta     int
	turfDelta    int
	compareStyle bool
	variantStyle int
}

func comparisonScenarios() []engineScenario {
	var result []engineScenario
	for _, trait := range racing.Traits() {
		s := engineScenario{name: "trait/" + trait.ID, traits: []string{trait.ID}}
		switch trait.ID {
		case "heavy_use", "improves", "overtraining":
			s.interval = 36 * time.Hour
		case "fresh", "poor_rest":
			s.interval = 10 * 24 * time.Hour
		case "wet", "poor_wet", "rough":
			s.going = "heavy"
		}
		result = append(result, s)
	}
	result = append(result,
		engineScenario{name: "combined/conditioning-adjustment", traits: []string{"conditioning", "adjustment"}},
		engineScenario{name: "combined/energy-rough-distance", traits: []string{"energy", "rough", "distance"}, going: "heavy"},
		engineScenario{name: "combined/finish-tenacity", traits: []string{"finish", "tenacity"}},
		engineScenario{name: "style/front", compareStyle: true, variantStyle: 0},
		engineScenario{name: "style/midfield", compareStyle: true, variantStyle: 2},
		engineScenario{name: "style/closer", compareStyle: true, variantStyle: 3},
	)
	for ability, name := range []string{"speed", "stamina", "power", "guts", "wisdom"} {
		result = append(result, engineScenario{name: "ability/" + name + "+10", ability: ability, abilityDelta: 10})
	}
	for _, going := range []string{"good", "heavy"} {
		result = append(result,
			engineScenario{name: "going/" + going + "/wet+1", going: going, wetDelta: 1},
			engineScenario{name: "going/" + going + "/turf+1", going: going, turfDelta: 1},
			engineScenario{name: "going/" + going + "/power+10", going: going, ability: 2, abilityDelta: 10},
			engineScenario{name: "going/" + going + "/stamina+10", going: going, ability: 1, abilityDelta: 10},
			engineScenario{name: "going/" + going + "/combined", going: going, wetDelta: 1, turfDelta: 1, ability: 2, abilityDelta: 10},
		)
	}
	return result
}

func compareEngine(ctx context.Context, templates []engineTemplate, options EngineSimulationOptions, output map[string]EngineComparison) error {
	for _, scenario := range comparisonScenarios() {
		comparison := EngineComparison{BaselineEvents: map[string]int{}, VariantEvents: map[string]int{}}
		if options.Diagnostics {
			comparison.Activation = &EngineComparisonActivation{}
		}
		for i := 0; i < options.Comparisons; i++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			template := templates[i%len(templates)]
			baseline := template.input
			baseline.Entries = append([]racing.EngineEntry(nil), template.input.Entries...)
			baseline.Seed = options.Seed + int64(i)*7919
			if scenario.going != "" {
				baseline.Race.Going = scenario.going
			}
			target := (i / len(templates)) % len(baseline.Entries)
			entry := &baseline.Entries[target]
			// The isolated target uses a synthetic trainer in both runs so
			// other horses in the original stable retain their fixed traits.
			syntheticTrainerID := 1
			for _, entrant := range baseline.Entries {
				syntheticTrainerID = max(syntheticTrainerID, entrant.Trainer.ID+1)
			}
			entry.Horse.TrainerID = syntheticTrainerID
			entry.Trainer.ID = syntheticTrainerID
			entry.Trainer.Traits = nil
			if scenario.compareStyle {
				entry.Horse.Style = [4]int{1, 2, 1, 1}
				entry.Horse.StylePrimary = 1
			}
			last := template.previous[entry.Horse.ID]
			if scenario.interval > 0 {
				value := baseline.Race.Start.Add(-scenario.interval)
				last = &value
			}
			conditionSeed := template.conditionSeeds[entry.Horse.ID] + int64(i)*104729
			snapshot, err := racing.DrawCondition(baseline.Race.Start, last, nil, conditionSeed)
			if err != nil {
				return err
			}
			entry.Condition = snapshot.Condition
			variant := baseline
			variant.Entries = append([]racing.EngineEntry(nil), baseline.Entries...)
			changed := &variant.Entries[target]
			changed.Trainer.Traits = scenario.traits
			if scenario.compareStyle {
				changed.Horse.Style = [4]int{1, 1, 1, 1}
				changed.Horse.Style[scenario.variantStyle] = 2
				changed.Horse.StylePrimary = scenario.variantStyle
			}
			snapshot, err = racing.DrawCondition(variant.Race.Start, last, scenario.traits, conditionSeed)
			if err != nil {
				return err
			}
			changed.Condition = snapshot.Condition
			if scenario.abilityDelta != 0 {
				changed.Horse.Abilities[scenario.ability] = min(100, changed.Horse.Abilities[scenario.ability]+scenario.abilityDelta)
			}
			if scenario.wetDelta != 0 {
				changed.Horse.Wet = min(3, changed.Horse.Wet+scenario.wetDelta)
			}
			if scenario.turfDelta != 0 && changed.Horse.Turf < 5 {
				changed.Horse.Turf++
				changed.Horse.Dirt--
			}
			baseResult, err := racing.RunRace(baseline)
			if err != nil {
				return fmt.Errorf("comparison %s baseline %d: %w", scenario.name, i, err)
			}
			variantResult, err := racing.RunRace(variant)
			if err != nil {
				return fmt.Errorf("comparison %s variant %d: %w", scenario.name, i, err)
			}
			id := changed.Horse.ID
			comparison.Pairs++
			if comparison.Activation != nil {
				comparison.Activation.observe(entry.Condition != changed.Condition, baseResult, variantResult)
			}
			if options.Diagnostics && (scenario.name == "trait/timing" || scenario.name == "trait/early") {
				comparison.observeContext(baseline, baseResult, variantResult, id)
			}
			comparison.observe(baseResult, id, false)
			comparison.observe(variantResult, id, true)
		}
		output[scenario.name] = comparison
	}
	return nil
}

func (c *EngineComparison) observe(result racing.EngineResult, horseID int, variant bool) {
	for _, finish := range result.Finish {
		if finish.HorseID != horseID {
			continue
		}
		if variant {
			c.VariantRankSum += float64(finish.Rank)
			if finish.Rank == 1 {
				c.VariantWins++
			}
		} else {
			c.BaselineRankSum += float64(finish.Rank)
			if finish.Rank == 1 {
				c.BaselineWins++
			}
		}
	}
	if len(result.Phases) > 0 {
		for _, horse := range result.Phases[len(result.Phases)-1].Horses {
			if horse.HorseID != horseID {
				continue
			}
			if variant {
				c.VariantStaminaSum += horse.Stamina
			} else {
				c.BaselineStaminaSum += horse.Stamina
			}
		}
	}
	for _, event := range result.Events {
		if event.HorseID != horseID {
			continue
		}
		if variant {
			c.VariantEvents[event.Type]++
		} else {
			c.BaselineEvents[event.Type]++
		}
	}
}
