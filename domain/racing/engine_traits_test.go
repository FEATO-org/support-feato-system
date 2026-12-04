package racing

import (
	"math"
	"testing"
)

func hasEngineEvent(out EngineResult, id int, kind string) bool {
	for _, e := range out.Events {
		if e.HorseID == id && e.Type == kind {
			return true
		}
	}
	return false
}
func phaseHorse(out EngineResult, phase string, id int) EngineHorseState {
	for _, p := range out.Phases {
		if p.Name == phase {
			for _, h := range p.Horses {
				if h.HorseID == id {
					return h
				}
			}
		}
	}
	return EngineHorseState{}
}
func pairedEngineRuns(t *testing.T, in EngineInput, id int, traits ...string) (EngineResult, EngineResult) {
	t.Helper()
	base, err := RunRace(in)
	if err != nil {
		t.Fatal(err)
	}
	changed := in
	changed.Entries = append([]EngineEntry(nil), in.Entries...)
	for i := range changed.Entries {
		if changed.Entries[i].Horse.ID == id {
			changed.Entries[i].Trainer.Traits = traits
		}
	}
	result, err := RunRace(changed)
	if err != nil {
		t.Fatal(err)
	}
	return base, result
}
func cleanTraitFixture(t *testing.T) EngineInput {
	t.Helper()
	in := engineFixture(t)
	for i := range in.Entries {
		in.Entries[i].Trainer.Traits = nil
		in.Entries[i].Trainer.ID = i + 1
		in.Entries[i].Horse.TrainerID = i + 1
		in.Entries[i].Horse.Abilities = [5]int{50, 50, 50, 50, 50}
	}
	return in
}
func TestGateTraitProbabilities(t *testing.T) {
	for _, version := range []string{EngineConfigVersion, EngineConfigVersion2} {
		t.Run("config-"+version, func(t *testing.T) {
			in := cleanTraitFixture(t)
			in.ConfigVersion = version
			id := in.Entries[0].Horse.ID
			baseCount, positive, negative := 0, 0, 0
			for seed := int64(0); seed < 1200; seed++ {
				in.Seed = seed
				b, g := pairedEngineRuns(t, in, id, "gate")
				_, bad := pairedEngineRuns(t, in, id, "bad_gate")
				if hasEngineEvent(b, id, "start_delay") {
					baseCount++
				}
				roll := draw(seed, id, 2)
				baseProbability := .18 - .0014*50
				if hasEngineEvent(b, id, "start_delay") != (roll < baseProbability) ||
					hasEngineEvent(g, id, "start_delay") != (roll < baseProbability*.65) ||
					hasEngineEvent(bad, id, "start_delay") != (roll < baseProbability*1.5) {
					t.Fatal("gate probabilities do not match their specified multipliers")
				}
				if hasEngineEvent(g, id, "start_delay") {
					positive++
					if !hasEngineEvent(b, id, "start_delay") {
						t.Fatal("gate introduced delay")
					}
				}
				if hasEngineEvent(bad, id, "start_delay") {
					negative++
				} else if hasEngineEvent(b, id, "start_delay") {
					t.Fatal("bad gate removed delay")
				}
			}
			if !(positive < baseCount && baseCount < negative) {
				t.Fatalf("gate counts %d %d %d", positive, baseCount, negative)
			}
		})
	}
}

