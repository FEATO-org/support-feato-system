package interfaces

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

func TestExactaDiscordOrders(t *testing.T) {
	for _, n := range []int{4, 6, 8} {
		for _, legacy := range []bool{false, true} {
			card := placeCardFixture(t, n, legacy, true)
			o := racing.OddsSnapshot{Version: racing.OddsVersion, RaceID: card.ID}
			for i, e := range card.Entries {
				o.Entries = append(o.Entries, racing.OddsEntry{HorseID: e.HorseID, Rating: float64(i * 2), Probability: 1 / float64(n), Tenths: e.OddsTenths})
			}
			sales := racing.StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true}
			var err error
			if legacy {
				err = racing.FreezeStandardOdds(&o, sales)
			} else {
				err = racing.FreezeCertifiedOdds(&o, sales, "r4x1-b-v1")
			}
			if err != nil {
				t.Fatal(err)
			}
			card.Standard = o.StandardPublic()
			if strings.Contains(racingCard(card), "→1番") {
				t.Fatal("公開投稿に買い目を列挙")
			}
			// 馬番1→nは内部IDが降順。逆順の馬単と同じ2頭の馬連は既に購入済み。
			ids := []int{card.Entries[0].HorseID, card.Entries[n-1].HorseID}
			reverse := []int{ids[1], ids[0]}
			odds, model, version := standardPublicQuote(card, "exacta", ids)
			other, _, _ := standardPublicQuote(card, "exacta", reverse)
			pair, _, _ := standardPublicQuote(card, "quinella", reverse)
			if odds == other || pair == 0 {
				t.Fatal("順序で倍率が異なる試験が必要")
			}
			view := usecase.RacingTicketManagement{Card: card, Total: card.PurchaseLimit() - 50, Tickets: []usecase.FinanceTicket{
				{ID: 12, Kind: racing.TicketExacta, Selection: reverse, Stake: 50, OddsTenths: other, Status: usecase.TicketOpen},
				{ID: 13, Kind: racing.TicketQuinella, Selection: reverse, Stake: card.PurchaseLimit() - 100, OddsTenths: pair, Status: usecase.TicketOpen},
			}}
			reader := &standardFakeReader{racingFakeReader: &racingFakeReader{card: card}, view: view}
			finance := new(standardFakeFinance)
			discord := NewRacingDiscord(reader, finance, "100")
			discord.now = func() time.Time { return card.Cutoff.Add(-time.Hour) }
			client := new(standardEditorFakeClient)
			serial := 87000
			handle := func(i *discordgo.InteractionCreate) {
				t.Helper()
				serial++
				i.ID = strconv.Itoa(serial)
				if ok, err := discord.Handle(t.Context(), client, i); !ok || err != nil || !client.private || len(client.buttons) > 5 || limitRacingText(client.text) != client.text {
					t.Fatalf("Discord操作: %v %v %s", ok, err, client.text)
				}
			}
			ctrl := func(action string) string { return editorComponentID(t, client.buttons, action) }
			handle(racingCommand("300", "race", "bet"))
			handle(racingClick("300", "", ctrl("kind-exacta")))
			first := editorSelect(t, client.buttons, "first")
			if len(first.Options) != n || first.Options[0].Description != "" || first.Placeholder != "1着馬" {
				t.Fatal("1着候補")
			}
			handle(racingSelect(first.CustomID, strconv.Itoa(n)))
			handle(racingSelect(ctrl("second"), "1"))
			handle(racingSelect(ctrl("amount"), "50"))
			// 1着を変更したら2着の選択・倍率を消す。金額はそのまま。
			handle(racingSelect(ctrl("first"), "1"))
			second := editorSelect(t, client.buttons, "second")
			if len(second.Options) != n-1 || strings.Contains(client.text, "買い目：") || !strings.Contains(client.text, "1着：1番 試験馬1") {
				t.Fatal(client.text)
			}
			for _, opt := range second.Options {
				if opt.Value == "1" || opt.Default || opt.Description == "" || opt.Value == strconv.Itoa(n) && opt.Description != racingOddsLabel(odds, !legacy) {
					t.Fatalf("2着候補: %+v", opt)
				}
			}
			handle(racingSelect(ctrl("second"), "1"))
			if !strings.Contains(client.text, "入力内容を確認") {
				t.Fatal("同一馬を受理")
			}
			handle(racingSelect(ctrl("second"), strconv.Itoa(n)))
			handle(racingClick("300", "", ctrl("review")))
			for _, want := range []string{"馬単の確認", "1着→2着", fmt.Sprintf("1番 試験馬1→%d番 試験馬%d", n, n), "既存 0 F$", "変更後 50 F$", racingOddsLabel(odds, !legacy), fmt.Sprintf("的中時払戻 %d F$", 5*odds)} {
				if !strings.Contains(client.text, want) {
					t.Fatalf("%s: %s", want, client.text)
				}
			}
			handle(racingClick("300", "", racingButton(t, &client.racingFakeDiscord)))
			b := finance.bet
			if finance.calls != 1 || b.Kind != racing.TicketExacta || b.ExpectedTicketID != 0 || !slices.Equal(b.Selection, ids) || b.ExpectedOddsTenths != odds || b.ExpectedOddsVersion != model || b.ExpectedRuleVersion != version || b.Stake != 50 {
				t.Fatalf("逆順や馬連へ改券: %+v", b)
			}
			card.Entries[n-1].Name = strings.Repeat("🐴", 100)
			if got := standardSelection(card, "exacta", reverse); got != fmt.Sprintf("%d番→1番", n) {
				t.Fatalf("長名: %s", got)
			}
		}
	}
}
