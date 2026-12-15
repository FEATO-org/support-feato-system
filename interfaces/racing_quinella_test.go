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

func TestQuinellaDiscord(t *testing.T) {
	for _, tc := range []struct {
		n       int
		legacy  bool
		reverse bool
	}{{4, true, true}, {4, false, false}, {6, false, true}, {8, false, false}, {8, false, true}} {
		card := placeCardFixture(t, tc.n, tc.legacy, true)
		o := racing.OddsSnapshot{Version: racing.OddsVersion, RaceID: card.ID}
		for i, e := range card.Entries {
			o.Entries = append(o.Entries, racing.OddsEntry{HorseID: e.HorseID, Rating: float64(3 * i), Probability: 1 / float64(tc.n), Tenths: e.OddsTenths})
		}
		sales := racing.StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true}
		var err error
		if tc.legacy {
			err = racing.FreezeStandardOdds(&o, sales)
		} else {
			err = racing.FreezeCertifiedOdds(&o, sales, "r4x1-b-v1")
		}
		if err != nil {
			t.Fatal(err)
		}
		card.Standard = o.StandardPublic()
		a, b := card.Entries[0], card.Entries[tc.n-1]
		ids := []int{b.HorseID, a.HorseID}
		quote, model, rule := standardPublicQuote(card, "quinella", ids)
		exacta, _, _ := standardPublicQuote(card, "exacta", ids)
		if quote <= 0 || exacta <= 0 {
			t.Fatal("価格なし")
		}
		limit := card.PurchaseLimit()
		if tc.legacy && limit != 300 || !tc.legacy && limit != 1000 {
			t.Fatal("上限不一致")
		}
		// 馬番と馬IDは逆順。馬単が先にあっても、馬連の有効券だけを増額する。
		view := usecase.RacingTicketManagement{Card: card, Total: limit - 50, Tickets: []usecase.FinanceTicket{
			{ID: 81, Kind: racing.TicketExacta, Selection: ids, Stake: limit - 100, OddsTenths: exacta, Status: usecase.TicketOpen},
			{ID: 82, Kind: racing.TicketQuinella, Selection: ids, Stake: 50, OddsTenths: quote, Status: usecase.TicketOpen, OddsVersion: model, RuleVersion: rule},
		}}
		reader := &standardFakeReader{racingFakeReader: &racingFakeReader{card: card}, view: view}
		finance := new(standardFakeFinance)
		s := NewRacingDiscord(reader, finance, "100")
		s.now = func() time.Time { return card.Cutoff.Add(-time.Hour) }
		client := new(standardEditorFakeClient)
		serial := 900
		handle := func(i *discordgo.InteractionCreate) {
			t.Helper()
			serial++
			i.ID = strconv.Itoa(serial)
			if ok, err := s.Handle(t.Context(), client, i); !ok || err != nil || !client.private {
				t.Fatalf("本人操作 %t %v: %s", ok, err, client.text)
			}
			if len(client.buttons) > 5 || len(utf16.Encode([]rune(client.text))) > 1990 {
				t.Fatal("Discord上限")
			}
			for _, row := range client.buttons {
				items := row.(discordgo.ActionsRow).Components
				if len(items) > 5 {
					t.Fatal("ボタン数超過")
				}
				for _, item := range items {
					if menu, ok := item.(discordgo.SelectMenu); ok && (len(menu.Options) > 25 || len(menu.Options) == 0) {
						t.Fatalf("選択肢数 %d", len(menu.Options))
					}
				}
			}
		}
		ctrl := func(action string) string { return editorComponentID(t, client.buttons, action) }
		handle(racingCommand("300", "race", "bet"))
		handle(racingClick("300", "", ctrl("kind-quinella")))
		first := editorSelect(t, client.buttons, "first")
		if len(first.Options) != tc.n || first.Options[0].Description != "" || !strings.Contains(client.text, "選んだ2頭が1・2着なら的中（順不同）") {
			t.Fatal(client.text)
		}
		if tc.reverse {
			a, b = b, a
		}
		handle(racingSelect(first.CustomID, strconv.Itoa(a.Number)))
		second := editorSelect(t, client.buttons, "second")
		if len(second.Options) != tc.n-1 {
			t.Fatalf("相手馬: %+v", second)
		}
		for _, option := range second.Options {
			if option.Value == strconv.Itoa(a.Number) || option.Description == "" ||
				option.Value == strconv.Itoa(b.Number) && option.Description != racingOddsLabel(quote, !tc.legacy) {
				t.Fatalf("相手馬または倍率不正: %+v", option)
			}
		}
		handle(racingSelect(second.CustomID, strconv.Itoa(a.Number)))
		if !strings.Contains(client.text, "入力内容を確認") {
			t.Fatal("同一馬選択")
		}
		handle(racingSelect(ctrl("second"), strconv.Itoa(b.Number)))
		handle(racingSelect(ctrl("amount"), "100"))
		if !strings.Contains(client.text, "残り購入枠を超えています") {
			t.Fatal(client.text)
		}
		handle(racingSelect(ctrl("amount"), "50"))
		want := fmt.Sprintf("1番 試験馬1－%d番 試験馬%d", tc.n, tc.n)
		if !strings.Contains(client.text, want) || !strings.Contains(client.text, "順不同") {
			t.Fatal(client.text)
		}
		handle(racingClick("300", "", ctrl("review")))
		for _, value := range []string{"馬連の確認", "順不同", "券82を増額", want, "変更後 100 F$", fmt.Sprintf("的中時払戻 %d F$", 10*quote)} {
			if !strings.Contains(client.text, value) {
				t.Fatalf("確認表示 %s: %s", value, client.text)
			}
		}
		token := racingButton(t, &client.racingFakeDiscord)
		handle(racingClick("301", "", token))
		if finance.calls != 0 {
			t.Fatal("別人が購入")
		}
		reader.view.Tickets[1].ID, reader.view.Tickets[1].Stake, reader.view.Total = 83, 100, limit
		finance.receipt.Ticket = reader.view.Tickets[1]
		handle(racingClick("300", "", token))
		bet := finance.bet
		if finance.calls != 1 || bet.Kind != racing.TicketQuinella || !slices.Equal(bet.Selection, ids) ||
			bet.ExpectedTicketID != 82 || bet.ExpectedOddsTenths != quote || bet.ExpectedOddsVersion != model ||
			bet.ExpectedRuleVersion != rule || bet.Stake != 50 || !strings.Contains(client.text, "券83｜馬連 "+want) ||
			!strings.Contains(client.text, "券81｜馬単") {
			t.Fatalf("購入・改券: %+v %s", bet, client.text)
		}
		handle(racingClick("300", "", token))
		if finance.calls != 1 {
			t.Fatal("確認再使用")
		}
	}
}

func TestQuinellaLongNameStillShowsBothBibs(t *testing.T) {
	card := placeCardFixture(t, 8, false, true)
	card.Entries[0].Name = strings.Repeat("🐴", 100)
	if label := standardSelection(card, "quinella", []int{33, 40}); label != "1番－8番" {
		t.Fatalf("買い目が欠落: %s", label)
	}
}