func TestRecoveryAndForcefulTraits(t *testing.T) {
	for _, version := range []string{EngineConfigVersion, EngineConfigVersion2} {
		t.Run("config-"+version, func(t *testing.T) {
			in := cleanTraitFixture(t)
			in.ConfigVersion = version
			id := in.Entries[0].Horse.ID
			in.Entries[0].Horse.Style = [4]int{10, -3, -3, -3}
			recovery, forceful := false, false
			for seed := int64(0); seed < 4000 && (!recovery || !forceful); seed++ {
				in.Seed = seed
				b, r := pairedEngineRuns(t, in, id, "recovery")
				_, f := pairedEngineRuns(t, in, id, "forceful")
				if !hasEngineEvent(b, id, "start_delay") && phaseHorse(b, "early", id) != phaseHorse(r, "early", id) {
					t.Fatal("recovery trait affected a horse without a start delay")
				}
				if hasEngineEvent(b, id, "recovery_failure") && hasEngineEvent(r, id, "recovery_success") {
					var delay float64
					for _, e := range b.Events {
						if e.HorseID == id && e.Type == "start_delay" {
							delay = e.Value
						}
					}
					originalScore := .55*50 + .45*50 + draw(seed, id, 6)*20 - 10
					if originalScore >= 40+40*delay || originalScore+8 < 40+40*delay {
						t.Fatal("recovery bonus did not match +8")
					}
					recovery = true
				}
				if hasEngineEvent(b, id, "recovery_success") || hasEngineEvent(b, id, "recovery_failure") {
					var delay float64
					for _, event := range b.Events {
						if event.HorseID == id && event.Type == "start_delay" {
							delay = event.Value
						}
					}
					difference := phaseHorse(b, "early", id).Stamina - phaseHorse(f, "early", id).Stamina
					if math.Abs(difference-8*delay*.3) < 1e-9 {
						forceful = true
					}
				}
			}
			if !recovery || !forceful {
				t.Fatalf("recovery=%t forceful=%t", recovery, forceful)
			}
		})
	}
}

func TestPullingTraits(t *testing.T) {
	for _, version := range []string{EngineConfigVersion, EngineConfigVersion2} {
		t.Run("config-"+version, func(t *testing.T) {
			in := cleanTraitFixture(t)
			in.ConfigVersion = version
			id := in.Entries[0].Horse.ID
			for i := range in.Entries {
				in.Entries[i].Horse.Style = [4]int{-3, -3, 10, -3}
				in.Entries[i].Horse.Abilities = [5]int{70, 60, 60, 60, 20}
			}
			settling, difficult := false, false
			for seed := int64(0); seed < 3000 && (!settling || !difficult); seed++ {
				in.Seed = seed
				b, s := pairedEngineRuns(t, in, id, "settling")
				_, d := pairedEngineRuns(t, in, id, "difficult")
				if hasEngineEvent(b, id, "pulling") && hasEngineEvent(s, id, "pulling") {
					bs, ss := phaseHorse(b, "early", id), phaseHorse(s, "early", id)
					var cost float64
					for _, event := range b.Events {
						if event.HorseID == id && event.Type == "pulling" {
							cost = event.Value
						}
					}
					if math.Abs(ss.Stamina-bs.Stamina-cost*.5) < 1e-9 {
						settling = true
					}
				}
				if !hasEngineEvent(b, id, "pulling") && hasEngineEvent(d, id, "pulling") {
					difficult = true
				}
			}
			if !settling || !difficult {
				t.Fatalf("settling=%t difficult=%t", settling, difficult)
			}
		})
	}
}

func TestPaceAndDistanceTraits(t *testing.T) {
	for _, version := range []string{EngineConfigVersion, EngineConfigVersion2} {
		t.Run("config-"+version, func(t *testing.T) {
			in := cleanTraitFixture(t)
			in.ConfigVersion = version
			e := in.Entries[0]
			e.Horse.Distance[DistanceGroup(in.Race.Distance)] = -5
			plain := makeRunner(in, e)
			e.Trainer.Traits = []string{"distance"}
			distance := makeRunner(in, e)
			if !(distance.distanceFactor > 1 && distance.distanceFactor < plain.distanceFactor) {
				t.Fatal("distance effect absent")
			}
			e.Trainer.Traits = []string{"pace"}
			pace := makeRunner(in, e)
			e.Trainer.Traits = []string{"poor_pace"}
			poor := makeRunner(in, e)
			base := consumption(plain, 30, 1.25, 0, in.Course, 1)
			adapted := consumption(pace, 30, 1.25, 0, in.Course, 1)
			weaker := consumption(poor, 30, 1.25, 0, in.Course, 1)
			// Compare with identical distance aptitude, pace only changes the increment.
			e.Trainer.Traits = nil
			equal := makeRunner(in, e)
			base = consumption(equal, 30, 1.25, 0, in.Course, 1)
			if !(adapted < base && base < weaker) {
				t.Fatalf("pace costs %.3f %.3f %.3f", adapted, base, weaker)
			}
			if consumption(pace, 30, 1, 0, in.Course, 1) != consumption(equal, 30, 1, 0, in.Course, 1) {
				t.Fatal("pace trait affected neutral pace")
			}
			if consumption(poor, 30, .9, 0, in.Course, 1) != consumption(equal, 30, .9, 0, in.Course, 1) {
				t.Fatal("poor pace affected favorable pace")
			}
		})
	}
}

