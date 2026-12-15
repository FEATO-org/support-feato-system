//go:build racing_r4

package racing

import (
	"fmt"
	"math"
	"slices"
	"testing"
)

// #102 は検証専用。旧版の入力は変更せず、合成結果だけに別の版を明記する。
const r4Version = "p023-integrated-r4/1"

type r4Trial struct {
	out EngineResult
	r3Trace
}

func r4Check(t *testing.T, in EngineInput, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s seed %d: %v", in.RaceID, in.Seed, err)
	}
}

// 序盤と直線は別々に切替可能とし、片方だけ通した場合も元の単独試験と突き合わせる。
// 競走の入力はエンジン1/設定2。用途別乱数・価格・体力・配置の独自計算はここに設けない。
func runR4(t *testing.T, in EngineInput, gate string, route bool) *r4Trial {
	t.Helper()
	model, err := NewLaneModel(in, LaneR1())
	r4Check(t, in, err)
	trial := &r4Trial{out: EngineResult{RaceID: in.RaceID, EngineVersion: in.EngineVersion, ConfigVersion: in.ConfigVersion}}
	out := &trial.out
	entries := slices.Clone(in.Entries)
	slices.SortFunc(entries, func(a, b EngineEntry) int { return a.Horse.ID - b.Horse.ID })
	runners := make([]*engineRunner, 0, len(entries))
	for _, e := range entries {
		runners = append(runners, makeRunner(in, e))
	}
	startPhase(in, out, runners)
	trial.fields[0], err = model.Advance(LaneField{}, out.Phases[0], out.Events)
	r4Check(t, in, err)
	trial.fields[1], err = gateR2EarlyStage(in, out, runners, model, trial.fields[0], mustGateR2Candidate(t, gate))
	r4Check(t, in, err)
	middlePhase(in, out, runners)
	trial.fields[2], err = model.Advance(trial.fields[1], out.Phases[2], out.Events)
	r4Check(t, in, err)
	if route {
		c, err := r3Candidate("R3-H")
		r4Check(t, in, err)
		out.EngineVersion, out.ConfigVersion = r4Version, gate+"+R3-H"
		if gate == "R1" {
			out.EngineVersion, out.ConfigVersion = r3Engine, "R3-H"
		}
		trial.fields[3], trial.decisions, err = runR3Straight(in, out, runners, model, trial.fields[2], c)
		r4Check(t, in, err)
	} else {
		straightPhase(in, out, runners)
		trial.fields[3], err = model.Advance(trial.fields[2], out.Phases[3], out.Events)
		r4Check(t, in, err)
	}
	finishPhase(in, out, runners)
	trial.fields[4], err = model.Advance(trial.fields[3], out.Phases[4], out.Events)
	r4Check(t, in, err)
	r4Check(t, in, verifyGateR2Lanes(LaneResult{Result: *out, Config: LaneR1(), Fields: trial.fields}))
	if route {
		r4Check(t, in, validateR3Geometry(trial.r3Trace, *out))
	}
	return trial
}

func equalR4(a, b EngineResult) bool {
	return a.RaceID == b.RaceID && a.EngineVersion == b.EngineVersion && a.ConfigVersion == b.ConfigVersion &&
		a.Pace == b.Pace && slices.Equal(a.Events, b.Events) && slices.Equal(a.Finish, b.Finish) &&
		slices.EqualFunc(a.Phases, b.Phases, func(x, y EnginePhase) bool {
			return x.Name == y.Name && slices.Equal(x.Horses, y.Horses)
		})
}

func r4Prefix(out EngineResult) []EngineEvent {
	i := slices.IndexFunc(out.Events, func(e EngineEvent) bool { return e.Phase == "straight" || e.Phase == "finish" })
	if i < 0 {
		return out.Events
	}
	return out.Events[:i]
}

// 同じ序盤の旧直線との差を馬ごとに検算。旧blocked分を戻してHの損失を一度だけ引き、
// 全馬平均の変化を除く。直線の体力も旧版の通常消耗後から進路分だけ引いた値に一致する。
func r4CheckRoute(in EngineInput, old, next *r4Trial) error {
	if old.out.Pace != next.out.Pace || !slices.Equal(old.fields[:3], next.fields[:3]) ||
		!slices.Equal(r4Prefix(old.out), r4Prefix(next.out)) {
		return fmt.Errorf("route changed a pre-straight state")
	}
	var shifts [8]float64
	total := 0.0
	for i, h := range old.fields[3].Horses() {
		a := next.decisions[i]
		if next.fields[3].horses[i].Stamina != math.Max(0, h.Stamina-a.extra) {
			return fmt.Errorf("duplicate/missing route cost: horse %d", h.HorseID)
		}
		shifts[i] = -a.loss
		for _, e := range old.out.Events {
			if e.HorseID == h.HorseID && e.Type == "blocked" {
				shifts[i] += e.Value
			}
		}
		total += shifts[i]
	}
	for i, h := range old.fields[3].Horses() {
		want := h.Position + (shifts[i]-total/float64(len(in.Entries)))*float64(in.Course.Straight)/2000
		if math.Abs(next.fields[3].horses[i].Position-want) > 1e-9 {
			return fmt.Errorf("duplicate/missing route loss: horse %d", h.HorseID)
		}
	}
	return nil
}

