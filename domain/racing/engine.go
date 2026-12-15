package racing

import (
	"fmt"
	"math"
	"slices"
)

const EngineVersion = "1"
const EngineConfigVersion = "1"
const EngineConfigVersion2 = "2"

// EngineInput is an immutable, private race snapshot. Persist it alongside the
// result for replay. Race.Entries may be omitted; when present it must agree.
type EngineInput struct {
	RaceID        string
	Race          Race
	Course        Course
	Entries       []EngineEntry
	Seed          int64
	EngineVersion string
	ConfigVersion string
}
type EngineEntry struct {
	Horse     Horse
	Trainer   Trainer
	Number    int
	Condition Condition
}
type EngineResult struct {
	RaceID        string
	EngineVersion string
	ConfigVersion string
	Pace          string
	Phases        []EnginePhase
	Events        []EngineEvent
	Finish        []EngineFinish
}
type EnginePhase struct {
	Name   string
	Horses []EngineHorseState
}
type EngineHorseState struct {
	HorseID  int
	Position float64
	Stamina  float64
	Style    int
}
type EngineEvent struct {
	Phase   string
	Type    string
	HorseID int
	Value   float64
}
type EngineFinish struct {
	HorseID    int
	Number     int
	Rank       int
	Gap        float64
	GapDisplay string
}

// PublicEngineResult exposes only observed event details and finish order.
type PublicEngineResult struct {
	RaceID string
	Pace   string
	Events []PublicEngineEvent
	Finish []EngineFinish
}
type PublicEngineEvent struct {
	Phase   string
	Type    string
	HorseID int
}

func (r EngineResult) Public() PublicEngineResult {
	out := PublicEngineResult{RaceID: r.RaceID, Pace: r.Pace, Finish: append([]EngineFinish(nil), r.Finish...)}
	for _, e := range r.Events {
		out.Events = append(out.Events, PublicEngineEvent{Phase: e.Phase, Type: e.Type, HorseID: e.HorseID})
	}
	return out
}

// Fixed by ConfigVersion. Random draws use one independent stream for each
// horse and purpose, so a trait changing one event does not shift unrelated draws.
type engineConfig struct {
	weights            [4][5]float64
	base               [4][3]float64
	pace               [4][3]float64
	timing             [4][3]float64
	recovery           [4]float64
	recoveryCost       [4]float64
	delayWeights       [9]int
	straightStyle      [4]float64
	finishStyle        [4]float64
	groupInterval      float64
	groupMaxSpread     float64
	earlyNoise         float64
	middleNoiseWidth   float64
	straightNoiseWidth float64
	finishNoiseWidth   float64
}

var engineConfigV1 = engineConfig{
	weights:  [4][5]float64{{.35, .05, .30, .05, .25}, {.25, .20, .15, .10, .30}, {.40, .10, .30, .10, .10}, {.25, .15, .15, .40, .05}},
	base:     [4][3]float64{{18, 13, 8}, {26, 16, 10}, {36, 20, 12}, {48, 24, 15}},
	pace:     [4][3]float64{{.90, 1, 1.25}, {.95, 1, 1.15}, {1, 1, 1}, {1, 1, .95}},
	timing:   [4][3]float64{{.45, .50, .05}, {.35, .55, .10}, {.15, .60, .25}, {.10, .50, .40}},
	recovery: [4]float64{.85, .70, .40, .20}, recoveryCost: [4]float64{8, 5, 3, 1},
	delayWeights:  [9]int{30, 23, 16, 11, 8, 5, 4, 2, 1},
	straightStyle: [4]float64{0, 0, 3, 6},
	finishStyle:   [4]float64{0, 0, 2, 4},
	groupInterval: 2, groupMaxSpread: 1.75,
	earlyNoise: 6, middleNoiseWidth: 12, straightNoiseWidth: 16, finishNoiseWidth: 6,
}

// Version 2 keeps the race rules and tunes the initial pack spacing,
// finishing style scores and independent evaluation noise.
var engineConfigV2 = func() engineConfig {
	config := engineConfigV1
	config.groupInterval = 1.75
	config.groupMaxSpread = 1.53125
	config.straightStyle = [4]float64{0, 3, 4, 0}
	config.finishStyle = [4]float64{0, 2, 2, 0}
	config.middleNoiseWidth = 28
	config.straightNoiseWidth = 48
	config.finishNoiseWidth = 10
	return config
}()

