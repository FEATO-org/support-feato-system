package racing

import (
	"flag"
	"math"
	"slices"
	"testing"
)

var r3Pairs = flag.String("r3-pairs", "", "exclusive JSON output for fixed-pair #76 controls")

type r3Pair struct {
	Races, Wins, RankSum, Obstructed, Outside, Split int
	OpeningEnergy, Extra, Loss, FinishFatigue        float64
}

// 変える能力・適性以外は同じ馬ID・相手・調子・条件・乱数。
func r3MatchedPair(t *testing.T, axis string) [2]EngineInput {
	t.Helper()
	in := engineFixture(t)
	in.ConfigVersion = EngineConfigVersion2
	prototype := in.Entries[0]
	prototype.Horse.Abilities = [5]int{65, 65, 65, 65, 65}
	prototype.Trainer.Traits = nil
	for i, e := range in.Entries {
		in.Entries[i] = prototype
		in.Entries[i].Horse.ID, in.Entries[i].Number = e.Horse.ID, e.Number
	}
	in.Race.Going = "soft"
	in.Race.Distance = 3200
	for i := range in.Entries {
		h := &in.Entries[i].Horse
		h.Style, h.StylePrimary = [4]int{0, 5, 0, 0}, 1
		h.Distance = [4]int{2, 1, 1, 1}
		h.Left, h.Right, h.Turf, h.Dirt, h.Wet = 3, 2, 3, 2, 0
	}
	pair := [2]EngineInput{in, in}
	pair[1].Entries = slices.Clone(in.Entries)
	for side := range pair {
		h := &pair[side].Entries[0].Horse
		switch axis {
		case "speed", "stamina", "power", "guts", "wisdom":
			key := slices.Index([]string{"speed", "stamina", "power", "guts", "wisdom"}, axis)
			h.Abilities[key] = 50 + 30*side
		case "good", "soft", "heavy":
			pair[side].Race.Going = axis
			h.Turf, h.Dirt = 2+3*side, 3-3*side
		case "wet":
			h.Wet = -3 + 6*side
		case "distance":
			h.Distance[3], h.Distance[0] = -2+6*side, 5-6*side
		case "direction":
			if in.Course.Direction == "left" {
				h.Left, h.Right = side*5, 5-side*5
			} else {
				h.Left, h.Right = 5-side*5, side*5
			}
		case "style":
			h.Style = [4]int{1 - 2*side, 3 + 4*side, 1 - 2*side, 0}
		default:
			t.Fatal(axis)
		}
	}
	return pair
}

