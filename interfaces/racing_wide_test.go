package interfaces

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

func TestWideDiscordPairChoices(t *testing.T) {
	for _, n := range []int{4, 5, 6, 7, 8} {
		c := placeCardFixture(t, n, true, true)
		if slices.Contains(standardEditorKinds(c), "wide") || len(standardPrefixOptions(c, "wide", nil, 0)) > 0 {
			t.Fatal("旧価格に後付け")
		}
		// 馬番と馬IDは逆順。どちらから選んでも同じ倍率を示す。
		for _, minimum := range []int{4, 5} {
			o := racing.OddsSnapshot{RaceID: c.ID, Version: racing.OddsVersion}
			for i, e := range c.Entries {
				o.Entries = append(o.Entries, racing.OddsEntry{HorseID: e.HorseID, Rating: float64(i) * 3, Probability: 1 / float64(n), Tenths: e.OddsTenths})
			}
			profile := racing.StandardProfile(fmt.Sprintf("r4x1-b-w%dc100-v1", minimum))
			sales := racing.StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true, Wide: true}
			if err := racing.FreezeCertifiedOdds(&o, sales, profile); err != nil {
				t.Fatal(err)
			}
			c.Standard = o.StandardPublic()
			first := standardPrefixOptions(c, "wide", nil, 0)
			if slices.Contains(standardEditorKinds(c), "wide") != (n >= minimum) || slices.Contains(standardEditorKinds(c), "place") != (n >= 5) {
				t.Fatal("発売条件")
			}
			if n < minimum {
				if len(first) != 0 {
					t.Fatal("対象外に選択肢あり")
				}
				continue
			}
			if len(first) != n || len(first) > 25 {
				t.Fatal("1頭目候補")
			}
			for i, a := range c.Entries {
				if first[i].Description != "" || first[i].Value != strconv.Itoa(a.Number) {
					t.Fatal("1頭目でペアの倍率を提示")
				}
				second := standardPrefixOptions(c, "wide", []int{a.HorseID}, 0)
				if len(second) != n-1 || len(second) > 25 {
					t.Fatal("2頭目候補")
				}
				for _, b := range second {
					number, err := strconv.Atoi(b.Value)
					if err != nil || number == a.Number || number < 1 || number > n {
						t.Fatal("相手馬", b.Value)
					}
					other := c.Entries[number-1].HorseID
					odds, model, version := standardPublicQuote(c, "wide", []int{other, a.HorseID})
					if b.Description != racingOddsLabel(odds, true) || odds < 10 || model != string(profile) || version != "2" {
						t.Fatal("ペアの凍結倍率", b.Description, odds, model, version)
					}
				}
			}
		}
		c.Entries[0].Name = strings.Repeat("🐴", 100)
		if label := standardSelection(c, "wide", []int{c.Entries[n-1].HorseID, c.Entries[0].HorseID}); label != fmt.Sprintf("1番－%d番", n) {
			t.Fatal("長名で馬番欠落", label)
		}
	}
}

func TestWidePrivateAndPublicNotices(t *testing.T) {
	for _, refunded := range []bool{false, true} {
		fixture := standardNoticeFixture(t, refunded)
		r := &fixture.race
		r.Odds = &racing.OddsSnapshot{RaceID: r.ID, Version: racing.OddsVersion, Entries: r.Odds.Entries}
		if err := racing.FreezeCertifiedOdds(r.Odds, racing.StandardSales{MultiWin: true, Place: true, Quinella: true, Wide: true}, "r4x1-b-w4c100-v1"); err != nil {
			t.Fatal(err)
		}
		fixture.rows = fixture.rows[:2] // 取消・改券前の2行を残す。
		var payout int64
		for _, pair := range []struct {
			kind racing.StandardKind
			ids  []int
		}{
			{racing.TicketWide, []int{1, 2}}, {racing.TicketWide, []int{1, 3}}, {racing.TicketWide, []int{2, 3}},
			{racing.TicketWide, []int{1, 4}}, {racing.TicketQuinella, []int{1, 2}}, {racing.TicketPlace, []int{1}},
		} {
			_, key, err := racing.NormalizeStandardSelection(pair.kind, pair.ids)
			rule, odds, ok := r.Odds.StandardQuote(pair.kind, key)
			if !ok || err != nil {
				t.Fatal(pair, err)
			}
			ticket := usecase.FinanceTicket{ID: int64(len(fixture.rows) + 1), RaceID: r.ID, User: "81111", ResultID: r.ResultID, Kind: pair.kind, Selection: pair.ids, SelectionKey: key,
				Stake: 10, OddsTenths: odds, OddsVersion: rule.ModelVersion, RuleVersion: rule.Version, Status: usecase.TicketWon, Payout: int64(odds)}
			if pair.kind == racing.TicketPlace {
				ticket.HorseID = 1
			}
			kind := "payout"
			if refunded {
				ticket.Status, ticket.Payout, kind = usecase.TicketRefunded, 10, "refund"
			} else if key == "1:4" {
				ticket.Status, ticket.Payout, kind = usecase.TicketLost, 0, "loss"
			}
			payout += ticket.Payout
			fixture.rows = append(fixture.rows, usecase.RacingSettlementTicket{Ticket: ticket, Ledger: usecase.RacingSettlementLedger{
				Count: 1, User: ticket.User, Kind: kind, ResultID: r.ResultID, Delta: fgb.Delta{Available: ticket.Payout, Held: -ticket.Stake}}})
		}
		reader := usecase.NewRacingRead(fixture)
		dm := &dmTestClient{recipient: "81111"}
		private := RacingDMWorker{Store: &dmTestStore{eligible: true}, Reader: reader, Client: dm, Guild: "999", BotID: "55"}
		err := private.deliver(t.Context(), usecase.RacingDMJob{RaceID: r.ID, User: "81111", Token: "token"})
		want := fmt.Sprintf("確定馬券 6枚\n購入合計 60 F$｜払戻合計 %d F$｜純収支 %+d F$", payout, payout-60)
		if err != nil || dm.sends != 1 || strings.Count(dm.content, "ワイド ") != 4 || !strings.Contains(dm.content, "ワイド 2番 テスト馬2－3番 テスト馬3") || !strings.Contains(dm.content, want) || len(utf16.Encode([]rune(dm.content))) > 1990 {
			t.Fatalf("本人DM: %v %s", err, dm.content)
		}
		store := &pnlNoticeStore{announced: true}
		store.failCheckpoint = -1
		client := new(deliveryNamedClient)
		public := RacingDeliveryWorker{Store: store, Reader: reader, Client: client, Guild: "999", Channel: "123", Messages: true}
		err = public.deliver(t.Context(), usecase.RacingDeliveryJob{Key: "race_pnl:" + r.ID, Kind: "race_pnl", Subject: r.ID, Destination: "123"})
		net := fmt.Sprintf("%+d F$", payout-60)
		if refunded {
			net = "返還 0 F$"
		}
		if err != nil || client.sends != 1 || !strings.Contains(client.content, "購入者 1人｜合計 6枚") || !strings.Contains(client.content, "　6枚｜"+net) {
			t.Fatalf("公開集計: %v %s", err, client.content)
		}
		for _, secret := range []string{"81111", "ワイド", "複勝", "馬連", "テスト馬", "購入合計", "払戻", "残高", "債務"} {
			if strings.Contains(client.content, secret) {
				t.Fatalf("公開不可: %s", client.content)
			}
		}
	}
}
