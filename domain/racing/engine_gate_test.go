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
func TestEngineVersionTwoFrozenResult(t *testing.T) {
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

type gateCandidate struct {
	name string
	gate *earlyGateConfig
}

// 正式版の番号ではない。起動設定・保存データ・通常 CLI から選べない比較ラベル。
func gateCandidates() []gateCandidate {
	k := [4]float64{1.5, 1, 0, 0}
	c := [4]float64{1.5, 1, .5, .25}
	scaled := func(scale float64) *earlyGateConfig {
		out := &earlyGateConfig{position: k, stamina: c}
		for i := range k {
			out.position[i] *= scale
			out.stamina[i] *= scale
		}
		return out
	}
	return []gateCandidate{
		{"G0", nil},
		{"G1", &earlyGateConfig{position: k}},
		{"G2", &earlyGateConfig{stamina: c}},
		{"G3x0.5", scaled(.5)},
		{"G3", scaled(1)},
		{"G3x1.5", scaled(1.5)},
		{"G4", &earlyGateConfig{position: k, stamina: c, midfieldOuter: .25}},
	}
}

func gateFixture(t *testing.T, n, style int) EngineInput {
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

func gateExchange(in EngineInput, a, b int) EngineInput {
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

func TestGateStudyCoefficientBoundaries(t *testing.T) {
	g3 := gateCandidates()[4].gate
	g4 := gateCandidates()[6].gate
	closeTo := func(got, want float64) bool { return math.Abs(got-want) < 1e-12 }
	for n := 4; n <= 8; n++ {
		for style, k := range [4]float64{1.5, 1, 0, 0} {
			c := [4]float64{1.5, 1, .5, .25}[style]
			sum := 0.0
			for b := 1; b <= n; b++ {
				score, cost := g3.score(b, n, style), g3.cost(b, style)
				sum += score
				outer := (float64(b) - 1) / 7
				if !closeTo(score, k*(float64(n-1)/7-2*outer)) ||
					!closeTo(cost, c*outer) || cost < 0 || cost > c ||
					!closeTo(score, -g3.score(n+1-b, n, style)) {
					t.Fatalf("n=%d b=%d style=%d: score %.9f cost %.9f", n, b, style, score, cost)
				}
				wantExtra := 0.0
				if style == 2 && 2*b > n+1 {
					wantExtra = .25 * (2*outer - float64(n-1)/7)
				}
				if !closeTo(g4.score(b, n, style)-score, wantExtra) || g4.cost(b, style) != cost {
					t.Fatalf("G4 affected wrong component: n=%d b=%d style=%d", n, b, style)
				}
			}
			if !closeTo(sum, 0) || g3.cost(1, style) != 0 ||
				!closeTo(g3.cost(n, style), c*float64(n-1)/7) {
				t.Fatalf("incorrect centering/outer maximum: n=%d style=%d", n, style)
			}
		}
	}
	for i, scale := range []float64{.5, 1.5} {
		index := []int{3, 5}[i]
		for style := range 4 {
			next := gateCandidates()[index].gate
			if !closeTo(next.score(8, 8, style), scale*g3.score(8, 8, style)) ||
				!closeTo(next.cost(8, style), scale*g3.cost(8, style)) {
				t.Fatalf("incorrect scale %.1f", scale)
			}
		}
	}
}

func TestGateStudyUsesActualStyleAfterContesting(t *testing.T) {
	in := gateFixture(t, 8, 0)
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
	g := gateCandidates()[4].gate
	earlyPhase(in, &old, base, nil)
	earlyPhase(in, &next, variant, g)
	if base[7].style != 0 || variant[7].style != 1 ||
		!slices.Equal(next.Events, []EngineEvent{{Phase: "early", Type: "drop", HorseID: variant[7].entry.Horse.ID}}) {
		t.Fatalf("gate term was not applied before drop: old=%+v next=%+v", old.Events, next.Events)
	}
	wantScore := 59.6 - 5*engineEarlyStyle + g.score(8, 8, 1)
	wantStamina := 100 - (4 + g.cost(8, 1))
	if math.Abs(variant[7].evaluation-wantScore) > 1e-12 || variant[7].stamina != wantStamina {
		t.Fatalf("moved horse received incorrect correction: score %.9f, stamina %.9f", variant[7].evaluation, variant[7].stamina)
	}
}

func gateUnchangedRandomEvents(out EngineResult) []EngineEvent {
	var events []EngineEvent
	for _, event := range out.Events {
		if event.Phase == "start" || event.Phase == "early" && event.Type != "drop" {
			events = append(events, event)
		}
	}
	return events
}

func TestGateStudyRunRaceIsolation(t *testing.T) {
	for n := 4; n <= 8; n++ {
		for style := range 4 {
			t.Run(fmt.Sprintf("%d/%d", n, style), func(t *testing.T) {
				t.Parallel()
				in := gateFixture(t, n, style)
				for seed := int64(0); seed < 16; seed++ {
					in.Seed = seed
					old, err := RunRace(in)
					if err != nil {
						t.Fatal(err)
					}
					swapped := gateExchange(in, 1, n)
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
					for _, candidate := range gateCandidates() {
						want, err := runRace(in, candidate.gate)
						if err != nil {
							t.Fatal(err)
						}
						other, err := runRace(swapped, candidate.gate)
						if err != nil {
							t.Fatal(err)
						}
						for _, result := range []EngineResult{want, other} {
							if !reflect.DeepEqual(result.Phases[0], old.Phases[0]) ||
								!slices.Equal(gateUnchangedRandomEvents(result), gateUnchangedRandomEvents(old)) {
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
						got, err := runRace(reordered, candidate.gate)
						if err != nil || !reflect.DeepEqual(got, want) {
							t.Fatalf("%s replay or entry order changed result: %v", candidate.name, err)
						}
					}
				}
			})
		}
	}
	in := engineFixture(t)
	if _, err := runRace(in, gateCandidates()[4].gate); err == nil {
		t.Fatal("trial gate applies to config 1")
	}
	in.ConfigVersion = "G3"
	if _, err := RunRace(in); err == nil || SupportsEngineConfig("G3") {
		t.Fatal("trial gate leaked into frozen version dispatch")
	}
}
