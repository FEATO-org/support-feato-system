package usecase

import (
	"bytes"
	"reflect"
	"testing"
)

func TestTrifectaStudy(t *testing.T) {
	var data bytes.Buffer
	summary, err := GenerateSlotStandardDataset(t.Context(), &data, 25001, 1, "test")
	if err != nil || summary.Races != 14 {
		t.Fatalf("生成: %+v %v", summary, err)
	}
	a, err := AnalyzeTrifecta(bytes.NewReader(data.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	b, err := AnalyzeTrifecta(bytes.NewReader(data.Bytes()))
	if err != nil || !reflect.DeepEqual(a, b) {
		t.Fatal("非決定的な検証")
	}
	if a.Races != 14 || a.ChangedWin != 0 || len(a.Cutoffs[1]) != 3 {
		t.Fatal("競走数または旧版単勝の変更")
	}
	for cap, s := range a.Cutoffs[1] {
		if s.Bins["all"].Hits != 14 || len(s.Strategies) != 8 {
			t.Fatalf("%d倍の集計漏れ", cap)
		}
		for name, row := range s.Strategies {
			if row.Weeks != 20 || row.Available-row.Debt != 20000+row.Payout-row.Stake || row.Debt != row.Loan-row.Repaid {
				t.Fatalf("口座不整合 %s: %+v", name, row)
			}
			if (name == "winPlace" || name == "four") && !reflect.DeepEqual(row, a.Cutoffs[1][100].Strategies[name]) {
				t.Fatal("三連単を買わない対照条件の不一致")
			}
		}
	}
	if _, err := AnalyzeTrifecta(bytes.NewReader(data.Bytes()[:data.Len()-15])); err == nil {
		t.Fatal("不完全な試行を集計")
	}
}
