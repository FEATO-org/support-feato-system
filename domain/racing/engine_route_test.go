package racing

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
)

func routeFixture(id, lane int, at, score float64) routeHorse {
	return routeHorse{id: id, lane: lane, at: at, score: score, speed: 50, power: 50, wisdom: 50, energy: 65, left: 45}
}

func TestRouteBoundaries(t *testing.T) {
	c, _ := routeConfigFor("2-S1")
	front, me := routeFixture(4, 0, 1.5, 45), routeFixture(2, 0, 0, 60)
	short := func(h routeHorse, energy float64) routeHorse { h.left = energy; return h }
	for _, tc := range []struct {
		name  string
		pack  []routeHorse
		wants []string
	}{
		{"外だけ", []routeHorse{front, me}, []string{routeOut, routeHeld}},
		{"1列先が壁なので2列外", []routeHorse{front, me, routeFixture(9, 1, 1.2, 55)}, []string{routeOut, routeHeld}},
		{"3列外", []routeHorse{front, me, routeFixture(9, 1, 1.2, 55), routeFixture(10, 2, 1.1, 55)}, []string{routeOut, routeHeld}},
		{"隙間だけ", []routeHorse{front, me, routeFixture(9, 1, -1.25, 55), routeFixture(10, 2, 0, 55)}, []string{routeSplit, routeHeld}},
		{"隙間と外", []routeHorse{front, me, routeFixture(9, 1, 2.8, 55)}, []string{routeOut, routeSplit, routeHeld}},
		{"並走馬の外へは飛べない", []routeHorse{front, me, routeFixture(9, 1, .99, 55)}, []string{routeHeld}},
		{"前後とも完全閉鎖", []routeHorse{front, me, routeFixture(9, 1, -.99, 55), routeFixture(10, 1, 1, 55)}, []string{routeHeld}},
		{"体力ゼロ", []routeHorse{front, short(me, 0)}, []string{routeHeld}},
		{"不足なら突破も不可", []routeHorse{front, short(me, .99), routeFixture(9, 1, -1.25, 55)}, []string{routeHeld}},
		{"前方馬なし", []routeHorse{me, front}, []string{""}},
		{"前後同列", []routeHorse{routeFixture(4, 1, 0, 30), me}, []string{""}},
		{"同速", []routeHorse{routeFixture(4, 0, 1.5, 60), me}, []string{""}},
		{"相対加速不足", []routeHorse{routeFixture(4, 0, 1.5, 53), me}, []string{""}},
		{"後方にいるだけ", []routeHorse{front, routeFixture(2, 0, -6, 100)}, []string{""}},
		{"前の失速だけ", []routeHorse{short(routeFixture(4, 0, 1.5, 60), 0), me}, []string{""}},
		{"内に空き", []routeHorse{routeFixture(4, 1, 1.5, 45), routeFixture(2, 1, 0, 60)}, []string{""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seen := map[string]bool{}
			untouched := slices.Clone(tc.pack)
			for seed := range 512 {
				a := planRoute(int64(seed), .2, 55, c, tc.pack, 1)
				seen[a.outcome] = true
				if !slices.Contains(tc.wants, a.outcome) || a.extra < 0 || a.extra > tc.pack[1].left {
					t.Fatalf("impossible route %+v", a)
				}
				if a.outcome == routeOut {
					want := 1
					if strings.HasPrefix(tc.name, "1列") {
						want = 2
					}
					if strings.HasPrefix(tc.name, "3列") {
						want = 3
					}
					if strings.HasPrefix(tc.name, "隙間") {
						want = 2
					}
					if a.target != want || a.extra < 2*float64(want) || a.extra > 3*float64(want) {
						t.Fatalf("wrong distance/cost: %+v", a)
					}
				}
				if a.outcome == routeSplit && (a.target != 1 || a.extra < 1 || a.extra >= 2) {
					t.Fatalf("invalid split: %+v", a)
				}
			}
			if len(seen) != len(tc.wants) || !slices.Equal(untouched, tc.pack) {
				t.Fatalf("outcomes=%v", seen)
			}
		})
	}
	front.left = 19
	me.left = 0
	pack := []routeHorse{front, me}
	a := planRoute(1, .2, 55, c, pack, 1)
	if !a.fading || a.outcome != routeHeld || planRoute(1, .2, 55, c, pack, 0).fading {
		t.Fatal("fader affected the wrong horse")
	}
	c.entryFade = true
	if planRoute(1, .2, 55, c, pack, 1).fading {
		t.Fatal("entry and predicted energy confused")
	}
	c.entryFade = false
	if planRoute(1, .2, 44, c, pack, 1).fading {
		t.Fatal("fast front treated as a fader from low energy alone")
	}
}