func compareR4(t *testing.T, in EngineInput) map[string]*r4Trial {
	t.Helper()
	base, err := RunRace(in)
	r4Check(t, in, err)
	runs := map[string]*r4Trial{"R0": {out: base}}
	r1, err := RunRaceWithLanes(in, LaneR1())
	r4Check(t, in, err)
	if !equalR4(base, r1.Result) {
		t.Fatalf("%s R1 changed R0", in.RaceID)
	}
	// G1と同じ配置に、G3またはL3の片方だけを減算していることも検算する。
	g1, err := runGateR2Race(in, mustGateR2Candidate(t, "G1"))
	r4Check(t, in, err)
	reversed := in
	reversed.Entries = slices.Clone(in.Entries)
	reversed.Race.Entries = slices.Clone(in.Race.Entries)
	slices.Reverse(reversed.Entries)
	slices.Reverse(reversed.Race.Entries)
	for _, pair := range [][2]string{{"R1", "H"}, {"G3", "R4"}, {"L3", "R4-L3"}} {
		gate, label := pair[0], pair[1]
		before, after := runR4(t, in, gate, false), runR4(t, in, gate, true)
		runs[gate], runs[label] = before, after
		independent := r1
		if gate != "R1" {
			c := mustGateR2Candidate(t, gate)
			independent, err = runGateR2Race(in, c)
			r4Check(t, in, err)
			for i, h := range g1.Fields[1].Horses() {
				h.Stamina = math.Max(0, h.Stamina-c.additionalCost(g1.Fields[0].model, g1.Fields[0].horses[i], h))
				if h != before.fields[1].horses[i] {
					t.Fatalf("%s %s gate cost/placement mismatch", in.RaceID, gate)
				}
			}
		}
		if independent.Fields != before.fields || !equalR4(independent.Result, before.out) ||
			!slices.Equal(gateR2UnchangedRandomEvents(base), gateR2UnchangedRandomEvents(before.out)) {
			t.Fatalf("%s %s isolated replay mismatch", in.RaceID, gate)
		}
		r4Check(t, in, r4CheckRoute(in, before, after))
		var repeat r4Trial
		if gate == "R1" {
			trial := in
			trial.EngineVersion, trial.ConfigVersion = r3Engine, "R3-H"
			repeat.out, repeat.r3Trace, err = replayR3(trial)
			r4Check(t, in, err)
		} else {
			repeat = *runR4(t, reversed, gate, true)
		}
		if after.r3Trace != repeat.r3Trace || !equalR4(after.out, repeat.out) {
			t.Fatalf("%s %s replay mismatch", in.RaceID, label)
		}
	}
	return runs
}

func TestR4Integration(t *testing.T) {
	for n := 4; n <= 8; n++ {
		t.Run(fmt.Sprintf("field-%d", n), func(t *testing.T) {
			t.Parallel()
			for style := range 4 {
				in := gateR2Fixture(t, n, style)
				for seed := range 12 {
					in.Seed = int64(seed)
					runs := compareR4(t, in)
					if seed != 0 {
						continue
					}
					version := runs["R4"].out
					saved := in
					saved.EngineVersion, saved.ConfigVersion = version.EngineVersion, version.ConfigVersion
					if _, err := RunRace(saved); err == nil {
						t.Fatal("test version enabled in RunRace")
					}
					if _, err := CalculateOdds(saved); err == nil {
						t.Fatal("test version enabled in odds")
					}
					// 検算が体力・評価の二重適用を見逃さないことを試す。
					bad := *runs["R4"]
					bad.fields[3].horses[0].Stamina++
					if r4CheckRoute(in, runs["G3"], &bad) == nil {
						t.Fatal("missed stamina mismatch")
					}
					bad = *runs["R4"]
					bad.fields[3].horses[0].Position++
					if r4CheckRoute(in, runs["G3"], &bad) == nil {
						t.Fatal("missed loss mismatch")
					}
				}
			}
		})
	}
}
