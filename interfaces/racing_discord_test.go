package interfaces

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type racingFakeReader struct {
	racingDiscordReader
	lastUser string
	readErr  error
	card     usecase.PublicRacingCard
}

func (r *racingFakeReader) Next(context.Context) (usecase.PublicRacingCard, error) {
	return r.card, r.readErr
}
func (r *racingFakeReader) Card(context.Context, string) (usecase.PublicRacingCard, error) {
	return r.card, r.readErr
}
func (r *racingFakeReader) BetPreview(_ context.Context, user, action string, number int, stake int64) (usecase.RacingBetPreview, error) {
	r.lastUser = user
	if number != 1 || stake != 30 || action != "buy" {
		return usecase.RacingBetPreview{}, usecase.ErrInvalidBet
	}
	return usecase.RacingBetPreview{Card: r.card, Entry: r.card.Entries[0], Stake: stake, Payout: 60}, nil
}

type racingFakeFinance struct {
	racingDiscordFinance
	mu     sync.Mutex
	bets   []usecase.FinanceBet
	leaves int
}

func (f *racingFakeFinance) Purchase(_ context.Context, b usecase.FinanceBet) (usecase.FinanceBetReceipt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bets = append(f.bets, b)
	return usecase.FinanceBetReceipt{Ticket: usecase.FinanceTicket{RaceID: b.RaceID, HorseID: b.HorseID, Stake: b.Stake, OddsTenths: 20}}, nil
}
func (f *racingFakeFinance) Leave(_ context.Context, user, req string) error {
	f.leaves++
	return nil
}

type racingFakeDiscord struct {
	private    bool
	text       string
	buttons    []discordgo.MessageComponent
	registered map[string]*discordgo.ApplicationCommand
}

func (c *racingFakeDiscord) Acknowledge(_ context.Context, _ *discordgo.Interaction, private bool) error {
	c.private = private
	return nil
}
func (c *racingFakeDiscord) Edit(_ context.Context, _ *discordgo.Interaction, msg string, buttons []discordgo.MessageComponent) error {
	c.text, c.buttons = msg, buttons
	return nil
}
func (c *racingFakeDiscord) RegisterRacingCommand(_ context.Context, guild string, command *discordgo.ApplicationCommand) error {
	if guild != "100" {
		return errors.New("bad guild")
	}
	if c.registered == nil {
		c.registered = map[string]*discordgo.ApplicationCommand{}
	}
	c.registered[command.Name] = command
	return nil
}

func racingCommand(user, root, sub string, options ...*discordgo.ApplicationCommandInteractionDataOption) *discordgo.InteractionCreate {
	return &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{
		ID: "903", GuildID: "100", ChannelID: "200", Member: &discordgo.Member{User: &discordgo.User{ID: user}},
		Type: discordgo.InteractionApplicationCommand, Data: discordgo.ApplicationCommandInteractionData{Name: root,
			Options: []*discordgo.ApplicationCommandInteractionDataOption{{Name: sub, Type: discordgo.ApplicationCommandOptionSubCommand, Options: options}}},
	}}
}

func racingClick(user, id, custom string) *discordgo.InteractionCreate {
	i := racingCommand(user, "", "")
	i.Type = discordgo.InteractionMessageComponent
	i.ID = id
	i.Data = discordgo.MessageComponentInteractionData{CustomID: custom}
	return i
}

func racingRaceCard() usecase.PublicRacingCard {
	at := time.Date(2027, 1, 4, 3, 30, 0, 0, time.UTC)
	return usecase.PublicRacingCard{PublicFinanceRace: usecase.PublicFinanceRace{ID: "2027-01-04/01", Name: "試験競走", State: usecase.BettingOpen,
		Scheduled: at, Cutoff: at.Add(-5 * time.Minute), Entries: []usecase.PublicFinanceEntry{{HorseID: 41, Number: 1, Name: "一号馬", OddsTenths: 20}, {HorseID: 67, Number: 2, Name: "二号馬", OddsTenths: 65}}}}
}

func racingButton(t *testing.T, c *racingFakeDiscord) string {
	t.Helper()
	if len(c.buttons) != 1 {
		t.Fatalf("missing button: %s", c.text)
	}
	row := c.buttons[0].(discordgo.ActionsRow)
	return row.Components[0].(discordgo.Button).CustomID
}

