package usecase

import (
	"bytes"
	"math"
	"reflect"
	"testing"
)

func TestTrioStudyPairedControls(t *testing.T) {
	for _, stress := range []bool{false, true} {
		generate := GenerateSlotStandardDataset
		if stress {
			generate = GenerateWideFourDataset
		}
		var data bytes.Buffer
		sample, err := generate(t.Context(), &data, 25001, 1, "test")
		if err != nil || sample.Races != 14 {
			t.Fatal("競走系列", sample, err)
		}
		trio, err := AnalyzeTrio(bytes.NewReader(data.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		replay, err := AnalyzeTrio(bytes.NewReader(data.Bytes()))
		if err != nil || !reflect.DeepEqual(trio, replay) || trio.Races != 14 || trio.ChangedWin != 0 || len(trio.Cutoffs[1]) != 4 || len(trio.Digests) != 4 {
			t.Fatal("再現性", err)
		}
		wide, err := AnalyzeWide(bytes.NewReader(data.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		for _, cap := range []int{100, 250, 500, 1000} {
			s := trio.Cutoffs[1][cap]
			all := s.Bins["all"]
			if len(s.Strategies) != 12 || all.Hits != 14 || math.Abs(all.Probability-14) > 1e-10 || all.OrderedComparisons != 6*all.Events || all.ReturnedTenths != all.Base90Tenths ||
				all.ReturnedTenths < all.NoPlusOneTenths || all.ReturnedTenths > all.ForcedPlusOneTenths ||
				(cap <= 100 && all.AboveTrifecta100 != 0) || (cap <= 500 && all.AboveTrifecta500 != 0) || all.AboveTrifecta100 < all.AboveTrifecta500 {
				t.Fatalf("配当比較 %d: %+v", cap, all)
			}
			if stress && (s.Bins["field/4"].Events != 56 || all.Events != 56) {
				t.Fatal("4頭時の組数")
			}
			for name, row := range s.Strategies {
				if row.Weeks != 20 || row.Available-row.Debt != 20000+row.Payout-row.Stake || row.Debt != row.Loan-row.Repaid {
					t.Fatal("金融恒等式", name)
				}
				if name == "winPlace" || name == "four" || name == "four300" {
					if !reflect.DeepEqual(row, wide.Cutoffs[1][250].Strategies[name]) {
						t.Fatal("対照のずれ", name)
					}
				}
				if name == "joint" && (row.JointRaces == 0 || row.JointFourWins*4+row.JointFiveWins*5 > row.Hits || row.JointFourWins+row.JointFiveWins > row.JointRaces || row.JointMax > int64(cap+3*250+1000)*200) {
					t.Fatal("重複事象の集計")
				}
			}
		}
		if _, err := AnalyzeTrio(bytes.NewReader(data.Bytes()[:data.Len()-15])); err == nil {
			t.Fatal("不完全な試行")
		}
	}
}
