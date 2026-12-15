package usecase

import (
	"bytes"
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

func TestCertifiedPlacePriceBands(t *testing.T) {
	var data bytes.Buffer
	enc := json.NewEncoder(&data)
	encode := func(line standardDatasetLine) {
		t.Helper()
		if err := enc.Encode(line); err != nil {
			t.Fatal(err)
		}
	}
	encode(standardDatasetLine{Header: &StandardDatasetHeader{Version: "1", SourceSHA: "fixture", Weeks: 1}})
	for n := 4; n <= 8; n++ {
		r := StandardDatasetRace{Division: 1}
		for i := range n {
			// 同能力の5〜7頭は切捨てを確認。8頭では上限と元返しを含める。
			rating := 0.0
			if n == 8 {
				rating = []float64{500, 16, 7, 6, 5, 2, 0, -200}[i]
			}
			r.Entries = append(r.Entries, racing.OddsEntry{HorseID: i + 1, Rating: rating, Tenths: 11, Probability: 1 / float64(n)})
			r.Finish = append(r.Finish, i+1)
		}
		encode(standardDatasetLine{Race: &r})
	}
	encode(standardDatasetLine{End: &standardDatasetEnd{Races: 5}})
	original, err := AnalyzeCertifiedCandidates(bytes.NewReader(data.Bytes()), "R4X1", "B")
	if err != nil {
		t.Fatal(err)
	}
	detail, err := AnalyzeCertifiedPlace(&data, "R4X1", "B")
	if err != nil {
		t.Fatal(err)
	}
	if detail.UnavailableReasons["place/field-size"] != 1 || detail.Bins["place/field/4"] != nil {
		t.Fatal("4頭を複勝の分母に含めた")
	}
	for n, tenths := range map[string]int64{"5": 23, "6": 27, "7": 32} {
		b := detail.Bins["place/field/"+n]
		if b == nil || b.Hits != 2 || b.Payout != 2*tenths || math.Abs(b.Probability-2) > 1e-12 {
			t.Fatalf("%s頭の複勝: %+v", n, b)
		}
	}
	even, plus, ceiling := detail.Bins["place/price/even"], detail.Bins["place/price/plus-one"], detail.Bins["place/price/cap"]
	if even == nil || even.Hits != 1 || even.Payout != 10 || plus == nil || plus.Hits != 1 || plus.Payout != 11 ||
		ceiling == nil || ceiling.Cap != 1 || ceiling.Hits != 0 {
		t.Fatalf("元返し・プラス1・上限: %+v %+v %+v", even, plus, ceiling)
	}
	var events, hits, payout int64
	for k, bin := range detail.Bins {
		if strings.HasPrefix(k, "place/price/") {
			events += bin.Events
			hits += bin.Hits
			payout += bin.Payout
			delete(detail.Bins, k)
		}
	}
	if events != 26 || hits != 9 || payout != detail.Bins["place/all"].Payout || !reflect.DeepEqual(detail, original) {
		t.Fatalf("価格帯と従来の全買い目集計が不一致: 件数 %d 的中 %d 払戻 %d", events, hits, payout)
	}
}
