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
	"github.com/bwmarrin/discordgo"
)

func TestTrioDiscordChoices(t *testing.T) {
	for n := 4; n <= 8; n++ {
		c := placeCardFixture(t, n, true, true)
		if slices.Contains(standardEditorKinds(c), "trio") || len(standardPrefixOptions(c, "trio", nil, 0)) != 0 {
			t.Fatal("旧契約への後付け")
		}
		o := racing.OddsSnapshot{RaceID: c.ID, Version: racing.OddsVersion}
		for i, e := range c.Entries {
			o.Entries = append(o.Entries, racing.OddsEntry{HorseID: e.HorseID, Rating: float64(4 * i), Probability: 1 / float64(n), Tenths: e.OddsTenths})
		}
		const profile = "r4x1-b-u1000-v1"
		sales := racing.StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true, Trifecta: true, Wide: true, Trio: true}
		if err := racing.FreezeCertifiedOdds(&o, sales, profile); err != nil {
			t.Fatal(err)
		}
		c.Standard = o.StandardPublic()
		if !slices.Contains(standardEditorKinds(c), "trio") || strings.Contains(racingCard(c), "－2番") {
			t.Fatal("券種選択または公開本文")
		}
		// 選択肢は出走頭数以下。馬ID順ではなく馬番順で候補を見せ、3頭目にだけ倍率を表示する。
		visits := map[string]int{}
		var choose func([]int)
		choose = func(prefix []int) {
			options := standardPrefixOptions(c, "trio", prefix, 0)
			if len(options) != n-len(prefix) || len(options) > 25 {
				t.Fatal("選択肢数", prefix, len(options))
			}
			for _, opt := range options {
				num, err := strconv.Atoi(opt.Value)
				if err != nil || num < 1 || num > n || slices.Contains(prefix, c.Entries[num-1].HorseID) {
					t.Fatal("重複選択", prefix, opt)
				}
				next := append(slices.Clone(prefix), c.Entries[num-1].HorseID)
				if len(next) < 3 {
					if opt.Description != "" {
						t.Fatal("未確定倍率")
					}
					choose(next)
					continue
				}
				_, key, err := racing.NormalizeStandardSelection(racing.TicketTrio, next)
				rule, want, ok := o.StandardQuote(racing.TicketTrio, key)
				got, version, rv := standardPublicQuote(c, "trio", next)
				if err != nil || !ok || got != want || version != profile || rv != rule.Version || opt.Description != racingOddsLabel(want, true) {
					t.Fatal(next, opt, want, got)
				}
				visits[key]++
			}
		}
		choose(nil)
		if len(visits) != n*(n-1)*(n-2)/6 {
			t.Fatal("組合せ欠落")
		}
		for k, v := range visits {
			if v != 6 {
				t.Fatal(k, v)
			}
		}
		view := usecase.RacingTicketManagement{Card: c}
		bot := NewRacingDiscord(&standardFakeReader{view: view}, new(standardFakeFinance), "100")
		p := racingPrompt{actor: racingActor{"100", "200", "300"}, race: c.ID, alias: "buy", kind: "trio", selection: []int{38, 40}, amount: 10}
		msg, controls, err := bot.standardEditor(view, p)
		if err != nil || !strings.Contains(msg, "選択済み：1番 試験馬1－3番 試験馬3") || len(controls) != 5 {
			t.Fatal("3頭目選択", err, msg)
		}
		for _, row := range controls {
			components := row.(discordgo.ActionsRow).Components
			if len(components) > 5 {
				t.Fatal("ボタン数")
			}
			for _, elem := range components {
				switch e := elem.(type) {
				case discordgo.SelectMenu:
					if len(e.CustomID) > 100 || len(e.Options) > 25 {
						t.Fatal("選択欄上限")
					}
				case discordgo.Button:
					if len(e.CustomID) > 100 {
						t.Fatal("ボタンID上限")
					}
				}
			}
		}
		for i := range c.Entries {
			c.Entries[i].Name = strings.Repeat("🐴", 100)
		}
		if got := standardSelection(c, "trio", []int{38, 40, 39}); got != "1番－2番－3番" {
			t.Fatal(got)
		}
		if got := standardSelection(c, "trifecta", []int{38, 40, 39}); got != "3番→1番→2番" {
			t.Fatal(got)
		}
	}
}