func TestRacingDiscordScopeAndConfirmation(t *testing.T) {
	ctx := t.Context()
	card := racingRaceCard()
	read := &racingFakeReader{card: card}
	finance := new(racingFakeFinance)
	a := NewRacingDiscord(read, finance, "100")
	initial := card.Cutoff.Add(-time.Hour)
	a.now = func() time.Time { return initial }
	c := new(racingFakeDiscord)
	commands := RacingDiscordCommands()
	if len(commands) != 2 || commands[0].Name != "race" || commands[1].Name != "fgb" {
		t.Fatal("unexpected public command definitions")
	}
	// サブコマンド追加時にも、既存の操作が欠落していないことを名前で確かめる。
	for index, required := range [][]string{
		{"next", "course", "schedule", "bet", "tickets", "notifications", "horse", "trainer", "result", "ranking"},
		{"join", "leave", "balance", "history", "ranking", "report"},
	} {
		for _, name := range required {
			if !slices.ContainsFunc(commands[index].Options, func(o *discordgo.ApplicationCommandOption) bool {
				return o != nil && o.Name == name && o.Type == discordgo.ApplicationCommandOptionSubCommand
			}) {
				t.Fatalf("missing /%s %s", commands[index].Name, name)
			}
		}
	}
	call := racingCommand("300", "race", "bet",
		&discordgo.ApplicationCommandInteractionDataOption{Name: "action", Type: discordgo.ApplicationCommandOptionString, Value: "buy"},
		&discordgo.ApplicationCommandInteractionDataOption{Name: "number", Type: discordgo.ApplicationCommandOptionInteger, Value: float64(1)},
		&discordgo.ApplicationCommandInteractionDataOption{Name: "stake", Type: discordgo.ApplicationCommandOptionInteger, Value: float64(30)})
	handle := func(c *racingFakeDiscord, i *discordgo.InteractionCreate) {
		t.Helper()
		if ok, err := a.Handle(ctx, c, i); !ok || err != nil {
			t.Fatalf("interaction %t %v", ok, err)
		}
	}
	handle(c, call)
	if !c.private || read.lastUser != "300" || len(finance.bets) != 0 || !strings.Contains(c.text, "60 F$") {
		t.Fatalf("unsafe preview %s", c.text)
	}
	token := racingButton(t, c)
	if len(token) > 100 {
		t.Fatal("component ID too long")
	}
	handle(c, racingClick("301", "904", token))
	if !c.private || len(finance.bets) != 0 {
		t.Fatal("foreign actor accepted")
	}
	foreign := racingClick("300", "905", token)
	foreign.ChannelID = "201"
	handle(c, foreign)
	if len(finance.bets) != 0 {
		t.Fatal("foreign channel accepted")
	}
	var group sync.WaitGroup
	for _, id := range []string{"906", "907"} {
		group.Go(func() {
			_, _ = a.Handle(ctx, new(racingFakeDiscord), racingClick("300", id, token))
		})
	}
	group.Wait()
	if len(finance.bets) != 1 {
		t.Fatalf("competing requests committed: %d", len(finance.bets))
	}
	b := finance.bets[0]
	if b.User != "300" || b.HorseID != 41 || b.RaceID != card.ID || b.ExpectedOddsTenths != 20 {
		t.Fatalf("incorrect confirmation %+v", b)
	}
	handle(c, racingClick("300", b.Interaction, token))
	if len(finance.bets) != 2 || !reflect.DeepEqual(finance.bets[1], b) {
		t.Fatal("same request must use same persistent transaction key")
	}
	handle(c, call)
	expiry := racingButton(t, c)
	initial = initial.Add(2 * time.Minute)
	handle(c, racingClick("300", "908", expiry))
	if len(finance.bets) != 2 || !strings.Contains(c.text, "期限切れ") {
		t.Fatal("expired confirmation committed")
	}
	otherChannel := racingCommand("300", "race", "next")
	otherChannel.ChannelID = "201"
	handle(c, otherChannel)
	if !c.private || strings.Contains(c.text, "Probability") || !strings.Contains(c.text, "2.0倍") {
		t.Fatalf("incorrect private card %s", c.text)
	}
	if len(racingMentions().Parse) != 0 {
		t.Fatal("mentions allowed")
	}
	long := limitRacingText(strings.Repeat("🏇", 1500))
	if len(utf16.Encode([]rune(long))) > 2000 || strings.ContainsRune(long, '�') {
		t.Fatal("invalid Discord truncation")
	}
	read.readErr = errors.New("database leaked user id 300")
	handle(c, racingCommand("300", "race", "next"))
	if strings.Contains(c.text, "300") || !strings.Contains(c.text, "取得できません") {
		t.Fatal("private error exposed")
	}
}

