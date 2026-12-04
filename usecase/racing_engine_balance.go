package usecase

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// BalanceCount measures distance behind the winner, with zero for the winner.
type BalanceCount struct {
	Starts int
	Wins   int
	GapSum float64
}

type BalanceTarget struct {
	Races  int
	Starts [4]int
	Wins   [4]int
	// Targets are conditional on the observed style mix at this field size.
	Targets [4]float64
}

type BalanceWinner struct {
	RaceID             string
	Seed               int64
	HorseID            int
	Rest               string
	Condition          racing.Condition
	Distance           int
	CourseID           int
	Going              string
	FieldSize          int
	DistanceAptitude   int
	Style              int
	Pace               string
	TotalDifference    int
	WeightedDifference float64
	RatingDifference   float64
	WinMargin          float64
}

type EngineBalanceDiagnostics struct {
	ScheduleFields        int
	UniqueEntrantFields   int
	UniqueConditionFields int
	Strata                map[string]*BalanceCount
	FieldTargets          map[int]*BalanceTarget
	CompositionTargets    map[string]*BalanceTarget
	UpsetWinners          []BalanceWinner
	fields                map[string]bool
	conditionFields       map[string]bool
}

type EngineComparisonContext struct {
	Pairs               int
	BaselineWins        int
	VariantWins         int
	BaselineRankSum     int
	VariantRankSum      int
	BaselineAppropriate int
	VariantAppropriate  int
	BaselineTiming      [3]int
	VariantTiming       [3]int
	ChangedTiming       int
	ChangedBaselineWins int
	ChangedVariantWins  int
	TimingTransitions   [3][3]int
}

// EngineComparisonActivation counts realized changes in a common-seed pair.
// Configured effects may be eligible without changing the draw or observed result.
type EngineComparisonActivation struct {
	ChangedConditions int
	ChangedResults    int
}

func (a *EngineComparisonActivation) observe(conditionChanged bool, base, variant racing.EngineResult) {
	if conditionChanged {
		a.ChangedConditions++
	}
	samePhase := func(x, y racing.EnginePhase) bool {
		return x.Name == y.Name && slices.Equal(x.Horses, y.Horses)
	}
	if base.Pace != variant.Pace || !slices.Equal(base.Finish, variant.Finish) ||
		!slices.Equal(base.Events, variant.Events) || !slices.EqualFunc(base.Phases, variant.Phases, samePhase) {
		a.ChangedResults++
	}
}

func newEngineBalanceDiagnostics() *EngineBalanceDiagnostics {
	return &EngineBalanceDiagnostics{
		Strata:             make(map[string]*BalanceCount),
		FieldTargets:       make(map[int]*BalanceTarget),
		CompositionTargets: make(map[string]*BalanceTarget),
		fields:             make(map[string]bool), conditionFields: make(map[string]bool),
	}
}

func (d *EngineBalanceDiagnostics) observeField(template engineTemplate) {
	input := template.input
	ids := make([]int, 0, len(input.Entries))
	conditions := make([]string, 0, len(input.Entries))
	for _, entry := range input.Entries {
		ids = append(ids, entry.Horse.ID)
		conditions = append(conditions, fmt.Sprintf("%d:%d", entry.Horse.ID, entry.Condition))
	}
	sort.Ints(ids)
	sort.Strings(conditions)
	key := fmt.Sprint(ids)
	d.fields[key] = true
	// Same starters under different race conditions or frozen form are distinct.
	d.conditionFields[fmt.Sprintf("%s/%d/%d/%s/%s", key, input.Course.ID, input.Race.Distance, input.Race.Going, strings.Join(conditions, ","))] = true
	d.ScheduleFields++
	d.UniqueEntrantFields = len(d.fields)
	d.UniqueConditionFields = len(d.conditionFields)
}

func abilityTotal(h racing.Horse) int {
	total := 0
	for _, ability := range h.Abilities {
		total += ability
	}
	return total
}

// Official P2 public-rating weights before class labels or betting data.
// Adding the condition and course terms shows a conditional matchup, not odds.
func weightedAbility(input racing.EngineInput, e racing.EngineEntry) float64 {
	weights := [4][5]float64{
		{.35, .10, .30, .10, .15}, {.30, .15, .25, .15, .15},
		{.25, .25, .20, .15, .15}, {.15, .40, .15, .15, .15},
	}
	group := racing.DistanceGroup(input.Race.Distance)
	score := 0.0
	for i, ability := range e.Horse.Abilities {
		score += float64(ability) * weights[group][i]
	}
	return score
}

func matchupRating(input racing.EngineInput, e racing.EngineEntry) float64 {
	score := weightedAbility(input, e)
	group := racing.DistanceGroup(input.Race.Distance)
	multiplier, _ := e.Condition.Multiplier()
	direction := e.Horse.Right
	if input.Course.Direction == "left" {
		direction = e.Horse.Left
	}
	return score*multiplier + 1.5*float64(e.Horse.Distance[group]) + .8*(float64(direction)-2.5) + .6*float64(e.Horse.Style[e.Horse.StylePrimary]) + float64(e.Horse.Turf) - 2.5
}

