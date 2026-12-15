package racing

import (
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
)

type r3FixtureHorse struct {
	lane                    int
	position, score, energy float64
}

func r3GeomHorse(lane int, position, score float64) r3FixtureHorse {
	return r3FixtureHorse{lane, position, score, 65}
}

// 配置の規則はここでは検証しない。期待する地形をそのままR1型にして、
// 実APIからいつ、どの進路を選び得るかを一変数ずつ検査する。
func r3GeometryFixture(t *testing.T, c r3Config, horses ...r3FixtureHorse) (LaneModel, LaneField, [8]r3Forecast) {
	t.Helper()
	m := laneFixture(t, max(4, len(horses)), c.lanes)
	field := LaneField{phase: "middle", model: m}
	var fore [8]r3Forecast
	for i, id := range m.ids[:m.size] {
		p := r3GeomHorse(1, 40+10*float64(i), 55)
		if i < len(horses) {
			p = horses[i]
		}
		h := LaneHorse{EngineHorseState: EngineHorseState{HorseID: id, Position: p.position, Stamina: p.energy, Style: i % 4},
			Number: i + 1, Lane: p.lane, Preferred: p.lane}
		field.horses[i] = h
		fore[i] = r3Forecast{score: p.score, left: max(0, p.energy-20), speed: 50, power: 50, wisdom: 50}
	}
	for _, h := range field.Horses() {
		if field.Occupied(h.Lane, h.Position, h.HorseID) {
			t.Fatalf("bad fixture %+v", h)
		}
	}
	return m, field, fore
}

func TestR3Boundaries(t *testing.T) {
	c, _ := r3Candidate("R3-A")
	lead := r3GeomHorse(1, 1.5, 45)
	me := r3GeomHorse(1, 0, 60)
	for _, tc := range []struct {
		name string
		pack []r3FixtureHorse
		want []string
		out  int
	}{
		{"外だけ", []r3FixtureHorse{lead, me}, []string{r3Outer, r3Held}, 2},
		{"1列が進路途中で失速するので2列外", []r3FixtureHorse{lead, me, r3GeomHorse(2, 1.2, 44)}, []string{r3Outer, r3Held}, 3},
		{"3列外", []r3FixtureHorse{lead, me, r3GeomHorse(2, 1.2, 44), r3GeomHorse(3, 1.2, 44)}, []string{r3Outer, r3Held}, 4},
		{"狭い隙間だけ", []r3FixtureHorse{lead, me, r3GeomHorse(2, -1.25, 55), r3GeomHorse(3, 0, 55)}, []string{r3Split, r3Held}, 0},
		{"狭い隙間と外", []r3FixtureHorse{lead, me, r3GeomHorse(2, -1.25, 55)}, []string{r3Outer, r3Split, r3Held}, 3},
		{"入口で並走馬が塞ぐ", []r3FixtureHorse{lead, me, r3GeomHorse(2, .99, 55)}, []string{r3Held}, 0},
		{"体力0", []r3FixtureHorse{lead, {1, 0, 60, 0}}, []string{r3Held}, 0},
		{"狭い進路に体力不足", []r3FixtureHorse{lead, {1, 0, 60, 20.99}, r3GeomHorse(2, -1.25, 55)}, []string{r3Held}, 0},
		{"前方馬なし", []r3FixtureHorse{me, lead}, []string{""}, 0},
		{"横並びの前方差0", []r3FixtureHorse{r3GeomHorse(2, 0, 45), me}, []string{""}, 0},
		{"同速", []r3FixtureHorse{r3GeomHorse(1, 1.5, 60), me}, []string{""}, 0},
		{"相対速度不足", []r3FixtureHorse{r3GeomHorse(1, 1.5, 53), me}, []string{""}, 0},
		{"後方にいるだけ", []r3FixtureHorse{lead, r3GeomHorse(1, -7, 100)}, []string{""}, 0},
		{"前が低体力なだけ", []r3FixtureHorse{{1, 1.5, 75, 1}, me}, []string{""}, 0},
		{"内に広い空き", []r3FixtureHorse{r3GeomHorse(2, 1.5, 45), r3GeomHorse(2, 0, 60)}, []string{r3Clear}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, middle, fore := r3GeometryFixture(t, c, tc.pack...)
			h := middle.horses[1]
			previous := middle
			seen := map[string]bool{}
			for seed := range 512 {
				var actions [8]r3Decision
				actions[1] = r3Plan(int64(seed), c, middle, h, fore, 55, .2)
				paths, err := r3Resolve(int64(seed), c, m, middle, fore, &actions, .2)
				a := actions[1]
				if err != nil || a.extra > fore[1].left || a.extra < 0 || paths.horses[1].Lane != a.target ||
					!slices.Contains(tc.want, a.outcome) {
					t.Fatalf("impossible outcome %+v %v", a, err)
				}
				seen[a.outcome] = true
				if a.outcome == r3Outer {
					steps := float64(tc.out - h.Lane)
					if a.target != tc.out || a.extra < 2*steps || a.extra >= 3*steps {
						t.Fatalf("wrong outside distance or cost: %+v", a)
					}
				}
				if a.outcome == r3Split && (a.target != 2 || a.extra < 1 || a.extra >= 2 || a.loss > 2) {
					t.Fatalf("invalid narrow clearance: %+v", a)
				}
			}
			if len(seen) != len(tc.want) || previous != middle {
				t.Fatalf("incorrect possibilities: %v", seen)
			}
		})
	}
}

