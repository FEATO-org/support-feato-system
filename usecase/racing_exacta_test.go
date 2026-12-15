package usecase

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"reflect"
	"testing"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

func TestExactaHistoryKeepsBothOrders(t *testing.T) {
	for _, legacy := range []bool{true, false} {
		id := FinanceRaceID("2027-01-04", 1)
		race := FinanceRace{ID: id, Input: &racing.EngineInput{RaceID: id}, Odds: &racing.OddsSnapshot{RaceID: id, Version: racing.OddsVersion}}
		for i, horseID := range []int{39, 38, 35, 36} {
			h := racing.Horse{ID: horseID, Name: fmt.Sprintf("発売時%d", i+1)}
			race.Input.Entries = append(race.Input.Entries, racing.EngineEntry{Number: i + 1, Horse: h})
			race.Odds.Entries = append(race.Odds.Entries, racing.OddsEntry{HorseID: horseID, Rating: float64(i * 5), Probability: .25, Tenths: 36})
		}
		sales := racing.StandardSales{Quinella: true, Exacta: true}
		var err error
		if legacy {
			err = racing.FreezeStandardOdds(race.Odds, sales)
		} else {
			err = racing.FreezeCertifiedOdds(race.Odds, sales, "r4x1-b-v1")
		}
		if err != nil {
			t.Fatal(err)
		}
		f := &quinellaHistoryFixture{races: map[string]FinanceRace{id: race}}
		for i, kind := range []racing.StandardKind{racing.TicketExacta, racing.TicketExacta, racing.TicketQuinella} {
			ids := []int{39, 36}
			if i == 1 {
				ids = []int{36, 39}
			}
			selection, key, err := racing.NormalizeStandardSelection(kind, ids)
			if err != nil {
				t.Fatal(err)
			}
			rule, odds, ok := race.Odds.StandardQuote(kind, key)
			if !ok {
				t.Fatal(key)
			}
			f.rows = append(f.rows, FinanceTicket{ID: int64(3 - i), RaceID: id, User: "300", Stake: 10, Kind: kind,
				Selection: selection, SelectionKey: key, OddsTenths: odds, OddsVersion: rule.ModelVersion, RuleVersion: rule.Version, Status: TicketOpen})
		}
		read := NewRacingRead(f)
		page, err := read.Tickets(t.Context(), "300", 0)
		if err != nil || len(page.Rows) != 3 || f.queries != 1 || f.rows[0].SelectionKey == f.rows[1].SelectionKey {
			t.Fatalf("旧版=%t 読取=%d: %v", legacy, f.queries, err)
		}
		for i, want := range []string{"1番 発売時1→4番 発売時4", "4番 発売時4→1番 発売時1", "1番 発売時1－4番 発売時4"} {
			if page.Rows[i].Horse != want || page.Rows[i].OddsTenths != f.rows[i].OddsTenths {
				t.Fatalf("凍結順序・価格: %+v", page.Rows[i])
			}
		}
		// 正しい馬を含んでも逆順のキー・異なるルール版は表示しない。
		f.rows[0].SelectionKey = f.rows[1].SelectionKey
		if _, err := read.Tickets(t.Context(), "300", 0); !errors.Is(err, ErrFinanceInvariant) {
			t.Fatalf("逆順の保存キーを受理: %v", err)
		}
		f.rows[0].SelectionKey, f.rows[0].RuleVersion = "39:36", "unknown"
		if _, err := read.Tickets(t.Context(), "300", 0); !errors.Is(err, ErrFinanceInvariant) {
			t.Fatalf("未知のルール版を受理: %v", err)
		}
	}
}

