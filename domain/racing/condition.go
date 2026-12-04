package racing

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"time"
)

// ConditionVersion identifies the distribution, multiplier, draw and comment contract.
const ConditionVersion = "1"

type Condition uint8

const (
	ConditionExcellent Condition = iota + 1
	ConditionGood
	ConditionNormal
	ConditionPoor
	ConditionVeryPoor
)

const conditionDay = 24 * time.Hour

var conditionMultipliers = [...]float64{1.08, 1.04, 1, 0.96, 0.92}

func (c Condition) Multiplier() (float64, error) {
	if c < ConditionExcellent || c > ConditionVeryPoor {
		return 0, fmt.Errorf("invalid condition %d", c)
	}
	return conditionMultipliers[c-1], nil
}

type RestInterval string

const (
	RestDebut    RestInterval = "debut"
	RestShort    RestInterval = "1_to_lt_2_days"
	RestStandard RestInterval = "2_to_5_days"
	RestMedium   RestInterval = "gt_5_to_7_days"
	RestLong     RestInterval = "gt_7_to_14_days"
	RestExtended RestInterval = "gt_14_days"
)

// ClassifyRest takes elapsed time from the previous actual start to the known
// start of this race. A caller preparing betting uses the current planned start.
// A cancelled race must never be provided as the previous actual start.
func ClassifyRest(start time.Time, previousActualStart *time.Time) (RestInterval, error) {
	if start.IsZero() || previousActualStart != nil && previousActualStart.IsZero() {
		return "", fmt.Errorf("missing race start")
	}
	if previousActualStart == nil {
		return RestDebut, nil
	}
	elapsed := start.Round(0).Sub(previousActualStart.Round(0))
	switch {
	case elapsed < conditionDay:
		return "", fmt.Errorf("less than 24 hours since previous actual start")
	case elapsed < 2*conditionDay:
		return RestShort, nil
	case elapsed <= 5*conditionDay:
		return RestStandard, nil
	case elapsed <= 7*conditionDay:
		return RestMedium, nil
	case elapsed <= 14*conditionDay:
		return RestLong, nil
	default:
		return RestExtended, nil
	}
}

var restDistributions = map[RestInterval][5]float64{
	RestShort:    {5, 15, 40, 30, 10},
	RestStandard: {15, 30, 40, 12, 3},
	RestMedium:   {10, 25, 40, 20, 5},
	RestLong:     {5, 20, 40, 25, 10},
	RestExtended: {5, 15, 35, 30, 15},
	RestDebut:    {10, 25, 45, 15, 5},
}

var engineTraitCatalog = func() map[string]Trait {
	catalog := make(map[string]Trait)
	for _, trait := range traitsV1() {
		catalog[trait.ID] = trait
	}
	return catalog
}()

// Legal subsets are also accepted for controlled comparisons.
func validateTraitIDs(ids []string) error {
	for i, id := range ids {
		trait, ok := engineTraitCatalog[id]
		if !ok {
			return fmt.Errorf("unknown trainer trait %q", id)
		}
		for _, previous := range ids[:i] {
			if previous == id {
				return fmt.Errorf("duplicate trainer trait %q", id)
			}
			if traitsConflict(trait, engineTraitCatalog[previous]) {
				return fmt.Errorf("conflicting trainer traits %q and %q", id, previous)
			}
		}
	}
	return nil
}

// ConditionDistribution returns percentages ordered from excellent to very poor.
func ConditionDistribution(start time.Time, previousActualStart *time.Time, traits []string) ([5]float64, error) {
	interval, err := ClassifyRest(start, previousActualStart)
	if err != nil {
		return [5]float64{}, err
	}
	return conditionDistribution(interval, traits)
}

