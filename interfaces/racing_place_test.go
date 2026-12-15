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

func placeCardFixture(t *testing.T, n int, legacy, enabled bool) usecase.PublicRacingCard {
	t.Helper()
	card := racingRaceCard()
	card.Entries = nil
	odds := racing.OddsSnapshot{RaceID: card.ID, Version: racing.OddsVersion}
	for i := range n {
		id := 40 - i
		card.Entries = append(card.Entries, usecase.PublicFinanceEntry{HorseID: id, Number: i + 1, Name: fmt.Sprintf("試験馬%d", i+1), OddsTenths: 30})
		odds.Entries = append(odds.Entries, racing.OddsEntry{HorseID: id, Rating: float64(i * 2), Probability: 1 / float64(n), Tenths: 30})
	}
	sales := racing.StandardSales{MultiWin: true, Place: enabled}
	var err error
	if legacy {
		err = racing.FreezeStandardOdds(&odds, sales)
	} else {
		err = racing.FreezeCertifiedOdds(&odds, sales, "r4x1-b-v1")
	}
	if err != nil {
		t.Fatal(err)
	}
	card.Standard = odds.StandardPublic()
	return card
}

func TestRacingPlaceCardAndReminder(t *testing.T) {
	for _, tc := range []struct {
		n, places       int
		legacy, enabled bool
	}{
		{4, 2, true, true}, {4, 0, false, true}, {5, 2, false, true}, {6, 2, false, true},
		{7, 2, false, true}, {8, 3, false, true}, {8, 0, false, false},
	} {
		card := placeCardFixture(t, tc.n, tc.legacy, tc.enabled)
		slices.Reverse(card.Entries)
		store := &deliveryReminderStore{deliveryFakeStore: deliveryFakeStore{failCheckpoint: -1}, allowed: true}
		client := new(deliveryFakeClient)
		w := RacingDeliveryWorker{Store: store, Reader: &deliveryFakeReader{card: card}, Client: client, Channel: "123", Guild: "999", Messages: true}
		job := usecase.RacingDeliveryJob{Kind: "reminder", Subject: card.ID, Destination: "123"}
		if err := w.deliver(t.Context(), job); err != nil || client.content != racingReminderHeading+racingCard(card) {
			t.Fatalf("締切前案内: %v %s", err, client.content)
		}
		if tc.places == 0 {
			if strings.Contains(client.content, "複勝") || slices.Contains(standardEditorKinds(card), "place") {
				t.Fatalf("未発売の複勝を表示: %s", client.content)
			}
			continue
		}
		_, prices, found := strings.Cut(client.content, fmt.Sprintf("複勝（%d着以内）", tc.places))
		if !found || strings.Count(prices, "番 ") != tc.n {
			t.Fatalf("着順・全頭分の倍率: %s", client.content)
		}
		for _, entry := range slices.Backward(card.Entries) {
			odds, _, _ := standardPublicQuote(card, "place", []int{entry.HorseID})
			want := fmt.Sprintf("%d番 %s", entry.Number, racingOddsLabel(odds, !tc.legacy))
			_, prices, found = strings.Cut(prices, want)
			if !found {
				t.Fatalf("%s が馬番順にない: %s", want, client.content)
			}
		}
	}
}

func TestRacingPlaceCardOmitsIncompleteOrOverflow(t *testing.T) {
	card := placeCardFixture(t, 8, false, true)
	for i, price := range card.Standard.Prices {
		if price.Kind == racing.TicketPlace {
			card.Standard.Prices[i].Tenths = 10 + i%2
		}
	}
	full := racingCard(card)
	if !strings.Contains(full, "元返し") || !strings.Contains(full, "SFSプラス1") {
		t.Fatal(full)
	}
	// 締切前の見出しを付けるとちょうど1単位超える。補助文字は2単位。
	space := 1991 - len(utf16.Encode([]rune(racingReminderHeading+full)))
	card.Entries[0].Comment = strings.Repeat("🐴", (space-1)/2) + strings.Repeat("馬", (space-1)%2)
	if text := racingCard(card); !strings.Contains(text, "複勝") || len(utf16.Encode([]rune(racingReminderHeading+text))) != 1990 {
		t.Fatal("上限ちょうどなのに倍率欄を省略した")
	}
	card.Entries[0].Comment += "馬"
	if text := racingCard(card); strings.Contains(text, "複勝") || !strings.Contains(text, "8. 試験馬8") || limitRacingText(racingReminderHeading+text) != racingReminderHeading+text {
		t.Fatal("長文時に本文を切り詰めた")
	}
	card.Entries[0].Comment = ""
	card.Standard.Prices = card.Standard.Prices[:len(card.Standard.Prices)-1]
	if strings.Contains(racingCard(card), "複勝") {
		t.Fatal("一部の馬だけを発売対象に見せた")
	}
}

