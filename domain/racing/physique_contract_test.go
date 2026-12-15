package racing

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"maps"
	"math"
	"math/rand"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"
)

func physiqueFixture(t *testing.T) (EngineInput, bodyBook) {
	t.Helper()
	in := engineFixture(t)
	in.Race.Start = time.Date(2027, 1, 4, 12, 30, 0, 0, time.UTC)
	m, err := GenerateMaster(77)
	if err != nil {
		t.Fatal(err)
	}
	b, err := prepareBodies(m, 1, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return in, b
}

func TestPhysiqueMasterRevision(t *testing.T) {
	var draws [11]int
	for i := range 100 {
		draws[bodyGait(i)+5]++
	}
	if draws != [11]int{3, 5, 8, 12, 14, 16, 14, 12, 8, 5, 3} {
		t.Fatal("gait mass")
	}
	h := Horse{Sex: "female", Distance: [4]int{3, 3, 0, -1}}
	if bodyMean(h, false) != 458.5 || bodyMean(h, true) != 455 {
		t.Fatal("primary distance tie")
	}
	for _, version := range []string{LegacyMasterVersion, V9MasterVersion} {
		m, err := GenerateMasterVersion(77, version)
		if err != nil {
			t.Fatal(err)
		}
		initial, _ := json.Marshal(m)
		b, err := prepareBodies(m, 1, false, nil, nil)
		if err != nil || b.MasterSHA != sha256.Sum256(initial) || len(b.Horses) != 40 {
			t.Fatal("bad master digest or counts", err)
		}
		no, err := prepareBodies(m, 1, true, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		zero, kg := 0, 454
		changed, err := prepareBodies(m, 1, false, map[int]bodyOverride{1: {Gait: &zero}, 2: {Base: &kg}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if p := changed.Horses[1]; !p.CustomGait || p.Gait != 0 || p.Base != b.Horses[1].Base ||
			!changed.Horses[2].CustomBase || changed.Horses[2].Base != kg || changed.Horses[2].Gait != b.Horses[2].Gait {
			t.Fatal("zero/omission or partial change")
		}
		for id, p := range b.Horses {
			if !p.valid() || p.Gait != no.Horses[id].Gait || id > 2 && changed.Horses[id] != p {
				t.Fatal("unrelated draw changed")
			}
		}
		loaded, err := prepareBodies(m, 1, false, nil, &changed)
		if err != nil || !maps.Equal(loaded.Horses, changed.Horses) {
			t.Fatal("re-generated saved horse", err)
		}
		delete(loaded.Horses, 1)
		if _, err := prepareBodies(m, 1, false, nil, &loaded); err == nil {
			t.Fatal("silently regenerated missing horse")
		}
		if _, err := prepareBodies(m, 2, false, nil, &changed); err == nil {
			t.Fatal("wrong master revision")
		}
		if _, err := prepareBodies(m, 1, false, map[int]bodyOverride{2: {Base: &zero}}, nil); err == nil {
			t.Fatal("invalid custom kg")
		}
		again, _ := json.Marshal(m)
		if !bytes.Equal(initial, again) {
			t.Fatal("mutated original master")
		}
		slices.Reverse(m.Horses)
		reordered, err := prepareBodies(m, 1, false, nil, nil)
		if err != nil || !maps.Equal(reordered.Horses, b.Horses) {
			t.Fatal("horse order changed draws", err)
		}
		if _, err := prepareBodies(m, 1, false, nil, &changed); err == nil {
			t.Fatal("wrong master SHA")
		}
	}
}

func TestPhysiqueWeightBoundsAndIntervals(t *testing.T) {
	at := time.Date(2027, 1, 4, 12, 30, 0, 0, time.UTC)
	model := bodyModels["B"]
	for base := 380; base <= 580; base += 2 {
		for _, sign := range []int{-1, 1} {
			v, err := model.weigh(bodyProfile{Base: base}, actualWeight{}, at, float64(100*sign))
			if err != nil || !validKG(base, v.KG) || validKG(base, v.KG+2*sign) || math.Abs(v.deviation()) > 8 {
				t.Fatalf("bad boundary %d: %v / %v", base, v, err)
			}
		}
	}
	p := bodyProfile{Base: 500}
	previous := actualWeight{at, 540, 500}
	for _, hours := range []float64{23, 23.5, 24, 48, 72, 120, 168, 672} {
		v, err := model.weigh(p, previous, at.Add(time.Duration(hours*60)*time.Minute), 0)
		expected := 8*math.Exp(-hours/48) - .25*math.Exp(-max(0, hours-24)/48)
		if err != nil || v.KG != 2*int(math.Round(250+2.5*expected)) || v.PreviousKG != 540 {
			t.Fatalf("%.1fh: %v %v", hours, v, err)
		}
	}
	for _, z := range []float64{math.NaN(), math.Inf(+1), math.Inf(-1)} {
		if _, err := model.weigh(p, actualWeight{}, at, z); err == nil {
			t.Fatal("invalid error draw accepted")
		}
	}
	if _, err := model.weigh(p, previous, at.Add(22*time.Hour), 0); err == nil {
		t.Fatal("short interval")
	}
	old, err := model.weigh(p, actualWeight{Start: at.Add(-24 * time.Hour)}, at, 0)
	if err != nil || old.KG != 500 || old.public().Change != nil {
		t.Fatal("imputed legacy weight")
	}
}

func TestPhysiqueEffects(t *testing.T) {
	w := bodyRule{"W02", false, 1}
	for _, v := range [][3]float64{{-8, .2, -12}, {-6, .2, -10.4}, {-4, 1.2, -3.2}, {-2, 1.8, 0}, {0, 0, 0}, {2, 0, 1.2}, {4, -3.8, .6}, {6, -11.6, .2}, {8, -15, .2}} {
		h, s, err := w.effects(v[0])
		if err != nil || math.Abs(h-v[1]) > 1e-12 || math.Abs(s-v[2]) > 1e-12 {
			t.Fatalf("%v: %v %v %v", v, h, s, err)
		}
	}
	for _, scale := range []float64{.5, 1, 1.5} {
		for i := -800; i <= 800; i++ {
			x := float64(i) / 100
			h, s, err := (bodyRule{"W02", false, scale}).effects(x)
			h1, s1, e1 := (bodyRule{"W01", false, scale}).effects(-x)
			if err != nil || e1 != nil || h != h1 || s != s1 || h < -15 || h > 4 || s < -12 || s > 2 ||
				math.Abs(x) <= 2 && min(h, s) < 0 || math.Abs(x) > 2 && (max(h, s) < .2 || min(h, s) >= 0) {
				t.Fatalf("effect at %g *%g", x, scale)
			}
		}
	}
	for _, x := range []float64{math.Nextafter(2, 3), math.Nextafter(-2, -3)} {
		h, s, err := w.effects(x)
		if err != nil || min(h, s) >= 0 {
			t.Fatal("immediately outside 2%")
		}
	}
	for _, x := range []float64{8.0001, -8.0001, math.NaN(), math.Inf(1)} {
		if _, _, err := w.effects(x); err == nil {
			t.Fatal("invalid deviation accepted")
		}
	}
	for _, bad := range []bodyRule{{"W02", false, math.NaN()}, {"W03", false, 1}, {"W02", false, 0}} {
		if _, _, err := bad.effects(0); err == nil {
			t.Fatal("invalid rule accepted")
		}
	}
}

func TestPhysiqueRealRunner(t *testing.T) {
	in, _ := physiqueFixture(t)
	e := in.Entries[0]
	e.Horse.Abilities[0] = 100
	e.Horse.Turf, e.Horse.Dirt = 5, 0
	e.Condition = ConditionExcellent
	raw := makeRunner(in, e)
	v := bodyMeasure{Profile: bodyProfile{Base: 500}, KG: 520}
	row, err := (bodyRule{"W02", false, 1}).runner(in, e, v)
	if err != nil || math.Abs(row.a[0]-105*1.006) > 1e-12 || math.Abs(row.stamina-raw.stamina*.962) > 1e-12 {
		t.Fatal("speed clamp or stamina order", err)
	}
	row.a[0], row.stamina = raw.a[0], raw.stamina
	if !reflect.DeepEqual(row, raw) {
		t.Fatal("weight changed a different input")
	}
	in.Course.Corner, in.Course.Slope = "sharp", "middle_medium"
	for _, gait := range []int{-5, 0, 5} {
		for length, factor := range map[int]float64{100: -1, 250: -1, 325: -.5, 400: 0, 550: 1, 800: 1} {
			in.Course.Straight = length
			v.Profile.Gait = gait
			got, err := (bodyRule{"W00", true, 1}).runner(in, e, v)
			if err != nil {
				t.Fatal(err)
			}
			q := float64(gait) / 5
			for phase, expected := range []float64{-q, 0, 2 * q * factor, 0} {
				if math.Abs(phaseScore(got, phase)-phaseScore(raw, phase)-expected) > 1e-12 {
					t.Fatal("wrong gait score")
				}
				extra := 0.
				if phase == 1 {
					extra = 3 * clamp(1-(raw.a[4]+raw.wetPower)/200, 0, 1) * .25 * q
				}
				if math.Abs(consumption(got, 27, 1.3, 12, in.Course, phase)-consumption(raw, 27, 1.3, 12, in.Course, phase)-extra) > 1e-12 {
					t.Fatal("changed non-corner consumption")
				}
			}
		}
	}
}

func TestPhysiqueFreezeReplayAndPublicHistory(t *testing.T) {
	in, b := physiqueFixture(t)
	rule := bodyRule{"W02", true, 1}
	j := &bodyJournal{Legacy: map[string]bool{"legacy": true}}
	var wg sync.WaitGroup
	for seed := range 16 {
		wg.Go(func() {
			frozen, err := j.freeze(in, b, int64(seed), rule)
			if err != nil {
				t.Error(err)
				return
			}
			delete(frozen.Rows, 1)
		})
	}
	wg.Wait()
	first := j.Cards[in.RaceID]
	if len(j.Cards) != 1 || len(first.Rows) != 8 {
		t.Fatal("duplicate or mutable freeze")
	}
	data, err := json.Marshal(j)
	if err != nil {
		t.Fatal(err)
	}
	j = &bodyJournal{}
	if err := json.Unmarshal(data, j); err != nil {
		t.Fatal(err)
	}
	after, err := j.freeze(in, b, 100, bodyRule{"W00", false, 1})
	if err != nil || !reflect.DeepEqual(first, after) {
		t.Fatal("re-draw after restart", err)
	}
	result, err := after.run(in)
	if err != nil {
		t.Fatal(err)
	}
	again, err := first.run(in)
	if err != nil || !reflect.DeepEqual(again, result) {
		t.Fatal("unstable replay")
	}
	legacy, err := RunRace(in)
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range legacy.Phases[0].Horses {
		if v.Style != result.Phases[0].Horses[i].Style {
			t.Fatal("changed initial style")
		}
	}
	delays := func(out EngineResult) []EngineEvent {
		var events []EngineEvent
		for _, e := range out.Events {
			if e.Phase == "start" {
				events = append(events, e)
			}
		}
		return events
	}
	if !slices.Equal(delays(legacy), delays(result)) {
		t.Fatal("changed start delay")
	}
	altered := in
	altered.Seed++
	if _, err := after.run(altered); err == nil {
		t.Fatal("accepted changed input")
	}
	if err := j.start(in.RaceID, first.At, []int{1, 1, 2, 3}); err == nil || len(j.Last) > 0 {
		t.Fatal("partial invalid update")
	}
	actual := first.At.Add(time.Minute)
	if err := j.start(in.RaceID, actual, []int{1, 2, 3, 4}); err != nil {
		t.Fatal(err)
	}
	in.RaceID = "legacy"
	if _, err := j.freeze(in, b, 1, rule); err == nil {
		t.Fatal("legacy race updated")
	}
	in.RaceID = "race-2"
	in.Race.Start = actual.Add(23 * time.Hour)
	second, err := j.freeze(in, b, 5, rule)
	if err != nil || second.Rows[1].PreviousKG != first.Rows[1].KG || second.Rows[5].PreviousKG != 0 {
		t.Fatal("withdrawal advanced history", err)
	}
	if err := j.start(in.RaceID, time.Time{}, nil); err != nil {
		t.Fatal(err)
	}
	if len(j.history(1, actual)) != 0 || len(j.history(1, in.Race.Start.Add(time.Hour))) != 1 || j.Last[1].Start != actual {
		t.Fatal("cancellation or cutoff")
	}
	if got := first.Rows[1].public(); got.Change != nil {
		t.Fatal("missing first change")
	}
}

func TestPhysiquePresentationAndPicks(t *testing.T) {
	for i, label := range []string{"ピッチ型", "ピッチ型", "ややピッチ型", "ややピッチ型", "中間型", "中間型", "中間型", "ややストライド型", "ややストライド型", "ストライド型", "ストライド型"} {
		v := bodyMeasure{Profile: bodyProfile{Base: 480, Gait: i - 5}, KG: 484, PreviousKG: 478}
		data, err := json.Marshal(v.public())
		if err != nil || string(data) != "{\"KG\":484,\"Change\":6,\"Gait\":\""+label+"\"}" || v.public().line() != "484kg（+6kg）／"+label {
			t.Fatalf("bad public projection %s", data)
		}
	}
	if (bodyMeasure{}).public().line() != "馬体重 ―／走法 ―" {
		t.Fatal("fabricated history")
	}
	order := []PublicOddsEntry{{HorseID: 1, Tenths: 13}, {HorseID: 2, Tenths: 31}}
	now := map[int]publicBody{1: {KG: 480, Gait: "ピッチ型"}, 2: {KG: 460, Gait: "ストライド型"}}
	prior := map[int][]int{1: {480, 480, 480, 480, 484}, 2: {500, 450, 450, 450, 450, 450}}
	p := bodyPicks(order, now, prior, 550)
	if p["gain"].HorseID != 2 || p["gait"].HorseID != 2 || p["loss"].HorseID != 1 || p["near"].HorseID != 1 {
		t.Fatal("wrong past-only picks")
	}
}

func TestPhysiqueEndToEnd(t *testing.T) {
	const seed = 7302
	m, err := GenerateMasterVersion(seed, V9MasterVersion)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2027, 1, 4, 0, 0, 0, 0, jst)
	s, err := GenerateScheduleVersion(t.Context(), m, at, rand.New(rand.NewSource(seed)).Int63(), nil, SlotScheduleVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(s)
	r, err := replayBodies(bytes.NewReader(raw), seed, 1, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Studies) != 19 || r.Studies["B00"].ChangedWinner != 0 {
		t.Fatal("bad screen")
	}
	for _, v := range r.Studies {
		if v.Races != 14 || v.Bins["all"].Wins != 14 || len(v.Markets) != 4 || len(v.Accounts) != 5 || v.Markets[TicketWin].Hits != 14 {
			t.Fatal("bad totals")
		}
	}
	if _, err := replayBodies(bytes.NewReader(raw), seed, 2, false); err == nil {
		t.Fatal("missing week")
	}
	s.Version = preview6
	other, _ := json.Marshal(s)
	if _, err := replayBodies(bytes.NewReader(other), seed, 1, false); err == nil {
		t.Fatal("17R accepted")
	}
}

// 比較実験用の一時変数で arm64 の従来の融合積和を分割しないこと。
// 実行中のアーキテクチャとコンパイラで、旧版と同じ演算式を対照にする。
func TestPhysiqueLegacySharpCost(t *testing.T) {
	for i := 1; i <= 100; i++ {
		row := &engineRunner{wetPower: 57}
		row.a[4] = float64(i)
		extra := float64(i) / 10
		want := extra + 3*clamp(1-(row.a[4]+row.wetPower)/200, 0, 1)
		if got := consumption(row, 0, 1, extra, Course{Corner: "sharp"}, 1); got != want {
			t.Fatalf("legacy sharp cost: %.17g != %.17g", got, want)
		}
	}
}