func configForVersion(version string) *engineConfig {
	switch version {
	case EngineConfigVersion:
		return &engineConfigV1
	case EngineConfigVersion2:
		return &engineConfigV2
	default:
		return nil
	}
}

// SupportsEngineConfig reports whether a stored settings version can be replayed.
func SupportsEngineConfig(version string) bool { return configForVersion(version) != nil }

// Underspecified initial tuning values belong to config version 1. Formula
// coefficients specified by the game rules stay alongside their formulas.
const (
	engineEarlyStyle            = .6
	engineRecoveryWisdom        = .002
	engineFlowCloser            = .70
	engineFlowCost              = .25
	engineFallbackSpeed         = 40.0
	engineFallbackChance        = .35
	enginePullWisdom            = 55.0
	enginePullSlope             = .012
	enginePullMaximum           = .6
	engineGroupSpacing          = .35
	engineContestedPaceCutoff   = .30
	engineUncontestedPaceCutoff = .50
	engineMiddleStyle           = .4
	engineMoveThreshold         = 12.0
	engineMoveChance            = .30
	engineMoveScore             = 5.0
	engineMoveCost              = 3.0
	engineRunawayScore          = 5.0
	engineRunawayCost           = 4.0
	engineTimingWisdom          = .002
	engineTimingLeadMargin      = .5
	engineTimingLeadStamina     = 60.0
	engineBlockBase             = .65
	engineBlockWisdom           = .004
	engineBlockMinimum          = .1
	engineBlockPenaltyMinimum   = 3.0
	engineBlockPenaltyWidth     = 5.0
	engineFadeStamina           = 20.0
	engineDuelGuts              = .06
	engineFatigueGuts           = .0025
)

type engineRunner struct {
	// 非公開の比較試験用。RunRace ではゼロ固定で、旧版の評価順を変えない。
	earlyBonus, straightBonus, sharpRate                     float64
	entry                                                    EngineEntry
	a                                                        [5]float64
	wetPower                                                 float64
	turfFactor, wetRate, wetScore, distanceFactor, direction float64
	stamina, position, evaluation, delay                     float64
	style, primary, timing                                   int
	back                                                     bool
	traits                                                   map[string]bool
}

func clamp(v, low, high float64) float64 { return math.Max(low, math.Min(high, v)) }
func randomBits(seed int64, horseID, purpose int) uint64 {
	// SplitMix64 mixes IDs and purposes without depending on traversal order.
	x := uint64(seed) ^ uint64(horseID)*0x9e3779b97f4a7c15 ^ uint64(purpose)*0xbf58476d1ce4e5b9
	x += 0x9e3779b97f4a7c15
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	x ^= x >> 31
	return x
}
func draw(seed int64, id, purpose int) float64 {
	return float64(randomBits(seed, id, purpose)>>11) * (1.0 / (1 << 53))
}
func trait(t map[string]bool, key string) bool { return t[key] }
func phaseScore(r *engineRunner, phase int) float64 {
	s := 0.0
	for i, w := range engineConfigV1.weights[phase] {
		s += r.a[i] * w
	}
	if phase == 0 && r.earlyBonus != 0 {
		s += r.earlyBonus
	}
	if phase == 2 && r.straightBonus != 0 {
		s += r.straightBonus
	}
	return s
}
func event(out *EngineResult, phase, kind string, r *engineRunner, value float64) {
	out.Events = append(out.Events, EngineEvent{phase, kind, r.entry.Horse.ID, value})
}
func snapshot(out *EngineResult, name string, runners []*engineRunner) {
	p := EnginePhase{Name: name}
	for _, r := range runners {
		p.Horses = append(p.Horses, EngineHorseState{r.entry.Horse.ID, r.position, r.stamina, r.style})
	}
	out.Phases = append(out.Phases, p)
}

// ValidateEngineInput checks a frozen input and its supported versions before a start.
func ValidateEngineInput(in EngineInput) error { return validateEngineInput(in) }