func TestLegacyPlaceRanksAndLimit(t *testing.T) {
	card := placeCardFixture(t, 4, true, true)
	view := usecase.RacingTicketManagement{Card: card}
	s := NewRacingDiscord(&standardFakeReader{view: view}, new(standardFakeFinance), "100")
	p := racingPrompt{actor: racingActor{"100", "200", "300"}, race: card.ID, alias: "buy", kind: "place"}
	msg, _, err := s.standardHorses(p, card)
	if err != nil || !strings.Contains(msg, "複勝（2着以内）") {
		t.Fatalf("旧選択画面の発売条件: %v %s", err, msg)
	}
	p.selection = []int{40}
	msg, _, err = s.standardPreview(view, p, 300)
	if err != nil || !strings.Contains(msg, "2着以内") || !strings.Contains(msg, "300 / 300 F$") {
		t.Fatalf("旧発売契約の確認: %v %s", err, msg)
	}
	if _, _, err := s.standardPreview(view, p, 310); err != usecase.ErrInvalidBet {
		t.Fatalf("旧上限を超える複勝: %v", err)
	}
	card.Standard.Rules[1].Places = 0
	if _, _, err := s.standardPreview(view, p, 100); err != usecase.ErrFinanceState {
		t.Fatalf("着順のない複勝の確認を許した: %v", err)
	}
}

func TestPlaceDiscordPurchase(t *testing.T) {
	for _, fromButton := range []bool{false, true} {
		card := placeCardFixture(t, 8, false, true)
		odds, model, version := standardPublicQuote(card, "place", []int{40})
		current := usecase.FinanceTicket{ID: 51, RaceID: card.ID, Kind: racing.TicketPlace, Selection: []int{40}, Stake: 50, OddsTenths: odds, OddsVersion: model, RuleVersion: version, Status: usecase.TicketOpen}
		view := usecase.RacingTicketManagement{Card: card, Total: 150, Tickets: []usecase.FinanceTicket{
			{ID: 45, Kind: racing.TicketWin, Selection: []int{40}, Stake: 100, OddsTenths: 30, Status: usecase.TicketOpen}, current,
		}}
		reader := &standardFakeReader{racingFakeReader: &racingFakeReader{card: card}, view: view}
		finance := new(standardFakeFinance)
		a := NewRacingDiscord(reader, finance, "100")
		a.now = func() time.Time { return card.Cutoff.Add(-time.Hour) }
		client := new(standardEditorFakeClient)
		id := 900
		handle := func(i *discordgo.InteractionCreate) {
			t.Helper()
			id++
			i.ID = strconv.Itoa(id)
			if ok, err := a.Handle(t.Context(), client, i); !ok || err != nil || !client.private {
				t.Fatalf("本人操作: %v %v %s", ok, err, client.text)
			}
		}
		handle(racingCommand("300", "race", "next"))
		if client.text != racingCard(card) || !strings.Contains(client.text, "複勝（3着以内）") {
			t.Fatalf("次競走の複勝案内: %s", client.text)
		}
		if fromButton {
			var buy string
			for _, row := range RacingPublicButtons(card.ID) {
				for _, component := range row.(discordgo.ActionsRow).Components {
					if b, ok := component.(discordgo.Button); ok && b.Label == "馬券購入・変更・取消" {
						buy = b.CustomID
					}
				}
			}
			if buy == "" {
				t.Fatal("購入ボタンが見つかりません")
			}
			handle(racingClick("300", "", buy))
		} else {
			handle(racingCommand("300", "race", "bet"))
		}
		handle(racingClick("300", "", editorComponentID(t, client.buttons, "kind-place")))
		options := editorSelect(t, client.buttons, "first").Options
		if len(options) != 8 || options[0].Description != racingOddsLabel(odds, true) || !strings.Contains(client.text, "3着以内") {
			t.Fatalf("複勝の発売条件: %s %+v", client.text, options)
		}
		handle(racingSelect(editorComponentID(t, client.buttons, "first"), "1"))
		handle(racingSelect(editorComponentID(t, client.buttons, "amount"), "500"))
		handle(racingClick("300", "", editorComponentID(t, client.buttons, "review")))
		for _, want := range []string{"複勝の確認", "3着以内", "変更後 550 F$", "競走合計 650 / 1,000 F$", fmt.Sprintf("的中時払戻 %d F$", 55*odds)} {
			if !strings.Contains(client.text, want) || finance.calls != 0 {
				t.Fatalf("購入前の確認 %s: %s", want, client.text)
			}
		}
		current.ID, current.Stake = 52, 550
		finance.receipt.Ticket = current
		reader.view.Tickets[1], reader.view.Total = current, 650
		handle(racingClick("300", "", racingButton(t, &client.racingFakeDiscord)))
		b := finance.bet
		if finance.calls != 1 || b.Kind != racing.TicketPlace || b.ExpectedTicketID != 51 || b.Stake != 500 || b.ExpectedOddsTenths != odds ||
			b.ExpectedOddsVersion != model || b.ExpectedRuleVersion != version || !slices.Equal(b.Selection, []int{40}) ||
			!strings.Contains(client.text, "500 F$追加購入") || !strings.Contains(client.text, "券52｜複勝") {
			t.Fatalf("異なる券種/倍率の確定: %+v %s", b, client.text)
		}
	}
}
