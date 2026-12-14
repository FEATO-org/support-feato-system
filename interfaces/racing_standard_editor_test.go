package interfaces

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type standardEditorFakeClient struct {
	racingFlowDiscord
	updates int
}

func (c *standardEditorFakeClient) AcknowledgeUpdate(_ context.Context, _ *discordgo.Interaction) error {
	c.private = true
	c.updates++
	return nil
}

func editorComponentID(t *testing.T, components []discordgo.MessageComponent, action string) string {
	t.Helper()
	for _, component := range components {
		for _, child := range component.(discordgo.ActionsRow).Components {
			var id string
			switch c := child.(type) {
			case discordgo.Button:
				id = c.CustomID
			case discordgo.SelectMenu:
				id = c.CustomID
			}
			if strings.HasSuffix(id, ":edit-"+action) {
				return id
			}
		}
	}
	t.Fatalf("editor control missing: %s", action)
	return ""
}

func editorSelect(t *testing.T, components []discordgo.MessageComponent, action string) discordgo.SelectMenu {
	t.Helper()
	id := editorComponentID(t, components, action)
	for _, row := range components {
		for _, child := range row.(discordgo.ActionsRow).Components {
			if menu, ok := child.(discordgo.SelectMenu); ok && menu.CustomID == id {
				return menu
			}
		}
	}
	t.Fatalf("select missing: %s", action)
	return discordgo.SelectMenu{}
}

func TestStandardEditorUsesFrozenPrices(t *testing.T) {
	view := standardFixture()
	card := view.Card
	card.Standard.Limit = 1000
	card.Entries[0].Name = strings.Repeat("長い名前", 40)
	card.Standard.Prices = append(card.Standard.Prices,
		racing.StandardPrice{Kind: racing.TicketWin, Selection: []int{41}, Tenths: 31},
		racing.StandardPrice{Kind: racing.TicketPlace, Selection: []int{41}, Tenths: 10},
		racing.StandardPrice{Kind: racing.TicketPlace, Selection: []int{67}, Tenths: 11})
	win := standardEditorHorseOptions(card, "win", 0, 41)
	if len(win) != 1 || win[0].Description != "3.1倍" || !win[0].Default {
		t.Fatalf("frozen win odds: %+v", win)
	}
	place := standardEditorHorseOptions(card, "place", 0, 0)
	if len(place) != 2 || !strings.Contains(place[0].Description, "元返し") ||
		!strings.Contains(place[1].Description, "SFSプラス1") {
		t.Fatalf("place prices: %+v", place)
	}
	exacta := standardEditorHorseOptions(card, "exacta", 25, 0)
	if len(exacta) != 1 || exacta[0].Value != "3" || exacta[0].Description != "40.0倍" ||
		len(standardEditorHorseOptions(card, "exacta", 12, 0)) != 0 {
		t.Fatalf("ordered pair prices: %+v", exacta)
	}
	card.Standard = nil
	old := standardEditorHorseOptions(card, "win", 0, 0)
	if len(old) != 2 || old[0].Description != "2.0倍" || old[1].Description != "6.5倍" {
		t.Fatalf("legacy prices: %+v", old)
	}
}