func differenceBucket(v float64) string {
	switch {
	case v < -30:
		return "lt-30"
	case v < -20:
		return "-30_to_-20"
	case v < -10:
		return "-20_to_-10"
	case v < -5:
		return "-10_to_-5"
	case v < 0:
		return "-5_to_0"
	case v < 5:
		return "0_to_5"
	case v < 10:
		return "5_to_10"
	case v < 20:
		return "10_to_20"
	case v < 30:
		return "20_to_30"
	default:
		return "ge30"
	}
}

func (d *EngineBalanceDiagnostics) count(key string, win bool, gap float64) {
	c := d.Strata[key]
	if c == nil {
		c = &BalanceCount{}
		d.Strata[key] = c
	}
	c.Starts++
	c.GapSum += gap
	if win {
		c.Wins++
	}
}

func (d *EngineBalanceDiagnostics) observeRace(template engineTemplate, input racing.EngineInput, result racing.EngineResult) {
	style := make(map[int]int, len(input.Entries))
	primary := make(map[int]int, len(input.Entries))
	var middle []racing.EngineHorseState
	for _, phase := range result.Phases {
		for _, state := range phase.Horses {
			switch phase.Name {
			case "start":
				primary[state.HorseID] = state.Style
			case "early":
				style[state.HorseID] = state.Style
			case "middle":
				middle = append(middle, state)
			}
		}
	}
	sort.Slice(middle, func(i, j int) bool {
		if middle[i].Position != middle[j].Position {
			return middle[i].Position > middle[j].Position
		}
		return middle[i].HorseID < middle[j].HorseID
	})
	passing := make(map[int]int, len(middle))
	for i, state := range middle {
		s := 0
		if i > 0 {
			s = 1
			if (i+1)*3 > len(middle)*2 {
				s = 3
			} else if (i+1)*3 > len(middle) {
				s = 2
			}
		}
		passing[state.HorseID] = s
	}
	winner := result.Finish[0].HorseID
	gaps := make(map[int]float64, len(input.Entries))
	distanceBehind := 0.0
	for i, fin := range result.Finish {
		if i > 0 {
			distanceBehind += fin.Gap
		}
		gaps[fin.HorseID] = distanceBehind
	}
	bestD1Total, worstD1Total := -1, math.MaxInt
	bestD1Rating := math.Inf(-1)
	bestD1Weighted := math.Inf(-1)
	bestRating := math.Inf(-1)
	for _, entry := range input.Entries {
		bestRating = math.Max(bestRating, matchupRating(input, entry))
		if entry.Horse.Division != 1 {
			continue
		}
		total := abilityTotal(entry.Horse)
		bestD1Total = max(bestD1Total, total)
		worstD1Total = min(worstD1Total, total)
		bestD1Rating = math.Max(bestD1Rating, matchupRating(input, entry))
		bestD1Weighted = math.Max(bestD1Weighted, weightedAbility(input, entry))
	}
	group := racing.DistanceGroup(input.Race.Distance)
	n := len(input.Entries)
	target := d.FieldTargets[n]
	if target == nil {
		target = &BalanceTarget{}
		d.FieldTargets[n] = target
	}
	target.Races++
	var composition [4]int
	for _, entry := range input.Entries {
		composition[style[entry.Horse.ID]]++
	}
	compositionKey := fmt.Sprintf("field=%d/styles=%d,%d,%d,%d", n, composition[0], composition[1], composition[2], composition[3])
	compositionTarget := d.CompositionTargets[compositionKey]
	if compositionTarget == nil {
		compositionTarget = &BalanceTarget{}
		d.CompositionTargets[compositionKey] = compositionTarget
	}
	compositionTarget.Races++
	for _, e := range input.Entries {
		id := e.Horse.ID
		win := id == winner
		target.Starts[style[id]]++
		compositionTarget.Starts[style[id]]++
		if win {
			target.Wins[style[id]]++
			compositionTarget.Wins[style[id]]++
		}
		rest, _ := racing.ClassifyRest(input.Race.Start, template.previous[id])
		rating := matchupRating(input, e)
		ability := abilityTotal(e.Horse)
		prefix := fmt.Sprintf("style=%d", style[id])
		keys := []string{
			fmt.Sprintf("%s/distance=%d/course=%d/pace=%s/field=%d/division=%d", prefix, group, input.Course.ID, result.Pace, n, e.Horse.Division),
			fmt.Sprintf("%s/ability=%d", prefix, (ability/25)*25),
			fmt.Sprintf("%s/straight=%d", prefix, input.Course.Straight),
			fmt.Sprintf("%s/condition=%d/rest=%s", prefix, e.Condition, rest),
			fmt.Sprintf("primary=%d", primary[id]), fmt.Sprintf("passing_middle=%d", passing[id]),
			fmt.Sprintf("field=%d/style=%d", n, style[id]),
			fmt.Sprintf("division=%d/ability=%d", e.Horse.Division, (ability/25)*25),
			"all/top_rating=" + differenceBucket(rating-bestRating),
		}
		if bestD1Total >= 0 && e.Horse.Division == 2 && input.Race.Division == 1 {
			totalDiff := ability - bestD1Total
			weightedDiff := weightedAbility(input, e) - bestD1Weighted
			ratingDiff := rating - bestD1Rating
			keys = append(keys,
				"d2/top_d1_total="+differenceBucket(float64(totalDiff)),
				"d2/top_d1_rating="+differenceBucket(ratingDiff),
				"d2/top_d1_weighted="+differenceBucket(weightedDiff),
				"d2/bottom_d1_total="+differenceBucket(float64(ability-worstD1Total)),
				fmt.Sprintf("d2/distance=%d/aptitude=%d", group, e.Horse.Distance[group]),
				fmt.Sprintf("d2/condition=%d/rest=%s/style=%d", e.Condition, rest, style[id]),
			)
			if win && len(d.UpsetWinners) < 50 {
				d.UpsetWinners = append(d.UpsetWinners, BalanceWinner{
					RaceID: input.RaceID, Seed: input.Seed, HorseID: id, Rest: string(rest), Condition: e.Condition,
					Distance: input.Race.Distance, CourseID: input.Course.ID, Going: input.Race.Going, FieldSize: n,
					DistanceAptitude: e.Horse.Distance[group], Style: style[id], Pace: result.Pace,
					TotalDifference: totalDiff, WeightedDifference: weightedDiff, RatingDifference: ratingDiff,
					WinMargin: result.Finish[1].Gap,
				})
			}
		}
		for _, key := range keys {
			d.count(key, win, gaps[id])
		}
	}
	calculateTargets(target, n)
	calculateTargets(compositionTarget, n)
}

