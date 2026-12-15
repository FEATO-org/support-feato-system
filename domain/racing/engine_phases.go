package racing

import (
	"fmt"
	"math"
	"sort"
)

// RunRace calculates a complete race solely from its versioned input snapshot.
// It does not modify its input and does not draw a new condition.
func RunRace(in EngineInput) (EngineResult, error) {
	return runRace(in, nil)
}

func runRace(in EngineInput, gate *earlyGateConfig) (EngineResult, error) {
	return runRacePhases(in, gate, straightPhase)
}

// 通常の開始・再生では常に従来の直線を使う。試験用の差し替え口は
// パッケージ内に限定し、凍結入力やプロセス共有の設定からは変更しない。
func runRacePhases(in EngineInput, gate *earlyGateConfig, straight func(EngineInput, *EngineResult, []*engineRunner)) (EngineResult, error) {
	if err := validateEngineInput(in); err != nil {
		return EngineResult{}, err
	}
	if gate != nil && in.ConfigVersion != EngineConfigVersion2 {
		return EngineResult{}, fmt.Errorf("gate study requires engine config 2")
	}
	out := EngineResult{RaceID: in.RaceID, EngineVersion: in.EngineVersion, ConfigVersion: in.ConfigVersion}
	entries := append([]EngineEntry(nil), in.Entries...)
	sort.Slice(entries, func(i, j int) bool { return entries[i].Horse.ID < entries[j].Horse.ID })
	runners := make([]*engineRunner, 0, len(entries))
	for _, e := range entries {
		runners = append(runners, makeRunner(in, e))
	}
	startPhase(in, &out, runners)
	earlyPhase(in, &out, runners, gate)
	middlePhase(in, &out, runners)
	straight(in, &out, runners)
	finishPhase(in, &out, runners)
	for _, phase := range out.Phases {
		for _, horse := range phase.Horses {
			if math.IsNaN(horse.Position) || math.IsInf(horse.Position, 0) || math.IsNaN(horse.Stamina) || math.IsInf(horse.Stamina, 0) {
				return EngineResult{}, fmt.Errorf("non-finite state for horse %d", horse.HorseID)
			}
		}
	}
	return out, nil
}
func startPhase(in EngineInput, out *EngineResult, runners []*engineRunner) {
	for _, r := range runners {
		probability := .18 - .0014*r.a[4]
		if trait(r.traits, "gate") {
			probability *= .65
		}
		if trait(r.traits, "bad_gate") {
			probability *= 1.5
		}
		id := r.entry.Horse.ID
		if draw(in.Seed, id, 2) < clamp(probability, 0, 1) {
			choice := int(draw(in.Seed, id, 3) * 100)
			sum := 0
			for i, weight := range engineConfigV1.delayWeights {
				sum += weight
				if choice < sum {
					r.delay = .2 + .1*float64(i)
					break
				}
			}
			event(out, "start", "start_delay", r, r.delay)
		}
	}
	snapshot(out, "start", runners)
}
func earlyPhase(in EngineInput, out *EngineResult, runners []*engineRunner, gate *earlyGateConfig) {
	// Determine moves from original groups, then place every runner simultaneously.
	config := configForVersion(in.ConfigVersion)
	for _, r := range runners {
		id := r.entry.Horse.ID
		r.evaluation = phaseScore(r, 0) + engineEarlyStyle*float64(r.entry.Horse.Style[r.primary]) + r.direction + r.wetScore + ((draw(in.Seed, id, 4)*2 - 1) * config.earlyNoise)
		if in.Course.Corner == "sharp" {
			r.evaluation += .06*(r.a[4]-50) + .04*(r.wetPower-50)
		}
		if trait(r.traits, "position") {
			r.evaluation += 3
		}
		if gate != nil {
			r.evaluation += gate.score(r.entry.Number, len(runners), r.primary)
		}
	}
	top := [2]float64{math.Inf(-1), math.Inf(-1)}
	for _, r := range runners {
		if r.primary < 2 && r.evaluation > top[r.primary] {
			top[r.primary] = r.evaluation
		}
	}
	for _, r := range runners {
		id := r.entry.Horse.ID
		extra := 0.0
		if r.delay > 0 {
			p := clamp(engineConfigV1.recovery[r.primary]+(r.a[4]-50)*engineRecoveryWisdom, 0, 1)
			if draw(in.Seed, id, 5) < p {
				extra = engineConfigV1.recoveryCost[r.primary] * r.delay
				if trait(r.traits, "forceful") {
					extra *= 1.3
				}
				score := .55*r.a[0] + .45*r.a[2] + draw(in.Seed, id, 6)*20 - 10
				if trait(r.traits, "recovery") {
					score += 8
				}
				if score >= 40+40*r.delay {
					event(out, "early", "recovery_success", r, r.delay)
				} else {
					r.style = min(r.primary+1, 3)
					r.back = r.primary == 3
					event(out, "early", "recovery_failure", r, r.delay)
				}
			} else {
				extra = engineConfigV1.recoveryCost[r.primary] * r.delay * engineFlowCost
				if draw(in.Seed, id, 7) < engineFlowCloser {
					r.style = 3
				} else {
					r.style = r.primary
				}
				event(out, "early", "flow", r, float64(r.style))
			}
		} else if r.primary < 2 {
			if earlyDrop(r, top[r.primary]) {
				r.style = r.primary + 1
				event(out, "early", "drop", r, 0)
			}
		} else if r.primary == 2 {
			// Slow midfield horses fall back first when both movement conditions hold.
			back := r.a[0] < engineFallbackSpeed && draw(in.Seed, id, 8) < engineFallbackChance
			pullProbability := clamp((enginePullWisdom-r.a[4])*enginePullSlope, 0, enginePullMaximum)
			if trait(r.traits, "difficult") {
				pullProbability *= 1.5
			}
			pulling := draw(in.Seed, id, 9) < clamp(pullProbability, 0, 1)
			if back {
				r.style = 3
				event(out, "early", "fall_back", r, 0)
			} else if pulling {
				r.style = 1
				cost := 4 + 4*draw(in.Seed, id, 10)
				if trait(r.traits, "settling") {
					cost *= .5
				}
				extra += cost
				event(out, "early", "pulling", r, cost)
			}
		}
		cost := float64(5-r.style) + extra
		if gate != nil {
			// 脚質確定後、一度だけ外枠の追加消費を計上する。
			cost += gate.cost(r.entry.Number, r.style)
		}
		spend(r, cost)
	}
	for _, r := range runners {
		// Moving changes the applicable style aptitude. Retain the same noise and
		// course components while ranking against the final group.
		r.evaluation += engineEarlyStyle * float64(r.entry.Horse.Style[r.style]-r.entry.Horse.Style[r.primary])
		if gate != nil && r.style != r.primary {
			// 脱落判定に使った第一脚質の補正を、集団内順位では実脚質に置き換える。
			r.evaluation += gate.score(r.entry.Number, len(runners), r.style) -
				gate.score(r.entry.Number, len(runners), r.primary)
		}
	}
	group := 0
	for style := 0; style < 4; style++ {
		members := []*engineRunner{}
		for _, r := range runners {
			if r.style == style {
				members = append(members, r)
			}
		}
		if len(members) == 0 {
			continue
		}
		sort.Slice(members, func(i, j int) bool {
			if members[i].back != members[j].back {
				return !members[i].back
			}
			if members[i].evaluation == members[j].evaluation {
				return members[i].entry.Horse.ID < members[j].entry.Horse.ID
			}
			return members[i].evaluation > members[j].evaluation
		})
		spacing := engineGroupSpacing
		if len(members) > 1 {
			spacing = math.Min(spacing, config.groupMaxSpread/float64(len(members)-1))
		}
		for i, r := range members {
			r.position = -config.groupInterval*float64(group) - spacing*float64(i)
		}
		group++
	}
	snapshot(out, "early", runners)
}
func earlyDrop(r *engineRunner, top float64) bool {
	limit := 60.0
	if r.primary == 0 && trait(r.traits, "front") {
		limit -= 5
	}
	return top-r.evaluation > 15 && r.evaluation < limit
}
func racePace(in EngineInput, runners []*engineRunner) int {
	front := 0
	contested := false
	for _, r := range runners {
		if r.style == 0 {
			front++
			for _, other := range runners {
				if other != r && other.style == 0 && math.Abs(other.position-r.position) <= 1 {
					contested = true
				}
			}
		}
	}
	// Six-runner equivalents; closer front runners are more likely to press.
	n := float64(front) * 6 / float64(len(runners))
	u := draw(in.Seed, 0, 11)
	if front == 0 {
		return 0
	}
	threshold := engineUncontestedPaceCutoff
	if contested {
		threshold = engineContestedPaceCutoff
	}
	if n < 1.5 {
		if u < threshold {
			return 0
		}
		return 1
	}
	if n < 2.5 {
		if u < threshold {
			return 1
		}
		return 2
	}
	return 2
}
func middlePhase(in EngineInput, out *EngineResult, runners []*engineRunner) {
	config := configForVersion(in.ConfigVersion)
	pace := racePace(in, runners)
	out.Pace = []string{"slow", "middle", "high"}[pace]
	group := DistanceGroup(in.Race.Distance)
	avg := 0.0
	for _, r := range runners {
		r.evaluation = phaseScore(r, 1) + r.direction + engineMiddleStyle*float64(r.entry.Horse.Style[r.style]) + draw(in.Seed, r.entry.Horse.ID, 12)*config.middleNoiseWidth - config.middleNoiseWidth/2 - fatigue(r)
		avg += r.evaluation
	}
	avg /= float64(len(runners))
	front := -1
	for i, r := range runners {
		if r.style == 0 && (front < 0 || r.position > runners[front].position) {
			front = i
		}
	}
	otherTop := math.Inf(-1)
	if front >= 0 {
		for j, r := range runners {
			if j != front && r.evaluation > otherTop {
				otherTop = r.evaluation
			}
		}
	}
	for i, r := range runners {
		extra := 0.0
		if i == front {
			if r.evaluation-otherTop >= 20 {
				r.evaluation += engineRunawayScore
				extra += engineRunawayCost
				event(out, "middle", "runaway", r, engineRunawayCost)
			}
		}
		if r.style >= 2 && r.evaluation-avg > engineMoveThreshold && draw(in.Seed, r.entry.Horse.ID, 13) < engineMoveChance {
			r.evaluation += engineMoveScore
			extra += engineMoveCost
			event(out, "middle", "move_up", r, engineMoveCost)
		}
		factor := engineConfigV1.pace[r.style][pace]
		// The high-pace weakness applies only to a high pace, not other causes.
		if pace != 2 && trait(r.traits, "poor_pace") && factor > 1 {
			factor = 1
		}
		spend(r, consumption(r, engineConfigV1.base[group][0], factor, extra, in.Course, 1))
	}
	updatePositions(runners, 10, 1)
	snapshot(out, "middle", runners)
}
func moveProbability(weights *[3]float64, target int, amount float64) {
	amount = clamp(amount, 0, 1-weights[target])
	others := 1 - weights[target]
	if others == 0 {
		return
	}
	for i := range weights {
		if i != target {
			weights[i] *= (others - amount) / others
		}
	}
	weights[target] += amount
}

