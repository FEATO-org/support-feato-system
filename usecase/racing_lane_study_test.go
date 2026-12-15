package usecase

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

func TestLaneStudyGate(t *testing.T) {
	ctx := t.Context()
	stop := errors.New("one race")
	err := WalkR00(ctx, 25001, 1, nil, func(week, slot int, in racing.EngineInput) error {
		if week != 0 || slot != 0 || in.RaceID != "2027-01-04/01" {
			t.Fatal("wrong synthetic start")
		}
		control, err := newLaneControl(in)
		if err != nil {
			t.Fatal(err)
		}
		out, err := racing.RunRaceWithLanes(in, racing.LaneR1())
		if err != nil {
			t.Fatal(err)
		}
		checked, err := control.verify(in, out.Result)
		if err != nil || checked != len(control.legacy.Entries)+len(control.certified.Standard.Prices) {
			t.Fatal("not all selections verified")
		}
		// 意図的に差を作り、入力・結果・価格・実精算の各検査が空振りしないことを確認。
		mutated := in
		mutated.Seed++
		if _, err := control.verify(mutated, out.Result); err == nil {
			t.Fatal("missed frozen input difference")
		}
		altered := out.Result
		altered.Pace = "other"
		if _, err := control.verify(in, altered); err == nil {
			t.Fatal("missed result difference")
		}
		calibration := control
		calibration.prices = nil
		if _, err := calibration.verify(in, out.Result); err == nil {
			t.Fatal("missed price difference")
		}
		control.finish[0], control.finish[1] = control.finish[1], control.finish[0]
		if _, err := control.verify(in, out.Result); err == nil || !strings.Contains(err.Error(), "settlement") {
			t.Fatal("missed payout difference")
		}
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
}

func TestLaneSensitivityIsolation(t *testing.T) {
	base := reflect.ValueOf(racing.LaneR1())
	for name, c := range LaneCandidates() {
		other := reflect.ValueOf(c)
		diff := 0
		for i := range base.NumField() {
			if base.Field(i).Interface() != other.Field(i).Interface() {
				diff++
			}
		}
		if c.Version != racing.LaneVersionR1 || name == "base" && diff != 0 || name != "base" && diff != 1 {
			t.Fatalf("not a single-factor comparison: %s", name)
		}
	}
}

// 1週分の同じ入力を巡回。番組・価格生成や集計は測定外。
func BenchmarkLaneReplay(b *testing.B) {
	var races []racing.EngineInput
	err := WalkR00(b.Context(), 25001, 1, nil, func(_, _ int, in racing.EngineInput) error {
		races = append(races, in)
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
	b.Run("R0", func(b *testing.B) {
		b.ReportAllocs()
		for i := range b.N {
			if _, err := racing.RunRace(races[i%len(races)]); err != nil {
				b.Fatal(err)
			}
		}
	})
	for name, c := range LaneCandidates() {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for i := range b.N {
				if _, err := racing.RunRaceWithLanes(races[i%len(races)], c); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
