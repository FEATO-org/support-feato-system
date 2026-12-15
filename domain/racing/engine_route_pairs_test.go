package racing

import (
	"flag"
	"math"
	"slices"
	"testing"
)

var routePairOutput = flag.String("route-pairs", "", "exclusive JSON output for fixed-pair controls")

type routePairStats struct {
	Races, Wins, RankSum, Obstructed, Outside, Split int
	OpeningEnergy, Extra, Loss, FinishFatigue        float64
}

// 対象馬以外、コース・調子・競走乱数を一致させた対照。
// 距離と脚質は今回使わない適性を反対に動かし、持ち点を保つ。
func routePair(t *testing.T, axis string) [2]EngineInput {
	t.Helper()
	in := gateFixture(t, 8, 1)
	in.Race.Going = "soft"
	in.Race.Distance = 3200
	for i := range in.Entries {
		h := &in.Entries[i].Horse
		h.Style = [4]int{0, 5, 0, 0}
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

func countPair(t *testing.T, in EngineInput, id string, total *routePairStats) {
	t.Helper()
	var out EngineResult
	var err error
	if id == "R00" {
		out, err = RunRace(in)
	} else {
		in.EngineVersion, in.ConfigVersion = routeEngine, id
		var tr routeTrace
		out, tr, err = replayRoute(in)
		if err == nil {
			h, a := tr.byID(in.Entries[0].Horse.ID)
			total.OpeningEnergy += h.energy
			if a.outcome != "" {
				total.Obstructed++
			}
			if a.outcome == routeOut {
				total.Outside++
			}
			if a.outcome == routeSplit {
				total.Split++
			}
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range out.Finish {
		if f.HorseID == in.Entries[0].Horse.ID {
			total.Races++
			total.RankSum += f.Rank
			if f.Rank == 1 {
				total.Wins++
			}
			return
		}
	}
	t.Fatal("missing paired runner")
}

// 進路効果だけの対照：仮評価・同一馬ID・相手位置・乱数を固定。
// スタミナは最大体力差、根性は追加消耗後の既存疲労式を通す。
func countRouteEffect(seed int64, axis string, side int, c routeConfig, total *routePairStats) {
	h := routeFixture(2, 0, 0, 60)
	h.left = 18
	guts := 50.0
	v := float64(50 + 30*side)
	switch axis {
	case "outerSpeed":
		h.speed = v
	case "outerGuts":
		guts = v
	case "outerStamina":
		h.left += .6 * (v - 50)
	case "outerWisdom", "splitWisdom":
		h.wisdom = v
	case "splitPower":
		h.power = v
	}
	pack := []routeHorse{routeFixture(1, 0, 1.5, 50), h}
	if axis == "splitPower" || axis == "splitWisdom" {
		pack = append(pack, routeFixture(3, 1, -1.3, 55), routeFixture(4, 2, 0, 55))
	}
	a := planRoute(seed, .2, 55, c, pack, 1)
	actions := make([]routeAction, len(pack))
	actions[1] = a
	priceRoutes(seed, .2, c, pack, actions)
	total.Races++
	if a.moved() {
		if a.outcome == routeOut {
			total.Outside++
		} else {
			total.Split++
		}
		r := engineRunner{stamina: h.left - a.extra}
		r.a[3] = guts
		total.Extra += a.extra
		total.Loss += actions[1].loss
		total.FinishFatigue += fatigue(&r)
	}
}

func TestRouteAxisControls(t *testing.T) {
	size := 128
	if *routePairOutput != "" {
		size = 10000
	}
	report := map[string]map[string][2]routePairStats{}
	for _, id := range []string{"R00", "2-S1", "2-S8"} {
		by := map[string][2]routePairStats{}
		for _, axis := range []string{"speed", "stamina", "power", "guts", "wisdom", "good", "soft", "heavy", "wet", "distance", "direction", "style"} {
			pair := routePair(t, axis)
			a, b := makeRunner(pair[0], pair[0].Entries[0]), makeRunner(pair[1], pair[1].Entries[0])
			switch axis {
			case "heavy":
				if a.turfFactor != b.turfFactor {
					t.Fatal("heavy should blend turf/dirt equally")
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
			var totals [2]routePairStats
			for i := range size {
				for k, in := range pair {
					in.Seed = int64(760000 + i)
					countPair(t, in, id, &totals[k])
				}
			}
			if axis == "heavy" && totals[0] != totals[1] {
				t.Fatal("heavy control changed")
			}
			by[axis] = totals
		}
		report[id] = by
	}
	by := map[string][2]routePairStats{}
	c, _ := routeConfigFor("2-S1")
	for _, axis := range []string{"outerSpeed", "outerGuts", "outerStamina", "outerWisdom", "splitPower", "splitWisdom"} {
		var totals [2]routePairStats
		for i := range size {
			for side := range totals {
				countRouteEffect(int64(760000+i), axis, side, c, &totals[side])
			}
		}
		lo, hi := totals[0], totals[1]
		switch axis {
		case "outerSpeed":
			if lo.Outside != hi.Outside || hi.Loss >= lo.Loss || math.Abs(hi.Extra-lo.Extra) > 1e-10 {
				t.Fatal(axis, totals)
			}
		case "outerGuts":
			if lo.Outside != hi.Outside || hi.FinishFatigue >= lo.FinishFatigue || hi.Loss != lo.Loss {
				t.Fatal(axis, totals)
			}
		case "outerStamina", "outerWisdom":
			if hi.Outside <= lo.Outside {
				t.Fatal(axis, totals)
			}
		case "splitPower", "splitWisdom":
			if hi.Split <= lo.Split {
				t.Fatal(axis, totals)
			}
		}
		by[axis] = totals
	}
	report["routeOnly"] = by
	if *routePairOutput != "" {
		saveRouteData(t, *routePairOutput, report)
	}
}
