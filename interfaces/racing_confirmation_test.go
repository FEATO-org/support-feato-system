package interfaces

import (
	"strings"
	"testing"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

func TestRacingTicketCompletion(t *testing.T) {
	card := standardFixture().Card
	ticket := usecase.FinanceTicket{Kind: racing.TicketExacta, Selection: []int{25, 12}, Stake: 150, OddsTenths: 400}
	for _, tc := range []struct {
		p racingPrompt
		want string
	}{
		{racingPrompt{action: "standard:confirm-buy"}, "150 F$購入しました"},
		{racingPrompt{action: "standard:confirm-buy", ticket: 4, amount: 50}, "50 F$追加購入しました。（計150 F$）"},
		{racingPrompt{action: "standard:confirm-change", cursor: 100}, "100 → 150 F$に変更しました"},
		{racingPrompt{action: "standard:confirm-change"}, "150 F$に変更しました"},
		{racingPrompt{action: "standard:confirm-cancel"}, "150 F$を返還しました"},
	} {
		got := racingTicketCompletion(tc.p, ticket, card)
		if !strings.Contains(got, tc.want) || !strings.Contains(got, "馬単 4番 四号馬→3番 三号馬") {
			t.Fatalf("completion %q, expected %q", got, tc.want)
		}
		if tc.p.action != "standard:confirm-cancel" && !strings.Contains(got, "6000 F$") {
			t.Fatalf("missing payout: %s", got)
		}
	}
}

func TestRacingConfirmationReadFailureKeepsCommittedReceipt(t *testing.T) {
	view := standardFixture()
	reader := &standardFakeReader{view: view, readErr: usecase.ErrFinanceState}
	ticket := usecase.FinanceTicket{Kind: racing.TicketQuinella, Selection: []int{12, 25}, Stake: 150, OddsTenths: 250}
	finance := &standardFakeFinance{receipt: usecase.FinanceBetReceipt{Ticket: ticket}}
	a := NewRacingDiscord(reader, finance, "100")
	p := racingPrompt{actor: racingActor{"100", "200", "300"}, race: view.Card.ID, action: "standard:confirm-buy", kind: "quinella", selection: []int{12, 25}, amount: 50, ticket: 4}
	got, components, err := a.standardConfirm(t.Context(), p, "901")
	if err != nil || len(components) != 0 || !strings.Contains(got, "馬ID 12－25") ||
		!strings.Contains(got, "50 F$追加購入しました。（計150 F$）") || !strings.Contains(got, "/race tickets") {
		t.Fatalf("committed purchase: %q %v", got, err)
	}
	finance.cancelReceipt.Tickets = []usecase.FinanceTicket{{Stake: 70}, {Stake: 130}}
	p.action, p.tickets = "standard:confirm-all", []int64{4, 9}
	got, _, err = a.standardConfirm(t.Context(), p, "902")
	if err != nil || !strings.Contains(got, "2枚の馬券を取り消し、200 F$を返還しました") {
		t.Fatalf("cancel all receipt: %s %v", got, err)
	}
}

func TestRacingConfirmationFailureAndForeignClick(t *testing.T) {
	view := standardFixture()
	reader := &standardFakeReader{view: view}
	finance := &standardFakeFinance{err: usecase.ErrInsufficientFunds}
	a := NewRacingDiscord(reader, finance, "100")
	p := racingPrompt{actor: racingActor{"100", "200", "300"}, race: view.Card.ID, action: "standard:confirm-buy", kind: "quinella", selection: []int{12, 25}, amount: 50, odds: 250}
	buttons, err := a.prompt(a.now(), p, "確認して実行")
	if err != nil {
		t.Fatal(err)
	}
	id := buttons[0].(discordgo.ActionsRow).Components[0].(discordgo.Button).CustomID
	click := func(user, req string) *discordgo.InteractionCreate {
		i := racingClick(user, req, id)
		i.Message = &discordgo.Message{Flags: discordgo.MessageFlagsEphemeral}
		i.Data = discordgo.MessageComponentInteractionData{CustomID: id, ComponentType: discordgo.ButtonComponent}
		return i
	}
	foreign := new(standardEditorFakeClient)
	if _, err := a.Handle(t.Context(), foreign, click("301", "901")); err != nil || foreign.updates != 0 || finance.calls != 0 {
		t.Fatalf("foreign operation: %v %s", err, foreign.text)
	}
	client := new(standardEditorFakeClient)
	if _, err := a.Handle(t.Context(), client, click("300", "902")); err != nil || client.updates != 1 ||
		len(client.buttons) != 0 || !strings.Contains(client.text, "残高が足りません") ||
		!strings.Contains(client.text, "/race tickets") || finance.calls != 1 {
		t.Fatalf("failed operation: %v %s", err, client.text)
	}
}

func TestRacingLegacyConfirmationUpdatesPrivateMessage(t *testing.T) {
	card := racingRaceCard()
	finance := new(racingFakeFinance)
	a := NewRacingDiscord(&racingFakeReader{card: card}, finance, "100")
	p := racingPrompt{actor: racingActor{"100", "200", "300"}, race: card.ID, action: "buy", horse: 41, amount: 30, odds: 20}
	buttons, err := a.prompt(a.now(), p, "確認して実行")
	if err != nil {
		t.Fatal(err)
	}
	id := buttons[0].(discordgo.ActionsRow).Components[0].(discordgo.Button).CustomID
	i := racingClick("300", "901", id)
	i.Message = &discordgo.Message{Flags: discordgo.MessageFlagsEphemeral}
	i.Data = discordgo.MessageComponentInteractionData{CustomID: id, ComponentType: discordgo.ButtonComponent}
	client := new(standardEditorFakeClient)
	if _, err := a.Handle(t.Context(), client, i); err != nil || client.updates != 1 ||
		len(client.buttons) != 0 || !strings.Contains(client.text, "30 F$購入しました") || len(finance.bets) != 1 {
		t.Fatalf("legacy confirmation: %v %s", err, client.text)
	}
}
