package interfaces

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type standardFakeReader struct {
	*racingFakeReader
	view    usecase.RacingTicketManagement
	readErr error
}

func (r *standardFakeReader) TicketManagement(_ context.Context, user, race string) (usecase.RacingTicketManagement, error) {
	if r.readErr != nil {
		return usecase.RacingTicketManagement{}, r.readErr
	}
	if user != "300" || race != "" && race != r.view.Card.ID {
		return usecase.RacingTicketManagement{}, usecase.ErrInvalidBet
	}
	return r.view, nil
}
func standardFixture() usecase.RacingTicketManagement {
	card := racingRaceCard()
	card.Entries = append(card.Entries, usecase.PublicFinanceEntry{HorseID: 12, Number: 3, Name: "三号馬"}, usecase.PublicFinanceEntry{HorseID: 25, Number: 4, Name: "四号馬"})
	card.Standard = &racing.PublicStandardOdds{Multi: true, Rules: []racing.StandardRule{{Kind: racing.TicketWin, Version: "1", ModelVersion: "1"}, {Kind: racing.TicketPlace, Version: "1", ModelVersion: "pl-1", Places: 2}, {Kind: racing.TicketQuinella, Version: "1", ModelVersion: "pl-1"}, {Kind: racing.TicketExacta, Version: "1", ModelVersion: "pl-1"}}, Prices: []racing.StandardPrice{{Kind: racing.TicketQuinella, Selection: []int{12, 25}, Tenths: 250}, {Kind: racing.TicketExacta, Selection: []int{25, 12}, Tenths: 400}}}
	return usecase.RacingTicketManagement{Card: card, Account: usecase.FinanceAccount{}}
}
func TestStandardPreviewNormalizesAndBindsConfirmation(t *testing.T) {
	view := standardFixture()
	a := NewRacingDiscord(&standardFakeReader{view: view}, new(racingFakeFinance), "100")
	actor := racingActor{"100", "200", "300"}
	p := racingPrompt{actor: actor, race: view.Card.ID, alias: "buy", kind: "quinella", selection: []int{25, 12}}
	text, buttons, err := a.standardPreview(view, p, 50)
	if err != nil || !strings.Contains(text, "25.0倍") || !strings.Contains(text, "1250 F$") {
		t.Fatalf("preview %q: %v", text, err)
	}
	token := buttons[0].(discordgo.ActionsRow).Components[0].(discordgo.Button).CustomID
	if len(token) > 100 {
		t.Fatal("custom ID exceeds Discord limit")
	}
	if _, err = a.tokens.claim(token, racingActor{"100", "201", "300"}, "901", a.now()); err == nil {
		t.Fatal("foreign channel claimed token")
	}
	claimed, err := a.tokens.claim(token, actor, "902", a.now())
	if err != nil || fmt.Sprint(claimed.selection) != "[12 25]" || claimed.oddsVersion != "pl-1" || claimed.ruleVersion != "1" || claimed.odds != 250 {
		t.Fatalf("confirmation %+v %v", claimed, err)
	}
	if _, err = a.tokens.claim(token, actor, "903", a.now()); err == nil {
		t.Fatal("second interaction claimed token")
	}
	p.kind = "exacta"
	p.selection = []int{25, 12}
	text, _, err = a.standardPreview(view, p, 50)
	if err != nil || !strings.Contains(text, "四号馬→3番 三号馬") || !strings.Contains(text, "40.0倍") {
		t.Fatalf("exacta %q: %v", text, err)
	}
}
func TestStandardManagementPaginatesAndSuspendedAllowsOnlyCancellation(t *testing.T) {
	view := standardFixture()
	for i := int64(1); i <= 30; i++ {
		view.Tickets = append(view.Tickets, usecase.FinanceTicket{ID: i, Kind: racing.TicketWin, Selection: []int{41}, Stake: 10, OddsTenths: 20, Status: usecase.TicketOpen})
	}
	view.Total = 300
	reader := &standardFakeReader{view: view}
	a := NewRacingDiscord(reader, new(racingFakeFinance), "100")
	a.mode = func(context.Context) (usecase.RacingMode, error) { return usecase.RacingSuspended, nil }
	a.now = func() time.Time { return view.Card.Cutoff.Add(-time.Hour) }
	actor := racingActor{"100", "200", "300"}
	text, components, err := a.standardManagement(context.Background(), actor, view.Card.ID, 4)
	if err != nil || !strings.Contains(text, "4 / 4 ページ") || !strings.Contains(text, "券30") || strings.Contains(text, "券24") {
		t.Fatalf("page %q %v", text, err)
	}
	if len(components) != 2 {
		t.Fatalf("components %d", len(components))
	}
	menu := components[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if len(menu.Options) != 6 {
		t.Fatalf("last page options %d", len(menu.Options))
	}
	for _, button := range components[1].(discordgo.ActionsRow).Components {
		if button.(discordgo.Button).Label == "購入" {
			t.Fatal("purchase allowed during suspension")
		}
	}
	view.Card.State = usecase.BettingClosed
	reader.view = view
	_, components, err = a.standardManagement(context.Background(), actor, view.Card.ID, 1)
	if err != nil || len(components) != 1 {
		t.Fatalf("closed must offer navigation only: %v %v", components, err)
	}
}

type standardFakeFinance struct {
	racingFakeFinance
	bet           usecase.FinanceBet
	cancelled     []int64
	receipt       usecase.FinanceBetReceipt
	cancelReceipt usecase.FinanceCancelReceipt
	err           error
	calls         int
}

func (f *standardFakeFinance) PurchaseStandard(_ context.Context, bet usecase.FinanceBet) (usecase.FinanceBetReceipt, error) {
	f.bet = bet
	f.calls++
	if f.receipt.Ticket.Stake > 0 || f.err != nil {
		return f.receipt, f.err
	}
	return usecase.FinanceBetReceipt{Ticket: usecase.FinanceTicket{RaceID: bet.RaceID, Kind: bet.Kind, Selection: bet.Selection, Stake: bet.Stake, OddsTenths: bet.ExpectedOddsTenths, RuleVersion: bet.ExpectedRuleVersion}}, nil
}
func (f *standardFakeFinance) ChangeStandard(_ context.Context, bet usecase.FinanceBet) (usecase.FinanceBetReceipt, error) {
	f.bet = bet
	f.calls++
	if f.receipt.Ticket.Stake > 0 || f.err != nil {
		return f.receipt, f.err
	}
	return usecase.FinanceBetReceipt{Ticket: usecase.FinanceTicket{RaceID: bet.RaceID, Kind: bet.Kind, Selection: bet.Selection, Stake: bet.Stake, OddsTenths: bet.ExpectedOddsTenths, RuleVersion: bet.ExpectedRuleVersion}}, nil
}
func (f *standardFakeFinance) CancelStandard(_ context.Context, _, _, _ string, id int64) (usecase.FinanceBetReceipt, error) {
	f.cancelled = []int64{id}
	f.calls++
	return f.receipt, f.err
}
func (f *standardFakeFinance) CancelAll(_ context.Context, _, _, _ string, ids []int64) (usecase.FinanceCancelReceipt, error) {
	f.cancelled = append([]int64(nil), ids...)
	f.calls++
	return f.cancelReceipt, f.err
}

func TestStandardConfirmationCarriesQuoteAndCancelSet(t *testing.T) {
	view := standardFixture()
	view.Tickets = []usecase.FinanceTicket{{ID: 4, Kind: racing.TicketQuinella, Selection: []int{12, 25}, Stake: 30, OddsTenths: 250, Status: usecase.TicketOpen}, {ID: 9, Kind: racing.TicketWin, Selection: []int{41}, Stake: 20, OddsTenths: 20, Status: usecase.TicketOpen}}
	view.Total = 50
	reader := &standardFakeReader{view: view}
	finance := new(standardFakeFinance)
	a := NewRacingDiscord(reader, finance, "100")
	actor := racingActor{"100", "200", "300"}
	p := racingPrompt{actor: actor, race: view.Card.ID, kind: "quinella", selection: []int{25, 12}, alias: "buy"}
	text, buttons, err := a.standardPreview(view, p, 40)
	if err != nil || !strings.Contains(text, "変更後 70 F$") || !strings.Contains(text, "競走合計 90 / 300 F$") {
		t.Fatalf("preview %s %v", text, err)
	}
	token := buttons[0].(discordgo.ActionsRow).Components[0].(discordgo.Button).CustomID
	claimed, err := a.tokens.claim(token, actor, "901", a.now())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = a.standardConfirm(context.Background(), claimed, "901"); err != nil {
		t.Fatal(err)
	}
	if finance.bet.User != "300" || finance.bet.ExpectedTicketID != 4 || finance.bet.Stake != 40 || finance.bet.ExpectedOddsTenths != 250 || finance.bet.ExpectedOddsVersion != "pl-1" || fmt.Sprint(finance.bet.Selection) != "[12 25]" {
		t.Fatalf("bet %+v", finance.bet)
	}
	text, buttons, err = a.standardFlow(context.Background(), racingPrompt{actor: actor, race: view.Card.ID, action: "standard:all"}, "")
	if err != nil || !strings.Contains(text, "対象券ID 4, 9") || !strings.Contains(text, "50 F$") {
		t.Fatalf("cancel preview %s %v", text, err)
	}
	token = buttons[0].(discordgo.ActionsRow).Components[0].(discordgo.Button).CustomID
	claimed, err = a.tokens.claim(token, actor, "902", a.now())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = a.standardConfirm(context.Background(), claimed, "902"); err != nil || fmt.Sprint(finance.cancelled) != "[4 9]" {
		t.Fatalf("cancel %v %v", finance.cancelled, err)
	}
}

func TestStandardDiscordPurchaseFlow(t *testing.T) {
	view := standardFixture()
	reader := &standardFakeReader{racingFakeReader: &racingFakeReader{card: view.Card}, view: view}
	finance := new(standardFakeFinance)
	a := NewRacingDiscord(reader, finance, "100")
	a.now = func() time.Time { return view.Card.Cutoff.Add(-time.Hour) }
	client := new(standardEditorFakeClient)
	interact := func(i *discordgo.InteractionCreate) {
		t.Helper()
		ok, err := a.Handle(context.Background(), client, i)
		if !ok || err != nil || !client.private {
			t.Fatalf("interaction %t %v %s", ok, err, client.text)
		}
	}
	public := RacingPublicButtons(view.Card.ID)[0].(discordgo.ActionsRow).Components[2].(discordgo.Button).CustomID
	interact(racingClick("300", "901", public))
	click := func(action, interaction string) {
		t.Helper()
		i := racingClick("300", interaction, editorComponentID(t, client.buttons, action))
		i.Message = &discordgo.Message{Flags: discordgo.MessageFlagsEphemeral}
		interact(i)
	}
	selectValue := func(action, value, interaction string) {
		t.Helper()
		i := racingSelect(editorComponentID(t, client.buttons, action), value)
		i.ID = interaction
		i.Message = &discordgo.Message{Flags: discordgo.MessageFlagsEphemeral}
		interact(i)
	}
	click("kind-quinella", "902")
	selectValue("amount", "50", "903") // amount before horses
	selectValue("first", "4", "904")
	options := editorSelect(t, client.buttons, "second").Options
	if len(options) != 1 || options[0].Value != "3" || options[0].Description != "25.0倍" {
		t.Fatalf("pair prices: %+v", options)
	}
	selectValue("second", "3", "905")
	if !strings.Contains(client.text, "25.0倍") || !strings.Contains(client.text, "3番 三号馬－4番 四号馬") ||
		!strings.Contains(client.text, "1250 F$") || client.updates != 4 {
		t.Fatalf("editor %s, updates=%d", client.text, client.updates)
	}
	if finance.bet.Stake != 0 {
		t.Fatal("editor purchased without confirmation")
	}
	click("review", "906")
	if !strings.Contains(client.text, "の確認") {
		t.Fatalf("confirmation: %s", client.text)
	}
	confirm := racingButton(t, &client.racingFakeDiscord)
	i := racingClick("300", "907", confirm)
	i.Message = &discordgo.Message{Flags: discordgo.MessageFlagsEphemeral}
	i.Data = discordgo.MessageComponentInteractionData{CustomID: confirm, ComponentType: discordgo.ButtonComponent}
	interact(i)
	if finance.bet.RaceID != view.Card.ID || finance.bet.Kind != racing.TicketQuinella || fmt.Sprint(finance.bet.Selection) != "[12 25]" || finance.bet.Stake != 50 {
		t.Fatalf("confirmed bet %+v response %s", finance.bet, client.text)
	}
	if !strings.Contains(client.text, "50 F$購入しました") || client.updates != 6 {
		t.Fatalf("missing in-place completion %s (updates %d)", client.text, client.updates)
	}
	for _, row := range client.buttons {
		for _, component := range row.(discordgo.ActionsRow).Components {
			if b, ok := component.(discordgo.Button); ok && b.CustomID == confirm {
				t.Fatal("used confirmation button remained")
			}
		}
	}
	// A second interaction with the consumed token must not update the result.
	stale := new(standardEditorFakeClient)
	i.ID = "908"
	if _, err := a.Handle(context.Background(), stale, i); err != nil || stale.updates != 0 ||
		!strings.Contains(stale.text, "期限切れ") || finance.calls != 1 {
		t.Fatalf("repeated click: %v %s", err, stale.text)
	}
}

func TestCertifiedStandardManagementHundredTickets(t *testing.T) {
	view := standardFixture()
	view.Card.Standard.Limit = 1000
	view.Card.Standard.Unavailable = []racing.StandardUnavailable{{Kind: racing.TicketPlace, Reason: "field-size"}}
	for i := int64(1); i <= 100; i++ {
		view.Tickets = append(view.Tickets, usecase.FinanceTicket{
			ID: i, Kind: racing.TicketWin, Selection: []int{41}, Stake: 10, OddsTenths: 10, Status: usecase.TicketOpen,
		})
	}
	view.Total = 1000
	s := NewRacingDiscord(&standardFakeReader{view: view}, new(racingFakeFinance), "100")
	actor := racingActor{"100", "200", "300"}
	msg, components, err := s.standardManagement(context.Background(), actor, view.Card.ID, 13)
	if err != nil || !strings.Contains(msg, "13 / 13") || !strings.Contains(msg, "1,000 F$") || !strings.Contains(msg, "1.0倍（元返し") ||
		!strings.Contains(msg, "複勝は5頭以上") || !strings.Contains(msg, "券100") {
		t.Fatalf("last page: %q, %v", msg, err)
	}
	menu := components[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if len(menu.Options) != 4 || menu.Options[3].Value != "100" {
		t.Fatalf("last page: %#v", menu.Options)
	}
	_, confirmation, err := s.standardFlow(context.Background(), racingPrompt{actor: actor, action: "standard:all", race: view.Card.ID}, "")
	if err != nil {
		t.Fatal(err)
	}
	id := confirmation[0].(discordgo.ActionsRow).Components[0].(discordgo.Button).CustomID
	if len(id) > 100 {
		t.Fatalf("custom id: %s", id)
	}
	p, err := s.tokens.claim(id, actor, "991", s.now())
	if err != nil || len(p.tickets) != 100 || p.tickets[99] != 100 {
		t.Fatalf("confirmation set: %+v, %v", p.tickets, err)
	}
}

func TestCertifiedStandardPreviewAllowsOneThousandAndExplainsPlusOne(t *testing.T) {
	view := standardFixture()
	view.Card.Standard.Limit = 1000
	view.Card.Standard.Prices[0].Tenths = 11
	s := NewRacingDiscord(&standardFakeReader{view: view}, new(racingFakeFinance), "100")
	p := racingPrompt{actor: racingActor{"100", "200", "300"}, race: view.Card.ID, kind: "quinella", alias: "buy", selection: []int{12, 25}}
	msg, _, err := s.standardPreview(view, p, 1000)
	if err != nil || !strings.Contains(msg, "SFSプラス1") || !strings.Contains(msg, "1100 F$") {
		t.Fatalf("preview: %q %v", msg, err)
	}
	if _, _, err := s.standardPreview(view, p, 1010); err == nil {
		t.Fatal("preview accepted 1010 F$")
	}
	view.Card.Standard.Limit = 0
	if _, _, err := s.standardPreview(view, p, 310); err == nil {
		t.Fatal("old contract accepted 310 F$")
	}
}