// 進路妨害を入れる前の仕掛け・直線評価と通常消耗。比較試験では各馬の
// コピーに適用し、全馬を見終わるまで実際の体力や位置を変更しない。
func straightForecast(in EngineInput, pace string, lead float64, r *engineRunner) (string, float64) {
	config := configForVersion(in.ConfigVersion)
	group := DistanceGroup(in.Race.Distance)
	id := r.entry.Horse.ID
	target := 1
	if r.stamina < 35 || pace == "high" {
		target = 2
	} else if lead-r.position < engineTimingLeadMargin && r.stamina > engineTimingLeadStamina {
		target = 0
	}
	chances := engineConfigV1.timing[r.style]
	moveProbability(&chances, target, math.Max(0, (r.a[4]-50)*engineTimingWisdom))
	if trait(r.traits, "timing") {
		moveProbability(&chances, target, .15)
	}
	if trait(r.traits, "early") {
		moveProbability(&chances, 0, .15)
	}
	d := draw(in.Seed, id, 14)
	r.timing = 2
	if d < chances[0] {
		r.timing = 0
	} else if d < chances[0]+chances[1] {
		r.timing = 1
	}
	r.evaluation = phaseScore(r, 2) + r.wetScore + draw(in.Seed, id, 15)*config.straightNoiseWidth - config.straightNoiseWidth/2 - fatigue(r)
	r.evaluation += config.straightStyle[r.style]
	if trait(r.traits, "finish") {
		r.evaluation += 5
	}
	extra, timing := 1.0, "standard"
	if r.timing == 0 {
		r.evaluation += 5
		extra = 1.2
		timing = "early"
	} else if r.timing == 2 {
		r.evaluation -= 3
		timing = "late"
	}
	return timing, consumption(r, engineConfigV1.base[group][1]*extra, 1, 0, in.Course, 2)
}