func TestExactaStudy(t *testing.T) {
	var data bytes.Buffer
	if _, err := GenerateSlotStandardDataset(t.Context(), &data, 25001, 1, "test"); err != nil {
		t.Fatal(err)
	}
	study, err := AnalyzeExacta(bytes.NewReader(data.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	again, err := AnalyzeExacta(bytes.NewReader(data.Bytes()))
	if err != nil || !reflect.DeepEqual(study, again) || len(study.Cutoffs[1]) != 5 || study.ChangedWin != 0 {
		t.Fatalf("再現性または単勝価格: %v", err)
	}
	control, err := AnalyzeQuinella(bytes.NewReader(data.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"winPlace", "four", "four300"} {
		if !reflect.DeepEqual(study.Cutoffs[1][400].Strategies[key], control.Cutoffs[1][200].Strategies[key]) {
			t.Fatalf("試験運用の共通口座が変化: %s", key)
		}
	}
	var previous int64
	for _, cap := range []int{100, 250, 400, 500, 1000} {
		row := study.Cutoffs[1][cap]
		all := row.Bins["all"]
		if all.Events != 2*control.Cutoffs[1][200].Bins["all"].Events || all.Hits != 14 || math.Abs(all.Probability-14) > 1e-10 ||
			row.Bins["order/higher"].Events != row.Bins["order/lower"].Events || all.ReturnedTenths < previous ||
			all.Base90Tenths != all.ReturnedTenths || float64(all.ReturnedTenths) > all.UnroundedTenths+1e-9 {
			t.Fatalf("上限%d倍: %+v", cap, all)
		}
		previous = all.ReturnedTenths
	}
}

func TestExactaMarginalPrices(t *testing.T) {
	spec, err := racing.StandardProfileSpecification("r4x1-b-v1")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{4, 6, 8} {
		for _, spread := range []float64{0, 20} {
			odds := racing.OddsSnapshot{Version: racing.OddsVersion, RaceID: "test"}
			for i := range n {
				odds.Entries = append(odds.Entries, racing.OddsEntry{HorseID: 40 - i, Rating: spread * float64(i), Probability: 1 / float64(n), Tenths: 9 * n})
			}
			sales := racing.StandardSales{Quinella: true, Exacta: true}
			c := odds
			if err := racing.FreezeCertifiedOdds(&odds, sales, spec.ID); err != nil {
				t.Fatal(err)
			}
			if err := racing.FreezeCertifiedOdds(&c, sales, "r4x1-c-v1"); err != nil {
				t.Fatal(err)
			}
			d, err := racing.NewDepthRankDistribution(odds.Entries, spec.Temperatures)
			if err != nil {
				t.Fatal(err)
			}
			caps := []*linkedCap{newLinkedCap(racing.TicketExacta, 4000), newLinkedCap(racing.TicketExacta, 10000)}
			for _, price := range odds.Standard.Prices {
				if price.Kind != racing.TicketExacta {
					continue
				}
				rule, _, ok := odds.StandardQuote(price.Kind, price.Key)
				x, y := price.Selection[0], price.Selection[1]
				if !ok || rule.MaxTenths != 4000 || !rule.Hit(price.Selection, []int{x, y}) || rule.Hit(price.Selection, []int{y, x}) {
					t.Fatalf("逆順または上限: %+v", rule)
				}
				q := linkedQuote{rule: rule, tenths: price.Tenths}
				p, err := observeExacta(d, spec, odds.Standard.Certificate, price, &q, [3]int{}, []string{"all"}, caps)
				if err != nil || p <= 0 || spread == 0 && price.Tenths != 9*n*(n-1) {
					t.Fatalf("馬単 %d頭 %s: %v 倍率10倍値=%d", n, price.Key, err, price.Tenths)
				}
				// Cは係数と共通QがBと同じ。上限500倍時の試算を別の凍結表と照合。
				_, other, ok := c.StandardQuote(price.Kind, price.Key)
				if !ok || other != min(5000, q.tenths) {
					t.Fatalf("500倍照合: %s %d/%d", price.Key, other, q.tenths)
				}
			}
			all := caps[1].bins["all"]
			if int(all.Events) != n*(n-1) || math.Abs(all.Probability-1) > 1e-12 || spread > 0 && all.AtCap == 0 {
				t.Fatalf("点数・確率和・上限: %+v", all)
			}
		}
	}
}
