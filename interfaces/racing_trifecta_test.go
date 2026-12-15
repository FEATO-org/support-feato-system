package interfaces

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

func trifectaCard(t *testing.T) usecase.PublicRacingCard {
	t.Helper()
	card := placeCardFixture(t, 8, false, true)
	o := racing.OddsSnapshot{RaceID: card.ID, Version: racing.OddsVersion}
	for i, e := range card.Entries {
		o.Entries = append(o.Entries, racing.OddsEntry{HorseID: e.HorseID, Rating: float64(2 * i), Probability: 1.0 / 8, Tenths: e.OddsTenths})
	}
	if err := racing.FreezeCertifiedOdds(&o, racing.StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true, Trifecta: true}, "r4x1-b-t1000-v1"); err != nil {
		t.Fatal(err)
	}
	card.Standard = o.StandardPublic()
	return card
}

func TestTrifectaDiscord(t *testing.T) {
	for _, button := range []bool{false, true} {
		card := trifectaCard(t)
		if len(card.Standard.Prices) != 436 || strings.Contains(racingCard(card), "→3番") {
			t.Fatal("公開本文での買い目列挙")
		}
		ids := []int{40, 33, 34}
		odds, model, version := standardPublicQuote(card, "trifecta", ids)
		if odds < 10 || model != "r4x1-b-t1000-v1" || version != "2" {
			t.Fatal("価格版の欠落")
		}
		view := usecase.RacingTicketManagement{Card: card, Total: 50, Tickets: []usecase.FinanceTicket{{ID: 80, Kind: racing.TicketTrifecta, Selection: ids, Stake: 50, OddsTenths: odds, Status: usecase.TicketOpen, RuleVersion: version, OddsVersion: model}}}
		reader := &standardFakeReader{racingFakeReader: &racingFakeReader{card: card}, view: view}
		finance := new(standardFakeFinance)
		a := NewRacingDiscord(reader, finance, "100")
		now := card.Cutoff.Add(-time.Hour)
		a.now = func() time.Time { return now }
		client := new(standardEditorFakeClient)
		request := 1000
		handle := func(i *discordgo.InteractionCreate) {
			t.Helper()
			request++
			i.ID = strconv.Itoa(request)
			if ok, err := a.Handle(t.Context(), client, i); !ok || err != nil || !client.private {
				t.Fatalf("本人操作 %v %v %s", ok, err, client.text)
			}
			if len(client.buttons) > 5 || len(utf16.Encode([]rune(client.text))) > 1990 {
				t.Fatalf("Discordの上限 %d行 %s", len(client.buttons), client.text)
			}
			for _, row := range client.buttons {
				children := row.(discordgo.ActionsRow).Components
				if len(children) > 5 {
					t.Fatal("ボタン数")
				}
				for _, component := range children {
					switch c := component.(type) {
					case discordgo.Button:
						if len(c.CustomID) > 100 {
							t.Fatal("ボタンID")
						}
					case discordgo.SelectMenu:
						if len(c.CustomID) > 100 || len(c.Options) > 25 || len(c.Options) == 0 {
							t.Fatal("select上限")
						}
					}
				}
			}
		}
		ctrl := func(action string) string { return editorComponentID(t, client.buttons, action) }
		if button {
			var buy string
			for _, row := range RacingPublicButtons(card.ID) {
				for _, c := range row.(discordgo.ActionsRow).Components {
					if b, ok := c.(discordgo.Button); ok && b.Label == "馬券購入・変更・取消" {
						buy = b.CustomID
					}
				}
			}
			if buy == "" {
				t.Fatal("公開ボタンなし")
			}
			handle(racingClick("300", "", buy))
		} else {
			handle(racingCommand("300", "race", "bet"))
		}
		handle(racingClick("300", "", ctrl("kind-trifecta")))
		menu := editorSelect(t, client.buttons, "first")
		if len(menu.Options) != 8 || menu.Options[0].Description != "" || menu.Placeholder != "1着馬" {
			t.Fatal("1着馬の候補")
		}
		handle(racingSelect(menu.CustomID, "1"))
		second := editorSelect(t, client.buttons, "second")
		if len(second.Options) != 7 || second.Options[0].Description != "" || second.Placeholder != "2着馬" {
			t.Fatal("2着馬の候補")
		}
		for _, o := range second.Options {
			if o.Value == "1" {
				t.Fatal("1着馬の再選択")
			}
		}
		handle(racingSelect(second.CustomID, "1"))
		if !strings.Contains(client.text, "入力内容を確認") {
			t.Fatal("重複選択")
		}
		handle(racingSelect(ctrl("second"), "8"))
		third := editorSelect(t, client.buttons, "third")
		if len(third.Options) != 6 || !strings.HasPrefix(third.Placeholder, "3着馬") {
			t.Fatal("3着馬の候補")
		}
		for _, o := range third.Options {
			if o.Value == "1" || o.Value == "8" || o.Description == "" {
				t.Fatal("除外または倍率の欠落")
			}
			if o.Value == "7" && o.Description != racingOddsLabel(odds, true) {
				t.Fatal("凍結倍率と不一致")
			}
		}
		handle(racingClick("300", "", ctrl("reset")))
		if len(editorSelect(t, client.buttons, "first").Options) != 8 {
			t.Fatal("選び直し")
		}
		handle(racingSelect(ctrl("first"), "1"))
		handle(racingSelect(ctrl("second"), "8"))
		handle(racingSelect(ctrl("third"), "7"))
		handle(racingSelect(ctrl("amount"), "100"))
		review := ctrl("review")
		handle(racingSelect(third.CustomID, "6"))
		if !strings.Contains(client.text, "期限切れ") {
			t.Fatal("古い3着選択が有効")
		}
		handle(racingClick("300", "", review))
		for _, want := range []string{"三連単の確認", "1番 試験馬1→8番 試験馬8→7番 試験馬7", "変更後 150 F$", racingOddsLabel(odds, true), fmt.Sprintf("的中時払戻 %d F$", 15*odds)} {
			if !strings.Contains(client.text, want) {
				t.Fatalf("確認 %s: %s", want, client.text)
			}
		}
		confirm := racingButton(t, &client.racingFakeDiscord)
		handle(racingClick("301", "", confirm))
		if finance.calls != 0 || !strings.Contains(client.text, "本人") {
			t.Fatal("本人以外の確認成立")
		}
		reader.view.Tickets[0].ID, reader.view.Tickets[0].Stake, reader.view.Total = 81, 150, 150
		finance.receipt.Ticket = reader.view.Tickets[0]
		handle(racingClick("300", "", confirm))
		bet := finance.bet
		if finance.calls != 1 || bet.ExpectedTicketID != 80 || bet.Kind != racing.TicketTrifecta || !slices.Equal(bet.Selection, ids) || bet.Stake != 100 || bet.ExpectedOddsVersion != model || bet.ExpectedRuleVersion != version || bet.ExpectedOddsTenths != odds {
			t.Fatalf("本人確定: %+v", bet)
		}
		if !strings.Contains(client.text, "100 F$追加購入") || !strings.Contains(client.text, "券81｜三連単 1番 試験馬1→8番 試験馬8→7番 試験馬7") {
			t.Fatal(client.text)
		}
		handle(racingClick("300", "", confirm))
		if finance.calls != 1 {
			t.Fatal("確定ボタン再使用")
		}
		handle(racingCommand("300", "race", "bet"))
		stale := ctrl("kind-trifecta")
		now = now.Add(5 * time.Minute)
		handle(racingClick("300", "", stale))
		if !strings.Contains(client.text, "期限切れ") {
			t.Fatal("期限切れ操作")
		}
	}
}