func TestR3SharedReservationAndFader(t *testing.T) {
	c, _ := r3Candidate("R3-A")
	c.weights = [3]float64{0, 40, 0}
	m, middle, fore := r3GeometryFixture(t, c,
		r3FixtureHorse{1, 1.5, 40, 38}, r3GeomHorse(3, 1.5, 41), r3GeomHorse(1, 0, 60),
		r3GeomHorse(3, 0, 60), r3GeomHorse(2, -1.2, 50))
	var actions [8]r3Decision
	for _, i := range []int{2, 3} {
		actions[i] = r3Plan(m.seed, c, middle, middle.horses[i], fore, 55, .2)
		if actions[i].count != 1 || actions[i].paths[0].lane != 2 || actions[i].paths[0].kind != r3Split {
			t.Fatalf("fixture did not compete for same narrow route: %+v", actions[i])
		}
	}
	expected, err := m.ResolvePaths(middle, []LaneRequest{{middle.horses[3].HorseID, []int{2}}, {middle.horses[2].HorseID, []int{2}}})
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := r3Resolve(m.seed, c, m, middle, fore, &actions, .2)
	if err != nil || expected != resolved || (actions[2].outcome == r3Split) == (actions[3].outcome == r3Split) {
		t.Fatal("R3 overrode R1 reservation", err, actions)
	}
	for _, i := range []int{2, 3} {
		a := actions[i]
		if a.outcome == r3Held && (a.extra != 0 || !a.conflict || a.brake <= 0 || a.caught != (i == 2)) {
			t.Fatal("loser charged, allowed pass-through or incorrect fader", a)
		}
	}
	forecast := r3Plan(0, c, middle, middle.horses[2], fore, 55, .2)
	c.entryFade = true
	entry := r3Plan(0, c, middle, middle.horses[2], fore, 55, .2)
	if !forecast.fader || entry.fader {
		t.Fatal("entry and neutral-consumption faders conflated")
	}

	// 先行馬が同じ列から動くと巻き込まれの根拠は消える。下の馬は
	// 自動的に同じ移動をしない。さらに前の同じ列の馬に対しても貫通防止。
	c.entryFade = false
	m, middle, fore = r3GeometryFixture(t, c, r3GeomHorse(1, 3, 42), r3FixtureHorse{1, 1.5, 49, 38}, r3GeomHorse(1, 0, 80))
	actions = [8]r3Decision{}
	actions[1] = r3Decision{frontID: middle.horses[0].HorseID, count: 1, paths: [3]r3Path{{lane: 2, kind: r3Outer, extra: 2.5, loss: 2}}}
	actions[2] = r3Plan(1, c, middle, middle.horses[2], fore, 55, .25)
	_, err = r3Resolve(1, c, m, middle, fore, &actions, .25)
	a := actions[2]
	if err != nil || a.outcome != r3Held || a.caught || !a.frontExited || a.brake <= 0 || (fore[2].score-a.loss-fore[0].score)*.25 > 2+1e-10 {
		t.Fatal("front left but charged wrong fate or let horse through second front", a, err)
	}
}