func straightPhase(in EngineInput, out *EngineResult, runners []*engineRunner) {
	lead := math.Inf(-1)
	for _, r := range runners {
		lead = math.Max(lead, r.position)
	}
	for _, r := range runners {
		id := r.entry.Horse.ID
		timing, cost := straightForecast(in, out.Pace, lead, r)
		event(out, "straight", timing, r, 0)
		ahead := 0
		for _, other := range runners {
			if other.position > r.position && other.position-r.position <= 1 {
				ahead++
			}
		}
		if ahead >= 2 && draw(in.Seed, id, 16) < clamp(engineBlockBase-engineBlockWisdom*r.a[4], engineBlockMinimum, engineBlockBase) {
			penalty := engineBlockPenaltyMinimum + engineBlockPenaltyWidth*draw(in.Seed, id, 17)
			r.evaluation -= penalty
			event(out, "straight", "blocked", r, penalty)
		}
		spend(r, cost)
		if r.stamina < engineFadeStamina {
			event(out, "straight", "fade", r, r.stamina)
		}
	}
	updatePositions(runners, 5, float64(in.Course.Straight)/400)
	snapshot(out, "straight", runners)
}
func finishPhase(in EngineInput, out *EngineResult, runners []*engineRunner) {
	config := configForVersion(in.ConfigVersion)
	group := DistanceGroup(in.Race.Distance)
	for _, r := range runners {
		id := r.entry.Horse.ID
		r.evaluation = phaseScore(r, 3) + draw(in.Seed, id, 18)*config.finishNoiseWidth - config.finishNoiseWidth/2 - fatigue(r)
		r.evaluation += config.finishStyle[r.style]
		if r.timing == 2 {
			r.evaluation += 5
		}
		if trait(r.traits, "weak_finish") {
			r.evaluation -= 5
		}
		duel := false
		for _, other := range runners {
			if other != r && math.Abs(other.position-r.position) <= 1 {
				duel = true
				break
			}
		}
		if duel {
			r.evaluation += engineDuelGuts * (r.a[3] - 50)
			if trait(r.traits, "fighting") {
				r.evaluation += 3
			}
			event(out, "finish", "duel", r, 0)
		}
		spend(r, consumption(r, engineConfigV1.base[group][2], 1, 0, in.Course, 3))
	}
	updatePositions(runners, 4, 1)
	snapshot(out, "finish", runners)
	ordered := append([]*engineRunner(nil), runners...)
	sort.Slice(ordered, func(i, j int) bool {
		return finishLess(in.Seed, ordered[i], ordered[j])
	})
	for i, r := range ordered {
		f := EngineFinish{HorseID: r.entry.Horse.ID, Number: r.entry.Number, Rank: i + 1}
		if i > 0 {
			f.Gap = math.Max(0, ordered[i-1].position-r.position)
			f.GapDisplay = GapDisplay(f.Gap)
		}
		out.Finish = append(out.Finish, f)
	}
}
func finishLess(seed int64, first, second *engineRunner) bool {
	if first.position != second.position {
		return first.position > second.position
	}
	a, b := draw(seed, first.entry.Horse.ID, 19), draw(seed, second.entry.Horse.ID, 19)
	if a != b {
		return a > b
	}
	return first.entry.Horse.ID < second.entry.Horse.ID
}
func updatePositions(runners []*engineRunner, divisor, multiplier float64) {
	mean := 0.0
	for _, r := range runners {
		mean += r.evaluation
	}
	mean /= float64(len(runners))
	for _, r := range runners {
		r.position += (r.evaluation - mean) / divisor * multiplier
	}
}