func countR3Pair(t *testing.T, in EngineInput, id string, p *r3Pair) {
	t.Helper()
	hid := in.Entries[0].Horse.ID
	var out EngineResult
	var err error
	if id == "R0" {
		out, err = RunRace(in)
	} else {
		trial := in
		trial.EngineVersion, trial.ConfigVersion = r3Engine, id
		var trace r3Trace
		out, trace, err = replayR3(trial)
		if err == nil {
			h, _ := trace.fields[2].Horse(hid)
			a := trace.decisions[h.Number-1]
			p.OpeningEnergy += h.Stamina
			if a.obstructed() {
				p.Obstructed++
			}
			if a.outcome == r3Outer {
				p.Outside++
			}
			if a.outcome == r3Split {
				p.Split++
			}
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range out.Finish {
		if f.HorseID == hid {
			p.Races++
			p.RankSum += f.Rank
			if f.Rank == 1 {
				p.Wins++
			}
			return
		}
	}
	t.Fatal("missing matched runner")
}

// 進路部分だけの因果対照。列、周囲、仕掛け・仮評価・位置・抽選を固定。
// 根性は消耗後の既存疲労式、スタミナは通常消耗後の使用可能量だけ変える。
func countR3Mechanism(t *testing.T, axis string, side, count int, c r3Config) (p r3Pair) {
	t.Helper()
	geometry := []r3FixtureHorse{r3GeomHorse(1, 1.5, 45), r3FixtureHorse{1, 0, 60, 38}}
	if axis == "splitPower" || axis == "splitWisdom" {
		geometry = append(geometry, r3GeomHorse(2, -1.3, 55), r3GeomHorse(3, 0, 55))
	}
	model, field, fore := r3GeometryFixture(t, c, geometry...)
	h := field.horses[1]
	guts, value := 50.0, float64(50+30*side)
	switch axis {
	case "outerSpeed":
		fore[1].speed = value
	case "outerGuts":
		guts = value
	case "outerStamina":
		fore[1].left += .6 * (value - 50)
	case "outerWisdom", "splitWisdom":
		fore[1].wisdom = value
	case "splitPower":
		fore[1].power = value
	default:
		t.Fatal(axis)
	}
	for i := range count {
		seed := int64(760300 + i)
		var actions [8]r3Decision
		actions[1] = r3Plan(seed, c, field, h, fore, 55, .2)
		_, err := r3Resolve(seed, c, model, field, fore, &actions, .2)
		if err != nil {
			t.Fatal(err)
		}
		a := actions[1]
		p.Races++
		if a.outcome == r3Held {
			continue
		}
		switch a.outcome {
		case r3Outer:
			p.Outside++
		case r3Split:
			p.Split++
		default:
			t.Fatal("fixture lost obstruction", a)
		}
		r := engineRunner{stamina: fore[1].left - a.extra}
		r.a[3] = guts
		p.FinishFatigue += fatigue(&r)
		p.Extra += a.extra
		p.Loss += a.loss
	}
	return p
}

func TestR3AxisControls(t *testing.T) {
	size := 128
	if *r3Pairs != "" {
		size = 10000
	}
	report := map[string]map[string][2]r3Pair{}
	for _, id := range []string{"R0", "R3-A", "R3-H", "R3-J"} {
		by := map[string][2]r3Pair{}
		for _, axis := range []string{"speed", "stamina", "power", "guts", "wisdom", "good", "soft", "heavy", "wet", "distance", "direction", "style"} {
			pair := r3MatchedPair(t, axis)
			a, b := makeRunner(pair[0], pair[0].Entries[0]), makeRunner(pair[1], pair[1].Entries[0])
			switch axis {
			case "heavy":
				if a.turfFactor != b.turfFactor {
					t.Fatal("heavy surface mix changed")
				}
			case "good", "soft":
				if b.turfFactor >= a.turfFactor {
					t.Fatal("surface aptitude lost")
				}
			case "power", "wet":
				if b.wetScore <= a.wetScore || b.wetRate >= a.wetRate {
					t.Fatal("wet score or consumption lost")
				}
			case "stamina":
				if b.stamina <= a.stamina || b.wetRate >= a.wetRate {
					t.Fatal("wet stamina effect lost")
				}
			}
			var totals [2]r3Pair
			for i := range size {
				for k, in := range pair {
					in.Seed = int64(760300 + i)
					countR3Pair(t, in, id, &totals[k])
				}
			}
			if axis == "heavy" && totals[0] != totals[1] {
				t.Fatal("heavy independent control changed")
			}
			by[axis] = totals
		}
		report[id] = by
	}
	by := map[string][2]r3Pair{}
	c, _ := r3Candidate("R3-H")
	for _, axis := range []string{"outerSpeed", "outerGuts", "outerStamina", "outerWisdom", "splitPower", "splitWisdom"} {
		lo, hi := countR3Mechanism(t, axis, 0, size, c), countR3Mechanism(t, axis, 1, size, c)
		switch axis {
		case "outerSpeed":
			if lo.Outside != hi.Outside || hi.Loss >= lo.Loss || math.Abs(hi.Extra-lo.Extra) > 1e-10 {
				t.Fatal(axis, lo, hi)
			}
		case "outerGuts":
			if lo.Outside != hi.Outside || hi.FinishFatigue >= lo.FinishFatigue || hi.Loss != lo.Loss {
				t.Fatal(axis, lo, hi)
			}
		case "outerStamina", "outerWisdom":
			if hi.Outside <= lo.Outside {
				t.Fatal(axis, lo, hi)
			}
		case "splitPower", "splitWisdom":
			if hi.Split <= lo.Split {
				t.Fatal(axis, lo, hi)
			}
		}
		by[axis] = [2]r3Pair{lo, hi}
	}
	report["routeOnly"] = by
	if *r3Pairs != "" {
		saveR3(t, *r3Pairs, report)
	}
}
