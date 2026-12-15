package usecase

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// 発売時の馬番順と永続ID順を意図的に逆にする。現マスターを参照すると失敗する。
type quinellaHistoryFixture struct {
	RacingReadSnapshot
	rows    []FinanceTicket
	races   map[string]FinanceRace
	queries int
}

func (f *quinellaHistoryFixture) View(_ context.Context, read func(RacingReadSnapshot) error) error {
	return read(f)
}
func (f *quinellaHistoryFixture) Account(user string) (FinanceAccount, error) {
	return FinanceAccount{User: user}, nil
}
func (f *quinellaHistoryFixture) TicketPage(_ string, _ int64, limit int) ([]FinanceTicket, error) {
	return f.rows[:min(limit, len(f.rows))], nil
}
func (f *quinellaHistoryFixture) Race(id string) (FinanceRace, error) {
	f.queries++
	r, ok := f.races[id]
	if !ok {
		return FinanceRace{}, ErrFinanceMissing
	}
	return r, nil
}
func (f *quinellaHistoryFixture) Master() (racing.Master, error) {
	return racing.Master{}, ErrFinanceInvariant
}

func TestQuinellaHistoryFrozenBibOrder(t *testing.T) {
	for _, distinct := range []int{1, RacingPageSize} {
		f := &quinellaHistoryFixture{races: map[string]FinanceRace{}}
		for i := range RacingPageSize {
			id := FinanceRaceID("2027-01-04", i%distinct+1)
			r, ok := f.races[id]
			if !ok {
				r = FinanceRace{ID: id, Input: &racing.EngineInput{RaceID: id}, Odds: &racing.OddsSnapshot{RaceID: id, Version: racing.OddsVersion}}
				for j := range 8 {
					h := racing.Horse{ID: 40 - j, Name: fmt.Sprintf("凍結馬%d", j+1)}
					r.Input.Entries = append(r.Input.Entries, racing.EngineEntry{Number: j + 1, Horse: h})
					r.Odds.Entries = append(r.Odds.Entries, racing.OddsEntry{HorseID: h.ID, Rating: float64(j), Probability: 0.125, Tenths: 72})
				}
				sales := racing.StandardSales{Quinella: true}
				var err error
				if i%2 == 1 {
					err = racing.FreezeStandardOdds(r.Odds, sales)
				} else {
					err = racing.FreezeCertifiedOdds(r.Odds, sales, "r4x1-b-v1")
				}
				if err != nil {
					t.Fatal(err)
				}
				f.races[id] = r
			}
			selection, key, err := racing.NormalizeStandardSelection(racing.TicketQuinella, []int{40, 33})
			if err != nil {
				t.Fatal(err)
			}
			rule, price, ok := r.Odds.StandardQuote(racing.TicketQuinella, key)
			if !ok {
				t.Fatal("馬連価格なし")
			}
			f.rows = append(f.rows, FinanceTicket{ID: 100 - int64(i), RaceID: id, User: "300", Stake: 10, Kind: rule.Kind,
				Selection: selection, SelectionKey: key, OddsTenths: price, OddsVersion: rule.ModelVersion,
				RuleVersion: rule.Version, Status: TicketReplaced})
		}
		// ページ末尾の「続き」判定用。競走の照会が1件でも多ければ失敗する。
		f.rows = append(f.rows, FinanceTicket{ID: 1, Kind: racing.TicketQuinella, RaceID: "not-on-page"})
		read := NewRacingRead(f)
		history, err := read.Tickets(t.Context(), "300", 0)
		if err != nil || f.queries != distinct || len(history.Rows) != RacingPageSize || history.Next != f.rows[RacingPageSize-1].ID {
			t.Fatalf("取得回数 %d/%d, ページ %+v: %v", f.queries, distinct, history, err)
		}
		for i, row := range history.Rows {
			if row.Horse != "1番 凍結馬1－8番 凍結馬8" || row.OddsTenths != f.rows[i].OddsTenths || f.rows[i].Selection[0] != 33 {
				t.Fatalf("表示または保存値が不正: %+v", row)
			}
		}
		f.rows[0].OddsVersion = "unknown"
		if _, err := read.Tickets(t.Context(), "300", 0); !errors.Is(err, ErrFinanceInvariant) {
			t.Fatalf("未知の価格版を表示: %v", err)
		}
	}
}