func calculateTargets(target *BalanceTarget, n int) {
	refs := [4]float64{.16, .125, .057, .022}
	m := 1 / float64(n)
	denom := 0.0
	for i := range refs {
		denom += float64(target.Starts[i]) / float64(target.Races*n) * refs[i]
	}
	if denom > 0 {
		for i := range refs {
			target.Targets[i] = m * refs[i] / denom
		}
	}
}

func timingChoice(result racing.EngineResult, id int) int {
	for _, e := range result.Events {
		if e.HorseID != id || e.Phase != "straight" {
			continue
		}
		switch e.Type {
		case "early":
			return 0
		case "standard":
			return 1
		case "late":
			return 2
		}
	}
	return -1
}

func (c *EngineComparison) observeContext(input racing.EngineInput, baseline, variant racing.EngineResult, id int) {
	if c.Context == nil {
		c.Context = map[string]*EngineComparisonContext{}
	}
	var target racing.EngineHorseState
	lead := math.Inf(-1)
	for _, phase := range baseline.Phases {
		if phase.Name != "middle" {
			continue
		}
		for _, h := range phase.Horses {
			if h.HorseID == id {
				target = h
			}
			lead = math.Max(lead, h.Position)
		}
	}
	appropriate := 1
	position := "rear"
	if lead-target.Position < .5 {
		position = "front"
	} else if lead-target.Position < 2 {
		position = "pack"
	}
	stamina := "normal"
	if target.Stamina < 35 {
		stamina = "low"
	} else if target.Stamina > 60 {
		stamina = "high"
	}
	if target.Stamina < 35 || baseline.Pace == "high" {
		appropriate = 2
	} else if lead-target.Position < .5 && target.Stamina > 60 {
		appropriate = 0
	}
	key := fmt.Sprintf("position=%s/stamina=%s/pace=%s/distance=%d/field=%d", position, stamina, baseline.Pace, racing.DistanceGroup(input.Race.Distance), len(input.Entries))
	v := c.Context[key]
	if v == nil {
		v = &EngineComparisonContext{}
		c.Context[key] = v
	}
	v.Pairs++
	b, vchoice := timingChoice(baseline, id), timingChoice(variant, id)
	if b >= 0 {
		v.BaselineTiming[b]++
		if b == appropriate {
			v.BaselineAppropriate++
		}
	}
	if b >= 0 && vchoice >= 0 && b != vchoice {
		v.ChangedTiming++
	}
	if b >= 0 && vchoice >= 0 {
		v.TimingTransitions[b][vchoice]++
	}
	if vchoice >= 0 {
		v.VariantTiming[vchoice]++
		if vchoice == appropriate {
			v.VariantAppropriate++
		}
	}
	for _, f := range baseline.Finish {
		if f.HorseID == id {
			v.BaselineRankSum += f.Rank
			if f.Rank == 1 {
				v.BaselineWins++
				if b >= 0 && vchoice >= 0 && b != vchoice {
					v.ChangedBaselineWins++
				}
			}
		}
	}
	for _, f := range variant.Finish {
		if f.HorseID == id {
			v.VariantRankSum += f.Rank
			if f.Rank == 1 {
				v.VariantWins++
				if b >= 0 && vchoice >= 0 && b != vchoice {
					v.ChangedVariantWins++
				}
			}
		}
	}
}