func conditionDistribution(interval RestInterval, traits []string) ([5]float64, error) {
	if err := validateTraitIDs(traits); err != nil {
		return [5]float64{}, err
	}
	has := func(id string) bool { return slices.Contains(traits, id) }
	short := interval == RestShort
	long := interval == RestLong || interval == RestExtended
	if (short && has("heavy_use")) || (long && has("fresh")) {
		interval = RestStandard
	}
	dist := restDistributions[interval]
	move := func(from, to Condition, points float64) {
		points = min(dist[from-1], points)
		dist[from-1] -= points
		dist[to-1] += points
	}
	if has("adjustment") {
		move(ConditionVeryPoor, ConditionNormal, dist[ConditionVeryPoor-1]/2)
	}
	if has("conditioning") {
		move(ConditionNormal, ConditionGood, 8)
	}
	if short && has("improves") {
		move(ConditionNormal, ConditionGood, 10)
	}
	if (short && has("overtraining")) || (long && has("poor_rest")) {
		move(ConditionNormal, ConditionPoor, 10)
	}
	if has("erratic") {
		// The two tails receive equal mass even if Normal has fewer than 10 points.
		points := min(5, dist[ConditionNormal-1]/2)
		move(ConditionNormal, ConditionExcellent, points)
		move(ConditionNormal, ConditionVeryPoor, points)
	}
	return dist, nil
}

// ConditionSnapshot is the private, frozen input to betting and the race.
type ConditionSnapshot struct {
	Version   string
	Condition Condition
	Comment   string
}

// PublicCondition is the projection intended for publication at betting open.
type PublicCondition struct {
	Comment string `json:"comment"`
}

func (s ConditionSnapshot) Public() PublicCondition {
	return PublicCondition{Comment: s.Comment}
}

var conditionComments = [...][]string{
	{"動きに力強さが感じられる", "非常に良い仕上がり"},
	{"動きに力強さが感じられる", "非常に良い仕上がり", "順調に調整を進めている", "いつもどおりの状態"},
	{"順調に調整を進めている", "いつもどおりの状態", "まずまずの仕上がり", "やや動きに物足りなさが残る"},
	{"いつもどおりの状態", "まずまずの仕上がり", "やや動きに物足りなさが残る", "本来の動きには一歩及ばない", "調整には苦労しているようだ"},
	{"本来の動きには一歩及ばない", "調整には苦労しているようだ"},
}

// DrawCondition is called once for an entrant when betting opens. Persist the
// full snapshot. The race consumes its Condition and never calls this function.
func DrawCondition(start time.Time, previousActualStart *time.Time, traits []string, seed int64) (ConditionSnapshot, error) {
	dist, err := ConditionDistribution(start, previousActualStart, traits)
	if err != nil {
		return ConditionSnapshot{}, err
	}
	return drawCondition(dist, seed)
}

// DrawSlotCondition uses the shortest existing bucket when a lawful start in
// a non-adjacent slot is less than 24 hours after the previous actual start.
func DrawSlotCondition(start time.Time, previousActualStart *time.Time, traits []string, seed int64) (ConditionSnapshot, error) {
	if previousActualStart == nil || start.Sub(*previousActualStart) >= conditionDay {
		return DrawCondition(start, previousActualStart, traits, seed)
	}
	if !start.After(*previousActualStart) || sameDate(start, *previousActualStart) {
		return ConditionSnapshot{}, fmt.Errorf("invalid previous actual start for race slot")
	}
	dist, err := conditionDistribution(RestShort, traits)
	if err != nil {
		return ConditionSnapshot{}, err
	}
	return drawCondition(dist, seed)
}

func drawCondition(dist [5]float64, seed int64) (ConditionSnapshot, error) {
	rng := rand.New(rand.NewPCG(uint64(seed), 0x3ef728a2b96320df))
	draw := rng.Float64() * 100
	for i, weight := range dist {
		if draw < weight {
			comments := conditionComments[i]
			return ConditionSnapshot{
				Version: ConditionVersion, Condition: Condition(i + 1),
				Comment: comments[rng.IntN(len(comments))],
			}, nil
		}
		draw -= weight
	}
	return ConditionSnapshot{}, fmt.Errorf("invalid condition distribution")
}