func TestStandardEditorGenerationAndModal(t *testing.T) {
	view := standardFixture()
	view.Card.Standard.Limit = 1000
	view.Card.Standard.Rules = []racing.StandardRule{{Kind: racing.TicketWin, Version: "2", ModelVersion: "safe-win-1"}}
	view.Card.Standard.Prices = []racing.StandardPrice{
		{Kind: racing.TicketWin, Selection: []int{41}, Tenths: 20},
		{Kind: racing.TicketWin, Selection: []int{67}, Tenths: 65},
	}
	reader := &standardFakeReader{racingFakeReader: &racingFakeReader{card: view.Card}, view: view}
	finance := new(standardFakeFinance)
	a := NewRacingDiscord(reader, finance, "100")
	now := view.Card.Cutoff.Add(-time.Hour)
	a.now = func() time.Time { return now }
	client := new(standardEditorFakeClient)
	handle := func(c *standardEditorFakeClient, i *discordgo.InteractionCreate) {
		t.Helper()
		ok, err := a.Handle(t.Context(), c, i)
		if !ok || err != nil {
			t.Fatalf("interaction %t %v %s", ok, err, c.text)
		}
	}
	// The command entry opens the single available kind directly.
	handle(client, racingCommand("300", "race", "bet"))
	first := editorSelect(t, client.buttons, "first")
	amount := editorSelect(t, client.buttons, "amount")
	if len(amount.Options) != 6 || len(client.buttons) != 3 {
		t.Fatalf("combined editor: %+v", client.buttons)
	}
	modal := editorComponentID(t, client.buttons, "modal")
	handle(client, racingClick("300", "910", modal))
	if client.modal == "" {
		t.Fatal("modal did not open")
	}
	// Cancelling the modal leaves the original generation usable.
	staleModal := client.modal
	i := racingSelect(first.CustomID, "2")
	i.ID = "911"
	i.Message = &discordgo.Message{Flags: discordgo.MessageFlagsEphemeral}
	handle(client, i)
	if client.updates != 1 {
		t.Fatalf("expected an in-place update: %d", client.updates)
	}
	// The other select from the old generation cannot update the live screen.
	stale := new(standardEditorFakeClient)
	i = racingSelect(amount.CustomID, "100")
	i.ID = "912"
	i.Message = &discordgo.Message{Flags: discordgo.MessageFlagsEphemeral}
	handle(stale, i)
	if stale.updates != 0 || !strings.Contains(stale.text, "期限切れ") {
		t.Fatalf("stale editor accepted: %s", stale.text)
	}
	submit := func(c *standardEditorFakeClient, id, request, value string) {
		t.Helper()
		i := racingCommand("300", "", "")
		i.Type = discordgo.InteractionModalSubmit
		i.ID = request
		i.Message = &discordgo.Message{Flags: discordgo.MessageFlagsEphemeral}
		i.Data = discordgo.ModalSubmitInteractionData{CustomID: id, Components: []discordgo.MessageComponent{
			&discordgo.ActionsRow{Components: []discordgo.MessageComponent{&discordgo.TextInput{CustomID: "stake", Value: value}}},
		}}
		handle(c, i)
	}
	submit(stale, staleModal, "913", "70")
	if stale.updates != 0 || !strings.Contains(stale.text, "期限切れ") {
		t.Fatalf("stale modal accepted: %s", stale.text)
	}
	modal = editorComponentID(t, client.buttons, "modal")
	handle(client, racingClick("300", "914", modal))
	submit(client, client.modal, "915", "71")
	if !strings.Contains(client.text, "入力内容を確認") || !editorSelect(t, client.buttons, "first").Options[1].Default {
		t.Fatalf("invalid amount lost selection: %s", client.text)
	}
	modal = editorComponentID(t, client.buttons, "modal")
	handle(client, racingClick("300", "916", modal))
	submit(client, client.modal, "917", "70")
	if !strings.Contains(client.text, "455 F$") || finance.bet.Stake != 0 {
		t.Fatalf("modal preview: %s", client.text)
	}
	review := editorComponentID(t, client.buttons, "review")
	foreign := new(standardEditorFakeClient)
	handle(foreign, racingClick("301", "918", review))
	if !strings.Contains(foreign.text, "本人") || foreign.updates != 0 {
		t.Fatalf("foreign editor accepted: %s", foreign.text)
	}
	i = racingClick("300", "919", review)
	i.Message = &discordgo.Message{Flags: discordgo.MessageFlagsEphemeral}
	handle(client, i)
	confirm := racingButton(t, &client.racingFakeDiscord)
	handle(client, racingClick("300", "920", confirm))
	if finance.bet.Stake != 70 || finance.bet.ExpectedOddsTenths != 65 {
		t.Fatalf("wrong final bet: %+v", finance.bet)
	}
}

func TestStandardEditorRejectsClosedRaceAndSuspendedMode(t *testing.T) {
	view := standardFixture()
	reader := &standardFakeReader{view: view}
	a := NewRacingDiscord(reader, new(standardFakeFinance), "100")
	p := racingPrompt{actor: racingActor{"100", "200", "300"}, race: view.Card.ID, kind: "quinella"}
	reader.view.Card.State = usecase.BettingClosed
	if _, _, err := a.advanceStandardEditor(t.Context(), p, "first", "4"); err != usecase.ErrBettingClosed {
		t.Fatalf("closed race: %v", err)
	}
	reader.view.Card.State = usecase.BettingOpen
	a.mode = func(_ context.Context) (usecase.RacingMode, error) { return usecase.RacingSuspended, nil }
	if _, _, err := a.advanceStandardEditor(t.Context(), p, "first", "4"); err != usecase.ErrFinanceState {
		t.Fatalf("suspended mode: %v", err)
	}
}