func TestRouteConflictAndBraking(t *testing.T) {
	c, _ := routeConfigFor("2-S1")
	// 同時に一本の狭い進路へ。追い付く時刻が異なる場合は早い馬が先。
	pack := []routeHorse{routeFixture(1, 0, 1.5, 40), routeFixture(2, 2, 1.5, 40),
		routeFixture(3, 0, 0, 60), routeFixture(4, 2, 0, 60), routeFixture(5, 1, -1.1, 50)}
	plans := []routeAction{{}, {}, {front: 0, target: 1, outcome: routeSplit, extra: 1, arrival: .7}, {front: 1, target: 1, outcome: routeSplit, extra: 1, arrival: .5}, {}}
	reserveRoutes(0, pack, plans)
	if !plans[2].conflict || plans[2].outcome != routeHeld || plans[2].extra != 0 || plans[3].outcome != routeSplit {
		t.Fatal(plans)
	}
	priceRoutes(1, .2, c, pack, plans)
	if plans[2].loss < 17.5 || plans[2].brake <= 0 || plans[3].loss > 2 {
		t.Fatal("held horse crossed front or split paid twice", plans)
	}
	// 同着の競合は馬ID別乱数で解決し、配列順を変えても勝者が変わらない。
	for seed := range 64 {
		winner := func(reverse bool) int {
			hs := slices.Clone(pack)
			if reverse {
				hs[2], hs[3] = hs[3], hs[2]
			}
			actions := make([]routeAction, len(hs))
			for _, i := range []int{2, 3} {
				actions[i] = routeAction{front: hs[i].lane / 2, target: 1, outcome: routeSplit, arrival: .6}
			}
			reserveRoutes(int64(seed), hs, actions)
			if actions[2].moved() == actions[3].moved() {
				t.Fatal("multiple/missing winners")
			}
			if actions[2].moved() {
				return hs[2].id
			}
			return hs[3].id
		}
		if winner(true) != winner(false) {
			t.Fatal("unstable reservation")
		}
	}
	// 前方の失敗があっても原因を再抽選しない。位置だけを一方向に制約。
	pack = []routeHorse{routeFixture(1, 0, 3, 35), routeFixture(2, 0, 1.5, 60), routeFixture(3, 0, 0, 75)}
	plans = []routeAction{{}, {front: 0, outcome: routeHeld, fading: true}, {front: 1, outcome: routeHeld}}
	priceRoutes(2, .2, c, pack, plans)
	for i := 1; i < len(pack); i++ {
		diff := pack[i-1].at - pack[i].at + .2*((pack[i-1].score-plans[i-1].loss)-(pack[i].score-plans[i].loss))
		if diff < routeBody-1e-10 || plans[2].fading {
			t.Fatal("collision or fader propagated", diff, plans)
		}
	}
}

func assertRouteGeometry(t *testing.T, tr routeTrace, out EngineResult) {
	t.Helper()
	positions := map[int]float64{}
	for _, s := range out.Phases[3].Horses {
		positions[s.HorseID] = s.Position
		if s.Stamina < 0 {
			t.Fatal(s)
		}
	}
	for i, h := range tr.pack {
		a := tr.actions[i]
		if a.outcome == routeHeld && a.released == 0 && positions[tr.pack[a.front].id]-positions[h.id] < routeBody-1e-8 {
			t.Fatal("passed through front", h, a)
		}
		for j, p := range tr.pack[:i] {
			if (h.lane == p.lane || a.target == tr.actions[j].target) && math.Abs(p.at-h.at) < routeBody {
				t.Fatal("overlap", h, p, a)
			}
		}
	}
}

func TestRoutePlacementWithEightAbreast(t *testing.T) {
	pack := make([]routeHorse, 8)
	for i := range pack {
		pack[i] = routeFixture(i+1, 0, 0, 50)
	}
	rev := slices.Clone(pack)
	slices.Reverse(rev)
	for _, lanes := range []int{4, 5} {
		placeRouteLanes(123, lanes, pack)
		placeRouteLanes(123, lanes, rev)
		seen := map[int]bool{}
		for _, h := range pack {
			if seen[h.lane] || h.at != 0 {
				t.Fatal("overlap at equal longitudinal position", h)
			}
			seen[h.lane] = true
		}
		if !slices.Equal(pack, rev) {
			t.Fatal("input-order-dependent transverse positions")
		}
	}
}