func TestTrifectaPrivateDM(t *testing.T) {
	card := trifectaCard(t)
	selection := []int{40, 33, 34}
	owner := usecase.RacingSettlementOwner{User: "300", Stake: 1000, Payout: 1000000, Net: 999000, Tickets: []usecase.FinanceTicket{{Kind: racing.TicketTrifecta, Selection: selection, Stake: 1000, OddsTenths: 10000, RuleVersion: "2", Payout: 1000000, Status: usecase.TicketWon}}}
	settled := usecase.RacingSettlement{Race: usecase.PublicFinanceRace{ID: card.ID, Entries: card.Entries, Scheduled: card.Scheduled}, Owners: []usecase.RacingSettlementOwner{owner}}
	msg, err := racingDMContent(settled, "300")
	if err != nil || !strings.Contains(msg, "三連単 1番 試験馬1→8番 試験馬8→7番 試験馬7") || !strings.Contains(msg, "1000.0倍") || !strings.Contains(msg, "1000000 F$") {
		t.Fatalf("%v %s", err, msg)
	}
	for i := range card.Entries {
		card.Entries[i].Name = strings.Repeat("🐴", 150)
	}
	if got := standardSelection(card, "trifecta", selection); got != "1番→8番→7番" {
		t.Fatalf("長い馬名で順序が欠落: %s", got)
	}
}