func TestPoorWetTrait(t *testing.T) {
	for _, version := range []string{EngineConfigVersion, EngineConfigVersion2} {
		t.Run("config-"+version, func(t *testing.T) {
			in := cleanTraitFixture(t)
			in.ConfigVersion = version
			in.Race.Going = "heavy"
			e := in.Entries[0]
			normal := makeRunner(in, e)
			e.Trainer.Traits = []string{"poor_wet"}
			poor := makeRunner(in, e)
			if !(poor.wetScore < normal.wetScore && poor.wetRate > normal.wetRate) {
				t.Fatal("poor_wet did not worsen heavy ground")
			}
			in.Race.Going = "good"
			poor = makeRunner(in, e)
			e.Trainer.Traits = nil
			normal = makeRunner(in, e)
			if poor.wetRate != normal.wetRate || poor.wetScore != normal.wetScore {
				t.Fatal("poor_wet affected good ground")
			}
		})
	}
}

func TestPhaseScoreTraits(t *testing.T) {
	for _, version := range []string{EngineConfigVersion, EngineConfigVersion2} {
		t.Run("config-"+version, func(t *testing.T) {
			in := cleanTraitFixture(t)
			in.ConfigVersion = version
			id := in.Entries[0].Horse.ID
			position, finish, weak, fighting := false, false, false, false
			for seed := int64(0); seed < 1000 && (!position || !finish || !weak || !fighting); seed++ {
				in.Seed = seed
				b, p := pairedEngineRuns(t, in, id, "position")
				if phaseHorse(p, "early", id).Position > phaseHorse(b, "early", id).Position {
					position = true
				}
				b, f := pairedEngineRuns(t, in, id, "finish")
				if phaseHorse(f, "straight", id).Position > phaseHorse(b, "straight", id).Position {
					expected := 5 * (1 - 1/float64(len(in.Entries))) / 5 * (float64(in.Course.Straight) / 400)
					if math.Abs(phaseHorse(f, "straight", id).Position-phaseHorse(b, "straight", id).Position-expected) > 1e-9 {
						t.Fatal("finish bonus must be +5")
					}
					finish = true
				}
				b, w := pairedEngineRuns(t, in, id, "weak_finish")
				if phaseHorse(w, "finish", id).Position < phaseHorse(b, "finish", id).Position {
					expected := -5 * (1 - 1/float64(len(in.Entries))) / 4
					if math.Abs(phaseHorse(w, "finish", id).Position-phaseHorse(b, "finish", id).Position-expected) > 1e-9 {
						t.Fatal("weak_finish penalty must be -5")
					}
					weak = true
				}
				b, g := pairedEngineRuns(t, in, id, "fighting")
				if hasEngineEvent(b, id, "duel") && phaseHorse(g, "finish", id).Position > phaseHorse(b, "finish", id).Position {
					expected := 3 * (1 - 1/float64(len(in.Entries))) / 4
					if math.Abs(phaseHorse(g, "finish", id).Position-phaseHorse(b, "finish", id).Position-expected) > 1e-9 {
						t.Fatal("fighting bonus must be +3")
					}
					fighting = true
				}
			}
			if !position || !finish || !weak || !fighting {
				t.Fatalf("position=%t finish=%t weak=%t fighting=%t", position, finish, weak, fighting)
			}
		})
	}
}

