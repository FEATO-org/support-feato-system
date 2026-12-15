package racing

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"runtime"
	"slices"
	"testing"
)

// e843a29（#108 の変更前）で採取。設定版1同様、他アーキの末尾桁は未検証。
func TestGateR2VersionTwoFrozenResult(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("version-2 reference was captured on amd64")
	}
	in := engineFixture(t)
	in.ConfigVersion = EngineConfigVersion2
	result, err := RunRace(in)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(raw)); got != "6d09b88fd1ab1d2c9ae5398c06cc1f9f650c3e0fcb357787280d5547289c40e3" {
		t.Fatalf("version-2 race changed: SHA-256 %s", got)
	}
}

func mustGateR2Candidate(t *testing.T, name string) gateR2Candidate {
	t.Helper()
	candidate, ok := gateR2CandidateByName(name)
	if !ok {
		t.Fatalf("unknown gate candidate %q", name)
	}
	return candidate
}

func gateR2Fixture(t *testing.T, n, style int) EngineInput {
	t.Helper()
	in := engineFixture(t)
	in.ConfigVersion = EngineConfigVersion2
	in.Entries = in.Entries[:n]
	in.Course.Corner = "normal"
	// 馬ID以外は同じ馬を用意。脚質同点は作らず、調教師特性も入れない。
	prototype := in.Entries[0]
	prototype.Horse.Abilities = [5]int{65, 65, 65, 65, 65}
	prototype.Horse.Style = [4]int{}
	prototype.Horse.Style[style] = 5
	prototype.Horse.StylePrimary = style
	prototype.Trainer.Traits = nil
	for i := range in.Entries {
		id := in.Entries[i].Horse.ID
		in.Entries[i] = prototype
		in.Entries[i].Horse.ID, in.Entries[i].Number = id, i+1
		in.Race.Entries = append(in.Race.Entries, Entry{HorseID: id, Number: i + 1})
	}
	return in
}

func gateR2Exchange(in EngineInput, a, b int) EngineInput {
	in.Entries = slices.Clone(in.Entries)
	in.Race.Entries = slices.Clone(in.Race.Entries)
	for i, e := range in.Entries {
		switch e.Number {
		case a:
			in.Entries[i].Number = b
		case b:
			in.Entries[i].Number = a
		}
	}
	for i, e := range in.Race.Entries {
		switch e.Number {
		case a:
			in.Race.Entries[i].Number = b
		case b:
			in.Race.Entries[i].Number = a
		}
	}
	return in
}

func TestGateR2StudyCoefficientBoundaries(t *testing.T) {
	g3 := mustGateR2Candidate(t, "G3")
	g4 := mustGateR2Candidate(t, "G4")
	closeTo := func(got, want float64) bool { return math.Abs(got-want) < 1e-12 }
	cost := func(candidate gateR2Candidate, b, style int) float64 {
		return candidate.additionalCost(LaneModel{}, LaneHorse{Number: b},
			LaneHorse{EngineHorseState: EngineHorseState{Style: style}})
	}
	for n := 4; n <= 8; n++ {
		for style, k := range [4]float64{1.5, 1, 0, 0} {
			c := [4]float64{1.5, 1, .5, .25}[style]
			sum := 0.0
			for b := 1; b <= n; b++ {
				score, spent := g3.score(b, n, style), cost(g3, b, style)
				sum += score
				outer := (float64(b) - 1) / 7
				if !closeTo(score, k*(float64(n-1)/7-2*outer)) ||
					!closeTo(spent, c*outer) || spent < 0 || spent > c ||
					!closeTo(score, -g3.score(n+1-b, n, style)) {
					t.Fatalf("n=%d b=%d style=%d: score %.9f cost %.9f", n, b, style, score, spent)
				}
				wantExtra := 0.0
				if style == 2 && 2*b > n+1 {
					wantExtra = .25 * (2*outer - float64(n-1)/7)
				}
				if !closeTo(g4.score(b, n, style)-score, wantExtra) || cost(g4, b, style) != spent {
					t.Fatalf("G4 affected wrong component: n=%d b=%d style=%d", n, b, style)
				}
			}
			if !closeTo(sum, 0) || cost(g3, 1, style) != 0 ||
				!closeTo(cost(g3, n, style), c*float64(n-1)/7) {
				t.Fatalf("incorrect centering/outer maximum: n=%d style=%d", n, style)
			}
		}
	}
	for i, scale := range []float64{.5, 1.5} {
		name := []string{"G3x0.5", "G3x1.5"}[i]
		for style := range 4 {
			next := mustGateR2Candidate(t, name)
			if !closeTo(next.score(8, 8, style), scale*g3.score(8, 8, style)) ||
				!closeTo(next.stamina[style], scale*g3.stamina[style]) {
				t.Fatalf("incorrect scale %.1f", scale)
			}
		}
	}
}