func validateEngineInput(in EngineInput) error {
	if in.RaceID == "" || in.EngineVersion != EngineVersion || !SupportsEngineConfig(in.ConfigVersion) {
		return fmt.Errorf("missing race ID or unsupported engine/config version")
	}
	if in.Race.Cancelled || len(in.Entries) < 4 || len(in.Entries) > 8 {
		return fmt.Errorf("race must have 4 to 8 starters and not be cancelled")
	}
	if in.Race.CourseID != in.Course.ID || in.Course.ID <= 0 || in.Course.Straight <= 0 || in.Course.Straight > 1000 || (in.Course.Direction != "left" && in.Course.Direction != "right") {
		return fmt.Errorf("invalid course")
	}
	if in.Course.Corner != "gentle" && in.Course.Corner != "normal" && in.Course.Corner != "sharp" {
		return fmt.Errorf("invalid corner")
	}
	if in.Course.Slope != "flat" && in.Course.Slope != "straight_weak" && in.Course.Slope != "finish_strong" && in.Course.Slope != "middle_medium" {
		return fmt.Errorf("invalid slope")
	}
	validDistance := false
	for _, d := range in.Course.Distances {
		if d == in.Race.Distance {
			validDistance = true
		}
	}
	if !validDistance || in.Race.Distance <= 0 {
		return fmt.Errorf("distance unavailable at course")
	}
	if in.Race.Going != "good" && in.Race.Going != "yielding" && in.Race.Going != "soft" && in.Race.Going != "heavy" {
		return fmt.Errorf("invalid going")
	}
	ids := map[int]int{}
	numbers := map[int]bool{}
	trainerTraits := map[int][]string{}
	for _, e := range in.Entries {
		h := e.Horse
		if h.ID <= 0 || e.Number <= 0 || e.Number > len(in.Entries) || ids[h.ID] != 0 || numbers[e.Number] || h.TrainerID != e.Trainer.ID || e.Trainer.ID <= 0 {
			return fmt.Errorf("invalid or duplicate entry")
		}
		ids[h.ID] = e.Number
		numbers[e.Number] = true
		if _, err := e.Condition.Multiplier(); err != nil {
			return err
		}
		for _, a := range h.Abilities {
			if a < 1 || a > 100 {
				return fmt.Errorf("invalid ability")
			}
		}
		for _, a := range h.Distance {
			if a < -5 || a > 5 {
				return fmt.Errorf("invalid distance aptitude")
			}
		}
		for _, a := range h.Style {
			if a < -3 || a > 10 {
				return fmt.Errorf("invalid style aptitude")
			}
		}
		if h.Left < 0 || h.Right < 0 || h.Left+h.Right != 5 || h.Turf < 0 || h.Dirt < 0 || h.Turf+h.Dirt != 5 || h.Wet < -3 || h.Wet > 3 {
			return fmt.Errorf("invalid aptitude")
		}
		if previous, exists := trainerTraits[e.Trainer.ID]; exists {
			if !sameTraitSet(previous, e.Trainer.Traits) {
				return fmt.Errorf("conflicting trait snapshots for trainer %d", e.Trainer.ID)
			}
		} else {
			if err := validateTraitIDs(e.Trainer.Traits); err != nil {
				return fmt.Errorf("trainer %d: %w", e.Trainer.ID, err)
			}
			trainerTraits[e.Trainer.ID] = e.Trainer.Traits
		}
	}
	if len(in.Race.Entries) > 0 {
		if len(in.Race.Entries) != len(in.Entries) {
			return fmt.Errorf("race entries disagree")
		}
		seen := map[int]bool{}
		for _, e := range in.Race.Entries {
			if seen[e.HorseID] || e.HorseID <= 0 || e.Number <= 0 || ids[e.HorseID] != e.Number {
				return fmt.Errorf("race entries disagree")
			}
			seen[e.HorseID] = true
		}
	}
	return nil
}