func TestQuinellaStudy(t *testing.T) {
	var data bytes.Buffer
	if _, err := GenerateSlotStandardDataset(t.Context(), &data, 25001, 1, "test"); err != nil {
		t.Fatal(err)
	}
	run, err := AnalyzeQuinella(bytes.NewReader(data.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	again, err := AnalyzeQuinella(bytes.NewReader(data.Bytes()))
	if err != nil || !reflect.DeepEqual(run, again) || run.ChangedWin != 0 || len(run.Cutoffs[1]) != 4 {
		t.Fatalf("再現性または単勝が変化: %v", err)
	}
	control, err := AnalyzeTrifecta(bytes.NewReader(data.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"winPlace", "four"} {
		actual := run.Cutoffs[1][200].Strategies[name]
		actual.AccountROI = nil
		if !reflect.DeepEqual(actual, control.Cutoffs[1][1000].Strategies[name]) {
			t.Fatalf("現行200倍で#73の対照口座が変化: %s", name)
		}
	}
	var previous int64
	for _, cap := range []int{100, 200, 250, 500} {
		sample := run.Cutoffs[1][cap]
		all := sample.Bins["all"]
		if all.Hits != 14 || all.Events != sample.Bins["field/6"].Events+sample.Bins["field/8"].Events ||
			all.Base90Tenths > all.ReturnedTenths || all.ReturnedTenths < previous || float64(all.ReturnedTenths) > all.UnroundedTenths+1e-9 {
			t.Fatalf("上限 %d の集計: %+v", cap, all)
		}
		previous = all.ReturnedTenths
		for name, row := range sample.Strategies {
			if row.Available-row.Debt != 20_000+row.Payout-row.Stake || row.Loan-row.Repaid != row.Debt ||
				row.Weeks != 20 || len(row.AccountROI) != 20 {
				t.Fatalf("上限 %d の口座: %s", cap, name)
			}
			if (name == "random300" || name == "four300") && row.Stake > 20*14*300 {
				t.Fatal("300枠超過")
			}
		}
	}
	if _, err := AnalyzeQuinella(bytes.NewReader(data.Bytes()[:data.Len()-15])); err == nil {
		t.Fatal("欠損系列を受理")
	}
}

// 実番組に現れなかった4頭も同じ証明・価格経路で確認する。
// BとCはQと馬連係数が等しいため、試算250倍の独立な照合先にCを使える。
func TestQuinellaComparisonPrices(t *testing.T) {
	spec, err := racing.StandardProfileSpecification("r4x1-b-v1")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{4, 6, 8} {
		for _, spread := range []float64{0, 20} {
			sales := racing.StandardSales{Quinella: true, Exacta: true}
			b := racing.OddsSnapshot{Version: racing.OddsVersion, RaceID: "test"}
			for i := range n {
				b.Entries = append(b.Entries, racing.OddsEntry{HorseID: 40 - i, Rating: spread * float64(i), Probability: 1 / float64(n), Tenths: 9 * n})
			}
			c := b
			if err := racing.FreezeCertifiedOdds(&b, sales, spec.ID); err != nil {
				t.Fatal(err)
			}
			if err := racing.FreezeCertifiedOdds(&c, sales, "r4x1-c-v1"); err != nil {
				t.Fatal(err)
			}
			d, err := racing.NewDepthRankDistribution(b.Entries, spec.Temperatures)
			if err != nil {
				t.Fatal(err)
			}
			caps := []*linkedCap{newLinkedCap(racing.TicketQuinella, 2500), newLinkedCap(racing.TicketQuinella, 5000)}
			count, above := 0, 0
			for _, price := range b.Standard.Prices {
				if price.Kind != racing.TicketQuinella {
					continue
				}
				count++
				rule, other, ok := c.StandardQuote(price.Kind, price.Key)
				if !ok {
					t.Fatal("Cの価格なし")
				}
				q := linkedQuote{rule: b.Standard.Rules[1], tenths: price.Tenths}
				p, err := observeQuinella(d, spec, b.Standard.Certificate, price, &q, [3]int{}, []string{"all"}, caps)
				if err != nil || min(q.tenths, rule.MaxTenths) != other || q.tenths > 5000 {
					t.Fatalf("比較価格 %d/%d: %v", q.tenths, other, err)
				}
				if q.tenths > 2000 {
					above++
				}
				if spread == 0 && (price.Tenths != 925*n*(n-1)/200 || p <= 0) {
					t.Fatalf("等重みの切り捨て %d頭: %d", n, price.Tenths)
				}
				a, b := price.Selection[0], price.Selection[1]
				if !rule.Hit(price.Selection, []int{b, a}) || rule.Hit(price.Selection, []int{a, 99, b}) {
					t.Fatal("逆順または3着を誤判定")
				}
			}
			if count != n*(n-1)/2 || spread > 0 && above == 0 {
				t.Fatalf("組数 %d / 200倍超 %d", count, above)
			}
		}
	}
}