func TestGateR2StudyUsesActualStyleAfterContesting(t *testing.T) {
	in := gateR2Fixture(t, 8, 0)
	// 素点差14.6では控えないが、外の馬だけが内の馬に3点差を追加されると控える。
	// 制御された試験なので調子・回り・馬場を相殺して境界を作る。
	setup := func() []*engineRunner {
		runners := make([]*engineRunner, len(in.Entries))
		for i, entry := range in.Entries {
			r := makeRunner(in, entry)
			r.primary, r.style = 3, 3
			r.direction, r.wetScore = 0, 0
			if i == 0 || i == 7 {
				r.primary, r.style = 0, 0
				base := 59.6
				if i == 0 {
					base = 74.2
				}
				a := base - 5*engineEarlyStyle - (draw(in.Seed, entry.Horse.ID, 4)*2-1)*engineConfigV2.earlyNoise
				r.a = [5]float64{a, a, a, a, a}
			}
			r.stamina = 100
			runners[i] = r
		}
		return runners
	}
	base, variant := setup(), setup()
	var old, next EngineResult
	g := mustGateR2Candidate(t, "G3")
	earlyPhase(in, &old, base)
	earlyPhaseWithGateScore(in, &next, variant, g.score)
	if base[7].style != 0 || variant[7].style != 1 ||
		!slices.Equal(next.Events, []EngineEvent{{Phase: "early", Type: "drop", HorseID: variant[7].entry.Horse.ID}}) {
		t.Fatalf("gate term was not applied before drop: old=%+v next=%+v", old.Events, next.Events)
	}
	wantScore := 59.6 - 5*engineEarlyStyle + g.score(8, 8, 1)
	wantStamina := 96.0 // 補助消費は共通レーン配置後に別入口で適用。
	if math.Abs(variant[7].evaluation-wantScore) > 1e-12 || variant[7].stamina != wantStamina {
		t.Fatalf("moved horse received incorrect correction: score %.9f, stamina %.9f", variant[7].evaluation, variant[7].stamina)
	}
}

func gateR2UnchangedRandomEvents(out EngineResult) []EngineEvent {
	var events []EngineEvent
	for _, event := range out.Events {
		if event.Phase == "start" || event.Phase == "early" && event.Type != "drop" {
			events = append(events, event)
		}
	}
	return events
}

func TestGateR2StudyRunRaceIsolation(t *testing.T) {
	for n := 4; n <= 8; n++ {
		for style := range 4 {
			t.Run(fmt.Sprintf("%d/%d", n, style), func(t *testing.T) {
				t.Parallel()
				in := gateR2Fixture(t, n, style)
				for seed := int64(0); seed < 16; seed++ {
					in.Seed = seed
					old, err := RunRace(in)
					if err != nil {
						t.Fatal(err)
					}
					swapped := gateR2Exchange(in, 1, n)
					same, err := RunRace(swapped)
					if err != nil {
						t.Fatal(err)
					}
					for i := range same.Finish {
						same.Finish[i].Number = old.Finish[i].Number
					}
					if !reflect.DeepEqual(old, same) {
						t.Fatal("unmodified engine depends on gate number")
					}
					for _, candidate := range gateR2Candidates() {
						want, err := runGateR2Race(in, candidate)
						if err != nil {
							t.Fatal(err)
						}
						other, err := runGateR2Race(swapped, candidate)
						if err != nil {
							t.Fatal(err)
						}
						for _, result := range []EngineResult{want.Result, other.Result} {
							if !reflect.DeepEqual(result.Phases[0], old.Phases[0]) ||
								!slices.Equal(gateR2UnchangedRandomEvents(result), gateR2UnchangedRandomEvents(old)) {
								t.Fatal("start/independent early draws changed")
							}
							early := result.Phases[1].Horses
							for _, a := range early {
								for _, b := range early {
									if a.Style < b.Style && a.Position <= b.Position ||
										a.Style == b.Style && a.HorseID != b.HorseID && a.Position == b.Position {
										t.Fatal("packs overlap or share rank")
									}
								}
							}
						}
						reordered := in
						reordered.Entries, reordered.Race.Entries = slices.Clone(in.Entries), slices.Clone(in.Race.Entries)
						slices.Reverse(reordered.Entries)
						slices.Reverse(reordered.Race.Entries)
						got, err := runGateR2Race(reordered, candidate)
						if err != nil || !reflect.DeepEqual(got, want) {
							t.Fatalf("%s replay or entry order changed result: %v", candidate.name, err)
						}
					}
				}
			})
		}
	}
	in := engineFixture(t)
	if _, err := runGateR2Race(in, mustGateR2Candidate(t, "G3")); err == nil {
		t.Fatal("trial gate applies to config 1")
	}
	in.ConfigVersion = "G3"
	if _, err := RunRace(in); err == nil || SupportsEngineConfig("G3") {
		t.Fatal("trial gate leaked into frozen version dispatch")
	}
}