func sameTraitSet(validated, other []string) bool {
	if len(validated) != len(other) {
		return false
	}
	for _, id := range validated {
		if !slices.Contains(other, id) {
			return false
		}
	}
	return true
}
func goingFactors(going string) (float64, float64) {
	switch going {
	case "yielding":
		return .30, .10
	case "soft":
		return .65, .30
	case "heavy":
		return 1, .50
	}
	return 0, 0
}
func makeRunner(in EngineInput, e EngineEntry) *engineRunner {
	h := e.Horse
	factor, _ := e.Condition.Multiplier()
	r := &engineRunner{entry: e, traits: map[string]bool{}}
	for _, t := range e.Trainer.Traits {
		r.traits[t] = true
	}
	for i, a := range h.Abilities {
		r.a[i] = clamp(float64(a)*factor, 1, 100)
	}
	// P and S used in wet formulas are condition-adjusted before surface effects.
	r.wetPower = r.a[2]
	g, w := goingFactors(in.Race.Going)
	a := float64(h.Turf)*(1-w) + float64(h.Dirt)*w
	surface := 1 + .02*(a-2.5)
	r.turfFactor = 1 - .035*(a-2.5)
	r.a[0] *= surface
	r.a[2] *= surface
	m := float64(h.Wet)
	if trait(r.traits, "wet") {
		m++
	}
	if trait(r.traits, "poor_wet") {
		m--
	}
	r.wetScore = g * (-3 + 1.2*m + .06*(r.wetPower-50))
	r.wetRate = g * math.Max(0, .12-.02*m-.001*(r.wetPower-50)-.0006*(r.a[1]-50))
	r.distanceFactor = 1 - .055*float64(h.Distance[DistanceGroup(in.Race.Distance)])
	if r.distanceFactor > 1 && trait(r.traits, "distance") {
		r.distanceFactor = 1 + (r.distanceFactor-1)*.8
	}
	if in.Course.Direction == "left" {
		r.direction = .8 * (float64(h.Left) - 2.5)
	} else {
		r.direction = .8 * (float64(h.Right) - 2.5)
	}
	r.stamina = 70 + .6*r.a[1]
	maxStyle := -100
	choices := []int{}
	for i, v := range h.Style {
		if v > maxStyle {
			maxStyle = v
			choices = []int{i}
		} else if v == maxStyle {
			choices = append(choices, i)
		}
	}
	r.primary = choices[int(draw(in.Seed, h.ID, 1)*float64(len(choices)))]
	r.style = r.primary
	return r
}
func fatigue(r *engineRunner) float64 {
	penalty := .8 * math.Max(0, 35-r.stamina) * (1 - engineFatigueGuts*r.a[3])
	if trait(r.traits, "tenacity") {
		penalty *= .8
	}
	return penalty
}
func slopeCost(r *engineRunner, slope string, phase int) float64 {
	base := 0.0
	if slope == "middle_medium" && phase == 1 {
		base = 4
	}
	if slope == "straight_weak" && phase == 2 {
		base = 2
	}
	if slope == "finish_strong" && phase == 3 {
		base = 6
	}
	cost := base * (1.5 - r.wetPower/100)
	if trait(r.traits, "hill") {
		cost *= .7
	}
	return cost
}
func consumption(r *engineRunner, base, pace, extra float64, course Course, phase int) float64 {
	if pace > 1 && trait(r.traits, "pace") {
		pace = 1 + (pace-1)*.5
	}
	if pace > 1 && trait(r.traits, "poor_pace") {
		pace = 1 + (pace-1)*1.3
	}
	wet := r.wetRate
	if trait(r.traits, "rough") {
		wet *= .7
	}
	cost := base * r.distanceFactor * pace * r.turfFactor * (1 + wet)
	if phase == 1 && trait(r.traits, "energy") {
		cost *= .92
	}
	cost += extra + slopeCost(r, course.Slope, phase)
	if phase == 1 && course.Corner == "sharp" {
		// 旧版は乗算と加算を分けず、arm64 での融合積和と丸めも維持する。
		sharp := clamp(1-(r.a[4]+r.wetPower)/200, 0, 1)
		if r.sharpRate == 0 {
			cost += 3 * sharp
		} else {
			cost += 3 * sharp * (1 + r.sharpRate)
		}
	}
	return math.Max(0, cost)
}
func spend(r *engineRunner, amount float64) { r.stamina = math.Max(0, r.stamina-amount) }
func GapDisplay(gap float64) string {
	switch {
	case gap < .05:
		return "ハナ"
	case gap < .15:
		return "アタマ"
	case gap < .30:
		return "クビ"
	case gap < .625:
		return "1/2"
	case gap < .875:
		return "3/4"
	case gap >= 10:
		return "大差"
	default:
		return fmt.Sprintf("%g", math.Round(gap*4)/4)
	}
}