func TestRouteIsolationAndRepeatability(t *testing.T) {
	for _, n := range []int{4, 5, 6, 7, 8} {
		for style := range 4 {
			in := gateFixture(t, n, style)
			for seed := range 32 {
				in.Seed = int64(seed)
				old, err := RunRace(in)
				if err != nil {
					t.Fatal(err)
				}
				trial := in
				trial.EngineVersion, trial.ConfigVersion = routeEngine, "2-S1"
				before, _ := json.Marshal(trial)
				out, tr, err := replayRoute(trial)
				if err != nil {
					t.Fatal(err)
				}
				assertRouteGeometry(t, tr, out)
				if !reflect.DeepEqual(old.Phases[:3], out.Phases[:3]) || old.Pace != out.Pace {
					t.Fatal("pre-straight change")
				}
				for _, e := range out.Events {
					if e.Type == "blocked" {
						t.Fatal("legacy block applied")
					}
				}
				after, _ := json.Marshal(trial)
				if !bytes.Equal(before, after) {
					t.Fatal("input changed")
				}
				reversed := gateExchange(trial, 1, n)
				slices.Reverse(reversed.Entries)
				slices.Reverse(reversed.Race.Entries)
				got, trace, err := replayRoute(reversed)
				if err != nil || !reflect.DeepEqual(trace, tr) || !reflect.DeepEqual(got.Phases, out.Phases) || !reflect.DeepEqual(got.Events, out.Events) {
					t.Fatal("stall or input order affected route", seed, err)
				}
				for i, f := range out.Finish {
					if f.HorseID != got.Finish[i].HorseID || f.Gap != got.Finish[i].Gap {
						t.Fatal("stall affected outcome")
					}
				}
			}
		}
	}
	in := gateFixture(t, 8, 0)
	if _, _, err := replayRoute(in); err == nil {
		t.Fatal("unversioned replay")
	}
	in.EngineVersion, in.ConfigVersion = routeEngine, "2-S1"
	if _, err := RunRace(in); err == nil {
		t.Fatal("trial reached production engine")
	}
	if _, err := CalculateOdds(in); err == nil {
		t.Fatal("trial reached pricing")
	}
	for i := 1; i <= 8; i++ {
		id := fmt.Sprintf("2-S%d", i)
		in.ConfigVersion = id
		want, _, err := replayRoute(in)
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() {
				got, _, err := replayRoute(in)
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("non-deterministic %s: %v", id, err)
				}
			})
		}
		wg.Wait()
	}
	in.ConfigVersion = "2-S100"
	if _, _, err := replayRoute(in); err == nil {
		t.Fatal("unknown route profile")
	}
}
func TestRouteReleaseRequiresVerifiedOpening(t *testing.T) {
	c, _ := routeConfigFor("2-S8")
	for _, tc := range []struct {
		name  string
		side  routeHorse
		opens bool
	}{
		{"隣の馬も同じ速度で並走", routeFixture(3, 1, 0, 40), false},
		{"通過途中に交差", routeFixture(3, 1, 2, 45), false},
		{"前に抜けて列が空く", routeFixture(3, 1, 1, 95), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pack := []routeHorse{routeFixture(1, 0, 1.5, 40), routeFixture(2, 0, 0, 80), tc.side}
			actions := []routeAction{{}, {front: 0, outcome: routeHeld}, {target: 1}}
			priceRoutes(5, .2, c, pack, actions)
			strict := actions[1].loss
			releaseRoutes(.2, c.lanes, pack, actions)
			a := actions[1]
			if (a.released > 0) != tc.opens || (a.loss < strict) != tc.opens || (a.extra == 1) != tc.opens {
				t.Fatal(a)
			}
		})
	}
}

func TestRouteTradeoffAndNoDoubleCount(t *testing.T) {
	c, _ := routeConfigFor("2-S1")
	h := routeFixture(3, 1, 0, 64)
	h.speed = 100
	// 内側は狭い隙間、外側は1列で確保可能。突破は低コストだが、
	// 高速馬には外を回った方が加速ロスが小さいケースも残す。
	pack := []routeHorse{routeFixture(2, 1, 1.6, 50), h, routeFixture(4, 0, -1.4, 45)}
	faster, slower := false, false
	for seed := range 256 {
		a := planRoute(int64(seed), .2, 53, c, pack, 1)
		if a.outcome == routeHeld {
			continue
		}
		actions := []routeAction{{}, a, {}}
		priceRoutes(int64(seed), .2, c, pack, actions)
		if a.outcome == routeSplit {
			faster = faster || actions[1].loss < 1
			slower = slower || actions[1].loss > 1
		}
		if a.outcome == routeOut && actions[1].loss != 1 {
			t.Fatal(actions[1])
		}
	}
	if !faster || !slower {
		t.Fatal("no tradeoff")
	}
	// 1馬身内の同列馬だけなら、進路妨害も余分な消費もゼロ。
	in := gateFixture(t, 4, 1)
	var runners []*engineRunner
	for _, e := range in.Entries {
		runners = append(runners, makeRunner(in, e))
	}
	out := EngineResult{Pace: "middle"}
	snapshot(&out, "start", runners)
	snapshot(&out, "early", runners)
	var tr routeTrace
	tr.straight(in, &out, runners, c)
	for _, r := range runners {
		h, a := tr.byID(r.entry.Horse.ID)
		if a.outcome != "" || r.stamina != h.left || r.evaluation != h.score {
			t.Fatal(h, a, r)
		}
	}
}