// 同じ上位3頭に対して三連複・三連単・ワイドの5券が同時に的中する。
// 旧券と取消を含む行から、本人DMと告知済みの公開収支が同じ最終券だけを使うこと。
func TestTrioPrivateAndPublicNotices(t *testing.T) {
	for _, refunded := range []bool{false, true} {
		fixture := standardNoticeFixture(t, refunded)
		r := &fixture.race
		r.Odds = &racing.OddsSnapshot{RaceID: r.ID, Version: racing.OddsVersion, Entries: r.Odds.Entries}
		if err := racing.FreezeCertifiedOdds(r.Odds, racing.StandardSales{Trio: true, Trifecta: true, Wide: true}, "r4x1-b-u1000-v1"); err != nil {
			t.Fatal(err)
		}
		fixture.rows = fixture.rows[:2]
		var payout int64
		for _, pick := range []struct {
			kind racing.StandardKind
			key  string
			won  bool
		}{
			{racing.TicketTrio, "1:2:3", true}, {racing.TicketTrio, "1:2:4", false},
			{racing.TicketTrifecta, "1:2:3", true}, {racing.TicketTrifecta, "2:1:3", false},
			{racing.TicketWide, "1:2", true}, {racing.TicketWide, "2:3", true}, {racing.TicketWide, "1:3", true},
		} {
			idx := slices.IndexFunc(r.Odds.Standard.Prices, func(p racing.StandardPrice) bool { return p.Kind == pick.kind && p.Key == pick.key })
			rule, odds, ok := r.Odds.StandardQuote(pick.kind, pick.key)
			if !ok || idx < 0 {
				t.Fatal(pick)
			}
			ticket := usecase.FinanceTicket{ID: int64(len(fixture.rows) + 1), RaceID: r.ID, User: "81111", ResultID: r.ResultID, Kind: pick.kind, Selection: r.Odds.Standard.Prices[idx].Selection, SelectionKey: pick.key, Stake: 10, OddsTenths: odds, OddsVersion: rule.ModelVersion, RuleVersion: rule.Version, Status: usecase.TicketWon, Payout: int64(odds)}
			kind := "payout"
			if refunded {
				ticket.Status, ticket.Payout, kind = usecase.TicketRefunded, 10, "refund"
			} else if !pick.won {
				ticket.Status, ticket.Payout, kind = usecase.TicketLost, 0, "loss"
			}
			payout += ticket.Payout
			fixture.rows = append(fixture.rows, usecase.RacingSettlementTicket{Ticket: ticket, Ledger: usecase.RacingSettlementLedger{Count: 1, User: ticket.User, Kind: kind, ResultID: r.ResultID, Delta: fgb.Delta{Available: ticket.Payout, Held: -10}}})
		}
		reader := usecase.NewRacingRead(fixture)
		dm := &dmTestClient{recipient: "81111"}
		private := RacingDMWorker{Store: &dmTestStore{eligible: true}, Reader: reader, Client: dm, Guild: "999", BotID: "55"}
		err := private.deliver(t.Context(), usecase.RacingDMJob{RaceID: r.ID, User: "81111", Token: "token"})
		want := fmt.Sprintf("確定馬券 7枚\n購入合計 70 F$｜払戻合計 %d F$｜純収支 %+d F$", payout, payout-70)
		if err != nil || dm.sends != 1 || !strings.Contains(dm.content, want) || !strings.Contains(dm.content, "三連複 1番 テスト馬1－2番 テスト馬2－3番 テスト馬3") || !strings.Contains(dm.content, "三連単 2番 テスト馬2→1番 テスト馬1→3番 テスト馬3") || len(utf16.Encode([]rune(dm.content))) > 1990 {
			t.Fatal("本人DM", err, dm.content)
		}
		store := &pnlNoticeStore{announced: true}
		store.failCheckpoint = -1
		client := new(deliveryNamedClient)
		public := RacingDeliveryWorker{Store: store, Reader: reader, Client: client, Guild: "999", Channel: "123", Messages: true}
		err = public.deliver(t.Context(), usecase.RacingDeliveryJob{Key: "race_pnl:" + r.ID, Kind: "race_pnl", Subject: r.ID, Destination: "123"})
		net := fmt.Sprintf("%+d F$", payout-70)
		if refunded {
			net = "返還 0 F$"
		}
		if err != nil || client.sends != 1 || !strings.Contains(client.content, "購入者 1人｜合計 7枚") || !strings.Contains(client.content, "　7枚｜"+net) {
			t.Fatal("公開集計", err, client.content)
		}
		for _, secret := range []string{"81111", "三連複", "三連単", "ワイド", "テスト馬", "購入合計", "払戻", "残高", "債務"} {
			if strings.Contains(client.content, secret) {
				t.Fatal("公開不可", client.content)
			}
		}
	}
}
