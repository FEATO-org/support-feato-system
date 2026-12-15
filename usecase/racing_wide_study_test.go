package usecase

import (
	"bytes"
	"math"
	"reflect"
	"testing"
)

func TestWideStudyPairedControls(t *testing.T) {
	for _, stress := range []bool{false, true} {
		generate := GenerateSlotStandardDataset
		comparison := "five"
		if stress {
			generate, comparison = GenerateWideFourDataset, "four"
		}
		var data bytes.Buffer
		sample, err := generate(t.Context(), &data, 25001, 1, "test")
		if err != nil || sample.Races != 14 {
			t.Fatalf("競走系列: %+v %v", sample, err)
		}
		a, err := AnalyzeWide(bytes.NewReader(data.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		b, err := AnalyzeWide(bytes.NewReader(data.Bytes()))
		if err != nil || !reflect.DeepEqual(a, b) || a.Races != 14 || a.ChangedWin != 0 || len(a.Cutoffs[1]) != 2 || len(a.Digests) != 4 {
			t.Fatal("比較条件・再現性", err)
		}
		for _, cap := range []int{100, 250} {
			s := a.Cutoffs[1][cap]
			all := s.Bins["all"]
			if len(s.Strategies) != 14 || all.Hits != 42 || math.Abs(all.Probability-42) > 1e-10 || all.ReturnedTenths < all.NoPlusOneTenths || all.ReturnedTenths > all.ForcedPlusOneTenths {
				t.Fatalf("%d倍の価格・3組集計: %+v", cap, all)
			}
			if stress && (s.Bins["field/4"].Events != 84 || all.Events != 84) {
				t.Fatal("4頭立てが6点でない")
			}
			if !reflect.DeepEqual(s.Strategies[comparison], s.Strategies["skipFour"]) {
				t.Fatal("4頭除外時に他券種の抽選・残高が変化")
			}
			for name, r := range s.Strategies {
				if r.Weeks != 20 || r.Available-r.Debt != 20000+r.Payout-r.Stake || r.Debt != r.Loan-r.Repaid {
					t.Fatalf("口座不整合: %s", name)
				}
				if (name == "winPlace" || name == "four" || name == "four300") && !reflect.DeepEqual(r, a.Cutoffs[1][100].Strategies[name]) {
					t.Fatal("ワイドなし対照の変化")
				}
				if name == "threePairs" || name == "threePairs300" {
					if r.ThreePairRaces == 0 || r.ThreePairWins > r.ThreePairRaces || r.ThreePairWins*3 > r.Hits || r.ThreePairMax > int64(cap)*1000 {
						t.Fatalf("3組購入の集計不一致: %s", name)
					}
				}
			}
		}
		if _, err := AnalyzeWide(bytes.NewReader(data.Bytes()[:data.Len()-15])); err == nil {
			t.Fatal("不完全な試行を集計")
		}
	}
}