func TestRacingDiscordLeaveSurvivesRoleFailure(t *testing.T) {
	f := new(racingFakeFinance)
	a := NewRacingDiscord(&racingFakeReader{}, f, "100")
	a.RoleSync = func(context.Context, string, string) error { return ErrRacingRolePermission }
	c := new(racingFakeDiscord)
	_, err := a.Handle(t.Context(), c, racingCommand("300", "fgb", "leave"))
	if err != nil {
		t.Fatal(err)
	}
	button := racingButton(t, c)
	_, err = a.Handle(t.Context(), c, racingClick("300", "910", button))
	if err != nil || !c.private || f.leaves != 1 || !strings.Contains(c.text, "離脱は完了") {
		t.Fatalf("leave state: %s %v", c.text, err)
	}
}

type racingFakeNarration struct {
	sends, edits int
	output       []string
	fail         error
}

func (n *racingFakeNarration) SendRacingMessage(_ context.Context, channel, msg string) (string, error) {
	n.sends++
	n.output = append(n.output, msg)
	return "500", nil
}
func (n *racingFakeNarration) EditRacingMessage(_ context.Context, channel, id, msg string) error {
	n.edits++
	if n.fail != nil {
		err := n.fail
		n.fail = nil
		return err
	}
	n.output = append(n.output, msg)
	return nil
}

func TestRacingNarrationSingleMessage(t *testing.T) {
	ctx := t.Context()
	card := racingRaceCard()
	card.State = usecase.ResultConfirmed
	card.Result = &racing.PublicEngineResult{Events: []racing.PublicEngineEvent{{Phase: "start", Type: "start_delay", HorseID: 41}, {Phase: "straight", Type: "fade", HorseID: 67}},
		Finish: []racing.EngineFinish{{HorseID: 41, Number: 1, Rank: 1}, {HorseID: 67, Number: 2, Rank: 2, GapDisplay: "クビ"}}}
	for _, tc := range []struct {
		name, grade string
		wait        time.Duration
	}{{"normal", "", 20 * time.Second}, {"graded", "G1", 45 * time.Second}} {
		t.Run(tc.name, func(t *testing.T) {
			copy := card
			copy.Grade = tc.grade
			fake := &racingFakeNarration{fail: &racingRateLimit{delay: time.Second}}
			var waited time.Duration
			checks := 0
			n := RacingNarrator{Reader: &racingFakeReader{card: copy}, Client: fake, Channel: "200", Normal: 20 * time.Second, Graded: 45 * time.Second,
				Wait: func(_ context.Context, d time.Duration) error { waited += d; return nil }, BeforeSend: func(context.Context) error { checks++; return nil }}
			progress, err := n.Narrate(ctx, copy.ID, RacingNarrationProgress{})
			if err != nil || !progress.Complete || fake.sends != 1 || fake.edits != 6 || waited != tc.wait+time.Second || checks != 7 {
				t.Fatalf("progress %+v, edits %d wait %s err %v", progress, fake.edits, waited, err)
			}
			if !strings.Contains(fake.output[0], "一号馬") || !strings.Contains(fake.output[3], "二号馬") ||
				!strings.Contains(fake.output[5], "2着　2番 二号馬　クビ") || !strings.Contains(fake.output[5], fake.output[0]) {
				t.Fatal(fake.output)
			}
			again, err := n.Narrate(ctx, copy.ID, RacingNarrationProgress{})
			if err != nil || again != progress || fake.sends != 1 {
				t.Fatal("duplicated published message")
			}
		})
	}
	fake := &racingFakeNarration{fail: ErrRacingNarrationMissing}
	n := RacingNarrator{Reader: &racingFakeReader{card: card}, Client: fake, Channel: "200", Wait: func(context.Context, time.Duration) error { return nil }}
	p, err := n.Narrate(ctx, card.ID, RacingNarrationProgress{})
	if !errors.Is(err, ErrRacingNarrationMissing) || p.MessageID != "500" || p.NextStage != 1 || fake.sends != 1 {
		t.Fatalf("failed resume %+v %v", p, err)
	}
}