func TestTimingTraits(t *testing.T) {
	for _, version := range []string{EngineConfigVersion, EngineConfigVersion2} {
		t.Run("config-"+version, func(t *testing.T) {
			in := cleanTraitFixture(t)
			in.ConfigVersion = version
			id := in.Entries[0].Horse.ID
			// Middle pace and normal stamina choose the standard target for a trailing horse.
			r := makeRunner(in, in.Entries[0])
			r.style = 2
			r.position = -3
			r.stamina = 50
			others := []*engineRunner{r}
			for i := 1; i < 4; i++ {
				o := makeRunner(in, in.Entries[i])
				o.position = 0
				others = append(others, o)
			}
			normal, smart, early, baseEarly := 0, 0, 0, 0
			for seed := int64(0); seed < 1000; seed++ {
				in.Seed = seed
				for scenario := 0; scenario < 3; scenario++ {
					copies := make([]*engineRunner, len(others))
					for i, o := range others {
						v := *o
						v.traits = map[string]bool{}
						copies[i] = &v
					}
					if scenario == 1 {
						copies[0].traits["timing"] = true
					}
					if scenario == 2 {
						copies[0].traits["early"] = true
					}
					out := EngineResult{Pace: "middle"}
					straightPhase(in, &out, copies)
					weights := engineConfigV1.timing[2]
					if scenario == 1 {
						moveProbability(&weights, 1, .15)
					}
					if scenario == 2 {
						moveProbability(&weights, 0, .15)
					}
					roll := draw(seed, id, 14)
					if hasEngineEvent(out, id, "early") != (roll < weights[0]) ||
						hasEngineEvent(out, id, "standard") != (roll >= weights[0] && roll < weights[0]+weights[1]) {
						t.Fatal("timing selection does not match the stated probabilities")
					}
					if scenario == 0 && hasEngineEvent(out, id, "standard") {
						normal++
					}
					if scenario == 0 && hasEngineEvent(out, id, "early") {
						baseEarly++
					}
					if scenario == 1 && hasEngineEvent(out, id, "standard") {
						smart++
					}
					if scenario == 2 && hasEngineEvent(out, id, "early") {
						early++
					}
				}
			}
			if smart <= normal || early <= baseEarly {
				t.Fatalf("timing standard %d -> %d, early %d -> %d", normal, smart, baseEarly, early)
			}
			chances := engineConfigV1.timing[2]
			before := chances[0]
			moveProbability(&chances, 0, .15)
			if math.Abs(chances[0]-before-.15) > 1e-12 {
				t.Fatal("early trait probability increment")
			}
			chances = engineConfigV1.timing[2]
			before = chances[1]
			moveProbability(&chances, 1, .15)
			if math.Abs(chances[1]-before-.15) > 1e-12 {
				t.Fatal("timing trait probability increment")
			}
		})
	}
}

func TestFightingInactiveWithoutDuel(t *testing.T) {
	for _, version := range []string{EngineConfigVersion, EngineConfigVersion2} {
		t.Run("config-"+version, func(t *testing.T) {
			in := cleanTraitFixture(t)
			in.ConfigVersion = version
			runners := make([]*engineRunner, len(in.Entries))
			withTrait := make([]*engineRunner, len(in.Entries))
			for i, e := range in.Entries {
				runners[i] = makeRunner(in, e)
				runners[i].position = float64(i) * 3
				copy := *runners[i]
				copy.traits = map[string]bool{}
				withTrait[i] = &copy
			}
			withTrait[0].traits["fighting"] = true
			a, b := EngineResult{}, EngineResult{}
			finishPhase(in, &a, runners)
			finishPhase(in, &b, withTrait)
			id := in.Entries[0].Horse.ID
			if hasEngineEvent(a, id, "duel") || phaseHorse(a, "finish", id) != phaseHorse(b, "finish", id) {
				t.Fatal("fighting trait affected a runner without a duel")
			}
		})
	}
}
