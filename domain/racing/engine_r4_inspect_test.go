//go:build racing_r4

package racing

import (
	"flag"
	"testing"
)

var r4Race = flag.Int("r4-race", 0, "生成開始からの競走通番（1〜7280）")

// 事後の原因確認用。個別の着順や損失を正解として固定せず、前の週から番組を
// 生成し直して同一競走の全馬を比較する。集計・候補の選択には使用しない。
func TestR4Inspect(t *testing.T) {
	if *r4Race == 0 {
		t.Skip("個別の再生は -r4-seed と -r4-race を指定")
	}
	count := 0
	err := visitR3R00Inputs(t.Context(), nil, *r4Seed, *r4Race, func(in EngineInput, week int) error {
		count++
		if count != *r4Race {
			return nil
		}
		runs := compareR4(t, in)
		t.Logf("seed=%d week=%d race=%s straight=%dm (R0とR1の着順は一致)", *r4Seed, week+1, in.RaceID, in.Course.Straight)
		for _, label := range []string{"R1", "G3", "L3", "H", "R4", "R4-L3"} {
			x := runs[label]
			stats := r3Observations(in, x.out)
			for i, h := range x.fields[2].Horses() {
				a := x.decisions[i]
				t.Logf("%s #%d ID=%d 中盤位置=%.4f レーン=%d 体力=%.3f H対象の前方ID=%d 経路=%q 直接=%.4f 制約=%.4f 着順=%d",
					label, h.Number, h.HorseID, h.Position, h.Lane, h.Stamina, a.frontID, a.outcome,
					a.loss-a.brake-a.wait, a.brake+a.wait, stats[i].rank)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
