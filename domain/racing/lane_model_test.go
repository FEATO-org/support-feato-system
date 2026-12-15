package racing

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"runtime"
	"slices"
	"sync"
	"testing"
)

func laneFixture(t *testing.T, n int, config LaneConfig) LaneModel {
	t.Helper()
	in := engineFixture(t)
	in.Entries = in.Entries[:n]
	m, err := NewLaneModel(in, config)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func lanePhase(m LaneModel, name string, positions ...float64) EnginePhase {
	p := EnginePhase{Name: name}
	for i, id := range m.ids[:m.size] {
		s := EngineHorseState{HorseID: id, Stamina: 80, Style: i % 4}
		if len(positions) > 0 {
			s.Position = positions[i]
		}
		p.Horses = append(p.Horses, s)
	}
	return p
}

func laneAdvance(t *testing.T, m LaneModel, prev LaneField, p EnginePhase, events ...EngineEvent) LaneField {
	t.Helper()
	before := prev
	f, err := m.Advance(prev, p, events)
	if err != nil || prev != before || f.Phase() != p.Name || len(f.Horses()) != m.size {
		t.Fatalf("%s: invalid transition: %v", p.Name, err)
	}
	for _, s := range p.Horses {
		h, ok := f.Horse(s.HorseID)
		if !ok || h.Lane < 1 || h.Lane > m.size || h.EngineHorseState != s {
			t.Fatalf("%s: lost horse or changed state %+v", p.Name, h)
		}
		for _, other := range f.Horses() {
			if h.HorseID != other.HorseID && h.Lane == other.Lane && math.Abs(h.Position-other.Position) < m.config.MinGap {
				t.Fatalf("%s: overlapping horses %d and %d", p.Name, h.HorseID, other.HorseID)
			}
		}
	}
	return f
}

func TestLaneFullFieldTiesAndCapacity(t *testing.T) {
	for n := 4; n <= 8; n++ {
		for base := 3; base <= 5; base++ {
			cfg := LaneR1()
			cfg.BaseLanes = base
			m := laneFixture(t, n, cfg)
			if m.base() != min(n, base) {
				t.Fatal("base not clamped")
			}
			for style := range 4 {
				var prev LaneField
				for _, name := range lanePhases {
					p := lanePhase(m, name)
					for j := range p.Horses {
						p.Horses[j].Style = style
					}
					f := laneAdvance(t, m, prev, p)
					slices.Reverse(p.Horses)
					if alternate := laneAdvance(t, m, prev, p); alternate != f {
						t.Fatalf("order-dependent tie in %s", name)
					}
					extended := 0
					for j, h := range f.Horses() {
						if name == "start" && h.Lane != j+1 {
							t.Fatal("start is not the entry number")
						}
						if h.Lane > m.base() {
							extended++
						}
						if name != "start" && name != "early" && h.Lane != prev.horses[j].Lane {
							t.Fatal("lost occupied extension")
						}
					}
					if extended != max(0, n-base) {
						t.Fatalf("failed to fit %d in %d lanes", n, base)
					}
					prev = f
				}
			}
		}
	}
	a := LaneHorse{EngineHorseState: EngineHorseState{HorseID: 1}}
	b := LaneHorse{EngineHorseState: EngineHorseState{HorseID: 2}}
	if lanePriority(a, b, 1, 2) <= 0 || lanePriority(a, b, 2, 2) >= 0 {
		t.Fatal("tie must use independent key then horse ID")
	}
	a.Position = .01
	if lanePriority(a, b, 0, 2) >= 0 {
		t.Fatal("position must win before hash")
	}
}

func TestLaneRelationsAndBoundaries(t *testing.T) {
	c := LaneR1()
	c.Jitter = 0
	m := laneFixture(t, 8, c)
	start := laneAdvance(t, m, LaneField{}, lanePhase(m, "start"))
	f := laneAdvance(t, m, start, lanePhase(m, "early", 3, 1.5, 1, 0, -.25, -2, 5, 7))
	for i, h := range f.Horses() {
		if want := 1 + i*4/8; h.Lane != want || h.Preferred != want || h.Forced {
			t.Fatalf("target: %+v", h)
		}
	}
	id := m.ids[3]
	if front, ok := f.Nearest(id, true); !ok || front.Other.HorseID != m.ids[2] || front.PositionGap != 1 {
		t.Fatal("nearest ahead")
	}
	if back, ok := f.Nearest(m.ids[2], false); !ok || back.Other.HorseID != id || back.PositionGap != -1 {
		t.Fatal("nearest behind")
	}
	if _, ok := f.Nearest(id, false); ok {
		t.Fatal("unexpected horse behind")
	}
	near := f.Neighbors(id, 1.5, 1)
	if len(near) != 3 || near[0].LaneGap != -1 || near[1].LaneGap != 0 || near[2].LaneGap != 1 || f.Density(id, 1.5, 1) != 3 {
		t.Fatalf("wrong rectangle %+v", near)
	}
	inside, outside := f.Adjacent(id)
	if !inside || outside || f.Occupied(2, -1, 0) || !f.Occupied(2, -.999, 0) || f.Occupied(2, 0, id) ||
		!f.Occupied(0, 0, id) || !f.Occupied(9, 0, id) || !f.Occupied(1, math.NaN(), 0) {
		t.Fatal("invalid occupancy boundary")
	}
	if yes, _ := start.Adjacent(m.ids[0]); yes {
		t.Fatal("inner boundary open")
	}
	if _, yes := start.Adjacent(m.ids[7]); yes {
		t.Fatal("outer boundary open")
	}
	if h, ok := f.Horse(999); ok || h.Lane != 0 || f.Density(999, 2, 2) != 0 {
		t.Fatal("missing lane must not become innermost")
	}
	copyOf := f.Horses()
	copyOf[0].Lane = 42
	if f.horses[0].Lane != 1 {
		t.Fatal("mutable slice escaped")
	}
}

func TestLaneMiddleReadsBothSnapshots(t *testing.T) {
	cfg := LaneR1()
	cfg.Jitter, cfg.InwardChance = 0, 0
	m := laneFixture(t, 8, cfg)
	start := laneAdvance(t, m, LaneField{}, lanePhase(m, "start"))
	early := laneAdvance(t, m, start, lanePhase(m, "early", 12, 10, 3, 1, -4, -6, -10, -12))
	current := lanePhase(m, "middle", 12, 10, 3, 2, -4, -6, -10, -12)
	ev := EngineEvent{Phase: "middle", Type: "move_up", HorseID: m.ids[3]}
	regular := laneAdvance(t, m, early, current)
	up := laneAdvance(t, m, early, current, ev)
	if regular.horses[3].Lane != 1 || up.horses[3].Lane != 3 || early.horses[3].Lane != 2 {
		t.Fatal("closing direction")
	}
	current.Horses[3].Position = 3.4
	passed := laneAdvance(t, m, early, current)
	if passed.horses[3].Lane != 3 || passed.horses[2].Lane != 2 || passed.horses[3].Position != 3.4 {
		t.Fatal("changed overtake or voluntary retreat")
	}
	// 旧座標では内側が空いていても、新しい前後座標に重なる場合は候補にしない。
	current.Horses[3].Position = 2
	current.Horses[1].Position = 2.1
	if got := laneAdvance(t, m, early, current); got.horses[3].Preferred != 3 {
		t.Fatal("used stale occupancy")
	}
	cfg.InwardChance = 1
	m = laneFixture(t, 8, cfg)
	start = laneAdvance(t, m, LaneField{}, lanePhase(m, "start"))
	coords := []float64{12, 10, 3, 1, -4, -6, -10, -12}
	early = laneAdvance(t, m, start, lanePhase(m, "early", coords...))
	middle := laneAdvance(t, m, early, lanePhase(m, "middle", coords...))
	for i, h := range middle.Horses() {
		if h.Lane != max(1, early.horses[i].Lane-1) || h.Forced {
			t.Fatal("one-step drift")
		}
	}
}

func TestLaneVoluntaryLimitAndForcedException(t *testing.T) {
	for _, limit := range []int{1, 2} {
		cfg := LaneR1()
		cfg.Jitter, cfg.InwardChance, cfg.MoveLimit = 0, 0, limit
		m := laneFixture(t, 8, cfg)
		start := laneAdvance(t, m, LaneField{}, lanePhase(m, "start"))
		early := laneAdvance(t, m, start, lanePhase(m, "early", 3, 1, 0, -2, -4, -6, -8, -10))
		// 2番は前へ接近したが隣が埋まり2レーン先にだけ空きがある。
		middle := laneAdvance(t, m, early, lanePhase(m, "middle", 3, 1.8, 1.45, -2, -4, -6, -8, -10))
		wanted := 1
		if limit == 2 {
			wanted = 3
		}
		if h := middle.horses[1]; h.Lane != wanted || h.Forced {
			t.Fatalf("limit %d: %+v", limit, h)
		}
		// 前後座標が全馬一致した場合は自主上限を超える強制再配置が必要になる。
		crowded := laneAdvance(t, m, early, lanePhase(m, "middle"))
		exception := false
		for i, h := range crowded.Horses() {
			if absLane(h.Lane-early.horses[i].Lane) > limit {
				if !h.Forced {
					t.Fatal("unmarked forced allocation")
				}
				exception = true
			}
		}
		if !exception {
			t.Fatal("missing dense-field exception")
		}
	}
}

func TestLaneEarlyConsumptionProjection(t *testing.T) {
	m := laneFixture(t, 6, LaneR1())
	start := laneAdvance(t, m, LaneField{}, lanePhase(m, "start"))
	p := lanePhase(m, "early", 2, 1, 0, -1, -2, -3)
	early := laneAdvance(t, m, start, p)
	before := early
	p.Horses[0].Stamina = 0
	slices.Reverse(p.Horses)
	updated, err := early.WithStamina(p)
	if err != nil || early != before || updated.horses[0].Stamina != 0 {
		t.Fatalf("projection: %v", err)
	}
	before.horses[0].Stamina = 0
	if before != updated {
		t.Fatal("consumption changed allocation")
	}
	next := p
	next.Name = "middle"
	_ = laneAdvance(t, m, updated, next)
	p.Horses[0].Stamina = 81
	if _, err := early.WithStamina(p); err == nil {
		t.Fatal("stamina increased")
	}
	p.Horses[0].Stamina = 80
	p.Horses[0].Position++
	if _, err := early.WithStamina(p); err == nil {
		t.Fatal("repositioned on consumption")
	}
}

func TestLanePathReservationAndStraightHandoff(t *testing.T) {
	cfg := LaneR1()
	cfg.InwardChance, cfg.Jitter = 0, 0
	m := laneFixture(t, 4, cfg)
	start := laneAdvance(t, m, LaneField{}, lanePhase(m, "start"))
	for _, lead := range []float64{.3, 0} {
		early := laneAdvance(t, m, start, lanePhase(m, "early", lead, 0, 5, -5))
		middle := laneAdvance(t, m, early, lanePhase(m, "middle", lead, 0, 5, -5))
		before := middle
		req := []LaneRequest{{m.ids[0], []int{3}}, {m.ids[1], []int{3, 1}}}
		paths, err := m.ResolvePaths(middle, req)
		slices.Reverse(req)
		alt, err2 := m.ResolvePaths(middle, req)
		if err != nil || err2 != nil || middle != before || paths != alt {
			t.Fatal("order-dependent path resolution")
		}
		winner := 0
		if lead == 0 && randomBits(m.seed, m.ids[1], lanePathPurpose) > randomBits(m.seed, m.ids[0], lanePathPurpose) {
			winner = 1
		}
		if paths.horses[winner].Lane != 3 || paths.horses[1-winner].Lane != 2-winner {
			t.Fatal("winner or reserved origin incorrect")
		}
		straight := laneAdvance(t, m, paths, lanePhase(m, "straight", lead, 0, 5, -5))
		for i, h := range straight.Horses() {
			if h.Lane != paths.horses[i].Lane || h.Forced {
				t.Fatal("lost chosen path at straight")
			}
		}
		// 進路確定後に直線で別の馬と重なる場合だけ、後方馬を最小限再配置する。
		shift := laneAdvance(t, m, paths, lanePhase(m, "straight", lead, 0, .5, -5))
		if shift.horses[2].Lane != 3 || !shift.horses[winner].Forced || shift.horses[3].Lane != 4 {
			t.Fatal("straight occupancy")
		}
		_ = laneAdvance(t, m, shift, lanePhase(m, "finish", 0, 0, 0, 0))
		for _, bad := range [][]LaneRequest{{{m.ids[0], []int{5}}}, {{m.ids[0], nil}, {m.ids[0], nil}}, {{999, nil}}} {
			if _, err := m.ResolvePaths(middle, bad); err == nil {
				t.Fatal("invalid request accepted")
			}
		}
	}
}

func TestLaneRejectsInvalidVersionsAndPhases(t *testing.T) {
	in := engineFixture(t)
	for _, change := range []func(*LaneConfig){
		func(c *LaneConfig) { c.Version = "" }, func(c *LaneConfig) { c.Version = "R2" },
		func(c *LaneConfig) { c.MoveLimit = 3 }, func(c *LaneConfig) { c.InwardChance = math.NaN() },
		func(c *LaneConfig) { c.MinGap = 0 }, func(c *LaneConfig) { c.InnerBias = math.Inf(1) },
	} {
		cfg := LaneR1()
		change(&cfg)
		if _, err := RunRaceWithLanes(in, cfg); err == nil {
			t.Fatal("invalid config accepted")
		}
	}
	m := laneFixture(t, 8, LaneR1())
	start := laneAdvance(t, m, LaneField{}, lanePhase(m, "start"))
	if _, err := m.Advance(start, lanePhase(m, "middle"), nil); err == nil {
		t.Fatal("skipped early")
	}
	if _, err := m.ResolvePaths(start, nil); err == nil {
		t.Fatal("path outside middle")
	}
	other := m
	other.seed++
	if _, err := other.Advance(start, lanePhase(m, "early"), nil); err == nil {
		t.Fatal("mixed seeds")
	}
	for _, change := range []func(*EnginePhase){
		func(p *EnginePhase) { p.Horses[1] = p.Horses[0] }, func(p *EnginePhase) { p.Horses = p.Horses[:7] },
		func(p *EnginePhase) { p.Horses[0].HorseID = 999 }, func(p *EnginePhase) { p.Horses[0].Position = math.NaN() },
		func(p *EnginePhase) { p.Horses[0].Stamina = -1 }, func(p *EnginePhase) { p.Horses[0].Style = 4 },
	} {
		p := lanePhase(m, "early")
		change(&p)
		if _, err := m.Advance(start, p, nil); err == nil {
			t.Fatal("invalid phase accepted")
		}
	}
	in.ConfigVersion = LaneVersionR1
	if _, err := RunRace(in); err == nil {
		t.Fatal("R1 enabled through production config")
	}
}

func TestLaneReplayConcurrentAndLegacyJSON(t *testing.T) {
	for _, version := range []string{EngineConfigVersion, EngineConfigVersion2} {
		in := engineFixture(t)
		in.ConfigVersion = version
		for _, e := range in.Entries {
			in.Race.Entries = append(in.Race.Entries, Entry{HorseID: e.Horse.ID, Number: e.Number})
		}
		original, _ := json.Marshal(in)
		legacy, err := RunRace(in)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(legacy)
		if version == EngineConfigVersion2 && runtime.GOARCH == "amd64" {
			if got := fmt.Sprintf("%x", sha256.Sum256(raw)); got != "6d09b88fd1ab1d2c9ae5398c06cc1f9f650c3e0fcb357787280d5547289c40e3" {
				t.Fatalf("legacy config 2 changed: %s", got)
			}
		}
		var replay EngineInput
		if err := json.Unmarshal(original, &replay); err != nil {
			t.Fatal(err)
		}
		want, err := RunRaceWithLanes(replay, LaneR1())
		if err != nil || !reflect.DeepEqual(legacy, want.Result) {
			t.Fatal("legacy replay drift")
		}
		pub, _ := json.Marshal(want.Result.Public())
		after, _ := json.Marshal(replay)
		if !bytes.Equal(original, after) || bytes.Contains(raw, []byte("Lane")) || bytes.Contains(pub, []byte("Lane")) {
			t.Fatal("changed input or leaked lane")
		}
		slices.Reverse(in.Entries)
		slices.Reverse(in.Race.Entries)
		var wg sync.WaitGroup
		for i := range 32 {
			wg.Go(func() {
				ordered := in
				if i%2 == 0 {
					ordered = replay
				}
				got, err := RunRaceWithLanes(ordered, LaneR1())
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Error("lane result depends on order or concurrency")
				}
			})
		}
		wg.Wait()
	}
}