func TestRacingNarratorCheckpointAndCancel(t *testing.T) {
	ctx := t.Context()
	card := racingRaceCard()
	card.State, card.Cancelled = usecase.Refunded, true
	fake := new(racingFakeNarration)
	var checkpoints []RacingNarrationProgress
	n := RacingNarrator{Reader: &racingFakeReader{card: card}, Client: fake, Channel: "200",
		Checkpoint: func(_ context.Context, p RacingNarrationProgress) error {
			checkpoints = append(checkpoints, p)
			return nil
		}}
	p, err := n.Narrate(ctx, card.ID, RacingNarrationProgress{})
	if err != nil || len(checkpoints) != 2 || !checkpoints[0].SendUncertain ||
		!p.Complete || p != checkpoints[1] || fake.sends != 1 || fake.edits != 0 ||
		!strings.Contains(fake.output[0], "中止") {
		t.Fatalf("cancel or checkpoint state %+v %v, checkpoints %+v", p, err, checkpoints)
	}
	pending := checkpoints[0]
	n2 := RacingNarrator{Reader: &racingFakeReader{card: card}, Client: fake, Channel: "200"}
	_, err = n2.Narrate(ctx, card.ID, pending)
	if !errors.Is(err, ErrRacingNarrationUncertain) || fake.sends != 1 {
		t.Fatal("an interrupted send generated a duplicate")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = n2.Narrate(cancelled, card.ID, RacingNarrationProgress{})
	if !errors.Is(err, context.Canceled) || fake.sends != 1 {
		t.Fatal("cancelled context sent")
	}
}

func TestRacingPublicButtonsAreBoundToRaceAndPrivate(t *testing.T) {
	card := racingRaceCard()
	buttons := RacingPublicButtons(card.ID)
	if len(buttons) != 1 {
		t.Fatalf("missing buttons for %q", card.ID)
	}
	row := buttons[0].(discordgo.ActionsRow)
	if len(row.Components) != 4 {
		t.Fatal("missing entry points")
	}
	a := NewRacingDiscord(&racingFakeReader{card: card}, new(racingFakeFinance), "100")
	client := new(racingFakeDiscord)
	click := racingClick("300", "900", row.Components[0].(discordgo.Button).CustomID)
	click.ChannelID = "201"
	ok, err := a.Handle(t.Context(), client, click)
	if !ok || err != nil || !client.private || !strings.Contains(client.text, card.ID) {
		t.Fatalf("public click: %t %v %q", ok, err, client.text)
	}
	if RacingPublicButtons("not-a-race") != nil {
		t.Fatal("invalid race accepted")
	}
}

func TestRacingEveryCommandAndErrorIsPrivate(t *testing.T) {
	a := NewRacingDiscord(&racingFakeReader{card: racingRaceCard()}, new(racingFakeFinance), "100")
	for _, root := range RacingDiscordCommands() {
		for _, sub := range root.Options {
			t.Run(root.Name+"/"+sub.Name, func(t *testing.T) {
				c := new(racingFakeDiscord)
				call := racingCommand("300", root.Name, sub.Name)
				call.ChannelID = "201"
				call.GuildID = "101"
				ok, err := a.Handle(t.Context(), c, call)
				if !ok || err != nil || !c.private {
					t.Fatalf("response was not private: %t %v", ok, err)
				}
			})
		}
	}
}

type racingFlowReader struct{ *racingFakeReader }

func (r *racingFlowReader) BetPreview(_ context.Context, user, action string, number int, stake int64) (usecase.RacingBetPreview, error) {
	r.lastUser = user
	if action == "cancel" {
		number, stake = 1, 30
	}
	if number != 1 || stake < 10 || stake > 300 || stake%10 != 0 {
		return usecase.RacingBetPreview{}, usecase.ErrInvalidBet
	}
	ticket := int64(0)
	if action != "buy" {
		ticket = 42
	}
	return usecase.RacingBetPreview{Card: r.card, Entry: r.card.Entries[0], Stake: stake, Payout: stake * 2, TicketID: ticket}, nil
}

type racingFlowFinance struct {
	racingFakeFinance
	cancelled int64
	changed   []usecase.FinanceBet
}

func (f *racingFlowFinance) Change(_ context.Context, b usecase.FinanceBet) (usecase.FinanceBetReceipt, error) {
	f.changed = append(f.changed, b)
	return usecase.FinanceBetReceipt{Ticket: usecase.FinanceTicket{RaceID: b.RaceID}}, nil
}
func (f *racingFlowFinance) CancelConfirmedTicket(_ context.Context, race, user, id string, ticket int64) (usecase.FinanceBetReceipt, error) {
	f.cancelled = ticket
	return usecase.FinanceBetReceipt{}, nil
}

type racingFlowDiscord struct {
	racingFakeDiscord
	modal string
}

func (c *racingFlowDiscord) OpenRacingStakeModal(_ context.Context, _ *discordgo.Interaction, id string) error {
	c.modal = id
	return nil
}
func racingSelect(id, value string) *discordgo.InteractionCreate {
	i := racingClick("300", "904", id)
	i.Data = discordgo.MessageComponentInteractionData{CustomID: id, ComponentType: discordgo.SelectMenuComponent, Values: []string{value}}
	return i
}
func flowSelectID(t *testing.T, c *racingFlowDiscord) string {
	t.Helper()
	if len(c.buttons) == 0 {
		t.Fatal("missing select")
	}
	row := c.buttons[0].(discordgo.ActionsRow)
	return row.Components[0].(discordgo.SelectMenu).CustomID
}
func TestRacingPublicPurchaseFlow(t *testing.T) {
	for _, action := range []string{"buy", "change", "cancel"} {
		t.Run(action, func(t *testing.T) {
			r := &racingFlowReader{&racingFakeReader{card: racingRaceCard()}}
			f := new(racingFlowFinance)
			a := NewRacingDiscord(r, f, "100")
			c := new(racingFlowDiscord)
			handle := func(i *discordgo.InteractionCreate) {
				t.Helper()
				ok, err := a.Handle(t.Context(), c, i)
				if !ok || err != nil {
					t.Fatalf("handle %t %v", ok, err)
				}
			}
			public := RacingPublicButtons(r.card.ID)[0].(discordgo.ActionsRow).Components[2].(discordgo.Button).CustomID
			handle(racingClick("300", "901", public))
			if !c.private {
				t.Fatal("public interaction response")
			}
			handle(racingSelect(flowSelectID(t, c), action))
			if action != "cancel" {
				horse := racingSelect(flowSelectID(t, c), "1")
				horse.ID = "905"
				handle(horse)
				stake := racingSelect(flowSelectID(t, c), "50")
				stake.ID = "906"
				handle(stake)
				if !strings.Contains(c.text, "100 F$") {
					t.Fatalf("payout missing: %s", c.text)
				}
			}
			token := racingButton(t, &c.racingFakeDiscord)
			handle(racingClick("300", "907", token))
			switch action {
			case "buy":
				if len(f.bets) != 1 || f.bets[0].RaceID != r.card.ID || f.bets[0].ExpectedOddsTenths != 20 {
					t.Fatal("bad purchase")
				}
			case "change":
				if len(f.changed) != 1 || f.changed[0].ExpectedTicketID != 42 {
					t.Fatal("bad change")
				}
			case "cancel":
				if f.cancelled != 42 {
					t.Fatal("bad cancel")
				}
			}
		})
	}
}

func TestRacingPublicFlowModalAndStaleRace(t *testing.T) {
	r := &racingFlowReader{&racingFakeReader{card: racingRaceCard()}}
	f := new(racingFlowFinance)
	a := NewRacingDiscord(r, f, "100")
	c := new(racingFlowDiscord)
	handle := func(i *discordgo.InteractionCreate) {
		t.Helper()
		ok, err := a.Handle(t.Context(), c, i)
		if !ok || err != nil {
			t.Fatalf("handle %t %v", ok, err)
		}
	}
	public := RacingPublicButtons(r.card.ID)[0].(discordgo.ActionsRow).Components[2].(discordgo.Button).CustomID
	handle(racingClick("300", "901", public))
	handle(racingSelect(flowSelectID(t, c), "buy"))
	horse := racingSelect(flowSelectID(t, c), "1")
	horse.ID = "905"
	handle(horse)
	button := c.buttons[1].(discordgo.ActionsRow).Components[0].(discordgo.Button)
	handle(racingClick("300", "906", button.CustomID))
	if c.modal == "" {
		t.Fatal("modal not opened")
	}
	submit := racingCommand("300", "", "")
	submit.Type = discordgo.InteractionModalSubmit
	submit.ID = "907"
	submit.Data = discordgo.ModalSubmitInteractionData{CustomID: c.modal, Components: []discordgo.MessageComponent{&discordgo.ActionsRow{Components: []discordgo.MessageComponent{&discordgo.TextInput{CustomID: "stake", Value: "70"}}}}}
	handle(submit)
	if !strings.Contains(c.text, "140 F$") {
		t.Fatalf("modal preview: %s", c.text)
	}
	token := racingButton(t, &c.racingFakeDiscord)
	other := racingClick("301", "908", token)
	handle(other)
	if len(f.bets) != 0 {
		t.Fatal("foreign actor")
	}
	r.card.ID = "2027-01-04/02"
	handle(racingClick("300", "909", public))
	if !strings.Contains(c.text, "切り替わり") {
		t.Fatalf("stale public button: %s", c.text)
	}
}

type racingScheduleReader struct {
	*racingFakeReader
	cards []usecase.PublicRacingCard
}

func (r *racingScheduleReader) Schedule(context.Context) ([]usecase.PublicRacingCard, error) {
	return r.cards, nil
}
func TestRacingSchedulePageButtons(t *testing.T) {
	reader := &racingScheduleReader{racingFakeReader: &racingFakeReader{card: racingRaceCard()}}
	for i := 0; i < 10; i++ {
		reader.cards = append(reader.cards, racingRaceCard())
	}
	a := NewRacingDiscord(reader, new(racingFakeFinance), "100")
	c := new(racingFakeDiscord)
	if _, err := a.Handle(t.Context(), c, racingCommand("300", "race", "schedule")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.text, "1 / 2") {
		t.Fatalf("first page: %s", c.text)
	}
	id := racingButton(t, c)
	if _, err := a.Handle(t.Context(), c, racingClick("301", "910", id)); err != nil || !strings.Contains(c.text, "期限切れ") {
		t.Fatalf("foreign page: %s %v", c.text, err)
	}
	if _, err := a.Handle(t.Context(), c, racingClick("300", "911", id)); err != nil || !strings.Contains(c.text, "2 / 2") || !c.private {
		t.Fatalf("second page: %s %v", c.text, err)
	}
}

func TestRacingPublicFlowRejectsInvalidAmountAndChangedRace(t *testing.T) {
	r := &racingFlowReader{&racingFakeReader{card: racingRaceCard()}}
	f := new(racingFlowFinance)
	a := NewRacingDiscord(r, f, "100")
	c := new(racingFlowDiscord)
	handle := func(i *discordgo.InteractionCreate) {
		t.Helper()
		if _, err := a.Handle(t.Context(), c, i); err != nil {
			t.Fatal(err)
		}
	}
	public := RacingPublicButtons(r.card.ID)[0].(discordgo.ActionsRow).Components[2].(discordgo.Button).CustomID
	handle(racingClick("300", "901", public))
	handle(racingSelect(flowSelectID(t, c), "buy"))
	horse := racingSelect(flowSelectID(t, c), "1")
	horse.ID = "905"
	handle(horse)
	stake := racingSelect(flowSelectID(t, c), "55")
	stake.ID = "906"
	handle(stake)
	if len(f.bets) != 0 || !strings.Contains(c.text, "10単位") {
		t.Fatalf("invalid stake: %s", c.text)
	}
	handle(racingClick("300", "907", public))
	action := racingSelect(flowSelectID(t, c), "buy")
	action.ID = "908"
	handle(action)
	id := flowSelectID(t, c)
	r.card.ID = "2027-01-04/02"
	horse = racingSelect(id, "1")
	horse.ID = "909"
	handle(horse)
	if !strings.Contains(c.text, "切り替わり") || len(f.bets) != 0 {
		t.Fatalf("changed race: %s", c.text)
	}
}