func TestR3StagedGeometry(t *testing.T) {
	c, _ := r3Candidate("R3-I")
	c.weights = [3]float64{50, 50, 0}
	for _, tc := range []struct {
		at, score float64
		want      bool
	}{
		{2.4, 50, true},  // 入口は空き、早く進出すると交差、待機後だけ安全。
		{2.4, 30, false}, // 待機してもまだ前方馬と交差。
		{.99, 50, false}, // 後で開く予定でもR1の入口予約不可。
	} {
		m, middle, fore := r3GeometryFixture(t, c, r3GeomHorse(1, 1.2, 40), r3GeomHorse(1, 0, 60),
			r3GeomHorse(2, tc.at, tc.score), r3GeomHorse(3, 0, 50))
		var actions [8]r3Decision
		actions[1] = r3Plan(m.seed, c, middle, middle.horses[1], fore, 55, .2)
		_, err := r3Resolve(m.seed, c, m, middle, fore, &actions, .2)
		a := actions[1]
		if err != nil || (a.outcome == r3Outer && a.wait > 0 && a.target == 2) != tc.want {
			t.Fatalf("invalid staged path: %+v %+v %v", tc, a, err)
		}
		if !tc.want && a.outcome != r3Held {
			t.Fatalf("closed staged path accepted: %+v", a)
		}
	}
}

func TestR3FixedSnapshotsAndIsolation(t *testing.T) {
	var stacks = []string{"R3-A", "R3-C", "R3-G", "R3-H"}
	for n := 4; n <= 8; n++ {
		t.Run(string(rune('0'+n)), func(t *testing.T) {
			in := engineFixture(t)
			in.Entries = in.Entries[:n]
			in.ConfigVersion = EngineConfigVersion2
			// engineFixture は Race.Entries を省略している。
			r1, err := RunRaceWithLanes(in, LaneR1())
			if err != nil {
				t.Fatal(err)
			}
			legacy, err := RunRace(in)
			if err != nil || !reflect.DeepEqual(legacy, r1.Result) {
				t.Fatal("R1 changed R0", err)
			}
			for _, id := range stacks {
				trial := in
				trial.EngineVersion, trial.ConfigVersion = r3Engine, id
				if _, err := RunRace(trial); err == nil {
					t.Fatal("runtime engine registered the candidate")
				}
				if _, err := CalculateOdds(trial); err == nil {
					t.Fatal("runtime pricing accepted the candidate")
				}
				got, tr, err := replayR3(trial)
				if err != nil || validateR3Geometry(tr, got) != nil {
					t.Fatal("candidate replay failed", err)
				}
				if id != "R3-G" && tr.fields[2] != r1.Fields[2] {
					t.Fatal("R3 replaced R1 layout")
				}
				raw, _ := json.Marshal(r3Sample{trial, got})
				var saved r3Sample
				if err := json.Unmarshal(raw, &saved); err != nil {
					t.Fatal(err)
				}
				reversed := saved.Input
				reversed.Entries = slices.Clone(reversed.Entries)
				slices.Reverse(reversed.Entries)
				var wg sync.WaitGroup
				for i := range 8 {
					wg.Go(func() {
						frozen := saved.Input
						if i%2 == 0 {
							frozen = reversed
						}
						actual, trace, err := replayR3(frozen)
						if err != nil || trace != tr || !reflect.DeepEqual(actual, got) {
							t.Error("changed with JSON/input order/parallelism", err)
						}
					})
				}
				wg.Wait()
				pub, err := json.Marshal(got.Public())
				if err != nil {
					t.Fatal(err)
				}
				for _, bad := range []string{`"Phases"`, `"Lane"`, `"Value"`, `"Position"`, `"Stamina"`, `"Seed"`, `"Odds"`, r3Engine} {
					if strings.Contains(string(pub), bad) {
						t.Fatal("private field exposed", bad)
					}
				}
				if math.IsNaN(got.Finish[1].Gap) {
					t.Fatal("invalid result")
				}
			}
		})
	}
}