func TestGateR2StudyCostModesUseResolvedEarlyField(t *testing.T) {
	scoring := mustGateR2Candidate(t, "G1")
	byNumber := mustGateR2Candidate(t, "G3")
	byLane := mustGateR2Candidate(t, "L3")
	distinct := 0
	for n := 4; n <= 8; n++ {
		for style := range 4 {
			in := gateR2Fixture(t, n, style)
			for seed := int64(0); seed < 12; seed++ {
				in.Seed = seed
				control, err := runGateR2Race(in, scoring)
				if err != nil {
					t.Fatal(err)
				}
				for _, candidate := range []gateR2Candidate{byNumber, byLane} {
					got, err := runGateR2Race(in, candidate)
					if err != nil {
						t.Fatal(err)
					}
					m := control.Fields[0].model
					for i, prior := range control.Fields[1].Horses() {
						a, now := control.Fields[0].horses[i], got.Fields[1].horses[i]
						if prior.Lane != now.Lane || prior.Preferred != now.Preferred ||
							prior.Forced != now.Forced || prior.Position != now.Position || prior.Style != now.Style {
							t.Fatal("extra cost changed assigned lane or early position/style")
						}
						c := [4]float64{1.5, 1, .5, .25}[prior.Style]
						gate := c * float64(a.Number-1) / 7
						target := 1 + (a.Number-1)*min(4, n)/n
						lane := c * float64(max(now.Lane-1, absLane(now.Lane-target))) / 7
						extra := gate
						if candidate.costMode == gateR2LaneCost {
							extra = lane
							if math.Abs(gate-lane) > 1e-12 {
								distinct++
							}
						}
						if math.Abs(candidate.additionalCost(m, a, now)-extra) > 1e-12 ||
							math.Abs(now.Stamina-max(0, prior.Stamina-extra)) > 1e-12 {
							t.Fatalf("%s duplicated or misapplied the early cost: before=%f after=%f want extra=%f", candidate.name, prior.Stamina, now.Stamina, extra)
						}
					}
					if err := verifyGateR2Lanes(got); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
	}
	if distinct == 0 {
		t.Fatal("test failed to distinguish gate and geometry costs")
	}
}

func TestGateR2StudyR1BridgeAndStoredVersions(t *testing.T) {
	r1 := mustGateR2Candidate(t, "R1")
	for _, v := range []string{EngineConfigVersion, EngineConfigVersion2} {
		in := gateR2Fixture(t, 8, 0)
		in.ConfigVersion = v
		official, err := RunRaceWithLanes(in, LaneR1())
		if err != nil {
			t.Fatal(err)
		}
		got, err := runGateR2Race(in, r1)
		if err != nil || !reflect.DeepEqual(got, official) {
			t.Fatalf("R1 bridge not the same as #159 entry point: %v", err)
		}
	}
	for _, name := range []string{"G0", "R1", "R2", "G3", "L3"} {
		if SupportsEngineConfig(name) {
			t.Fatalf("%s accepted as a stored engine configuration", name)
		}
	}
}

func TestGateR2StudyExtraCostKeepsZeroStamina(t *testing.T) {
	in := gateR2Fixture(t, 8, 0)
	model, err := NewLaneModel(in, LaneR1())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"G3", "L3"} {
		var out EngineResult
		var runners []*engineRunner
		for _, e := range in.Entries {
			r := makeRunner(in, e)
			r.stamina = 1
			runners = append(runners, r)
		}
		startPhase(in, &out, runners)
		start, err := model.Advance(LaneField{}, out.Phases[0], out.Events)
		if err != nil {
			t.Fatal(err)
		}
		early, err := gateR2EarlyStage(in, &out, runners, model, start, mustGateR2Candidate(t, name))
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range early.Horses() {
			if h.Stamina != 0 || h.Lane == 0 {
				t.Fatalf("%s did not preserve the clamped post-spend field", name)
			}
		}
	}
}
