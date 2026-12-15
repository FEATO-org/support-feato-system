package interfaces

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

func TestNarrationPublicEventsAndStages(t *testing.T) {
	card := racingRaceCard()
	card.State = usecase.ResultConfirmed
	card.Result = &racing.PublicEngineResult{Pace: "high", Finish: []racing.EngineFinish{{Rank: 1, HorseID: 41, Number: 1}, {Rank: 2, HorseID: 67, Number: 2, GapDisplay: "クビ"}}}
	for _, phase := range narrationPhases {
		for key := range narrationTemplates {
			if key.phase == phase.key {
				card.Result.Events = append(card.Result.Events, racing.PublicEngineEvent{Phase: key.phase, Type: key.kind, HorseID: 41})
			}
		}
	}
	card.Result.Events = append(card.Result.Events, racing.PublicEngineEvent{Phase: "finish", Type: "duel", HorseID: 67})
	stages := racingNarrationStages(card)
	if len(stages) != 6 {
		t.Fatal(len(stages))
	}
	for i := 0; i < 5; i++ {
		if !strings.HasPrefix(stages[i+1], stages[i]) {
			t.Fatalf("stage %d is not cumulative", i)
		}
		if strings.Contains(stages[i], "1着") {
			t.Fatalf("early result in stage %d", i)
		}
	}
	if strings.Contains(stages[1], "ハイペース") || !strings.Contains(stages[2], "ハイペース") {
		t.Fatal("pace disclosed at wrong stage")
	}
	if !strings.Contains(stages[4], "2番二号馬") || !strings.Contains(stages[5], "2着　2番 二号馬　クビ") {
		t.Fatal(stages[5])
	}
	if fmt.Sprint(stages) != fmt.Sprint(racingNarrationStages(card)) {
		t.Fatal("nondeterministic")
	}
	for key := range narrationTemplates {
		found := false
		for _, template := range narrationTemplates[key] {
			if strings.Contains(stages[5], fmt.Sprintf(template, "1番一号馬")) || strings.Contains(stages[5], fmt.Sprintf(template, "同馬")) {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing %v", key)
		}
	}
}

func TestNarrationUnknownAndOldResults(t *testing.T) {
	card := racingRaceCard()
	card.Result = &racing.PublicEngineResult{Events: []racing.PublicEngineEvent{{Phase: "start", Type: "unknown", HorseID: 41}, {Phase: "early", Type: "drop", HorseID: 999}, {Phase: "future", Type: "new", HorseID: 41}}}
	stages := racingNarrationStages(card)
	if !strings.Contains(stages[0], "種別 unknown") || !strings.Contains(stages[1], "馬ID 999") || !strings.Contains(stages[4], "区間 future") {
		t.Fatal(stages)
	}
	card.Result.Events = nil
	if !strings.Contains(racingNarrationStages(card)[0], "公開イベント記録はありません") {
		t.Fatal("missing old record explanation")
	}
}

func TestNarrationOverflowPreservesResultAndPages(t *testing.T) {
	card := racingRaceCard()
	card.Result = &racing.PublicEngineResult{Finish: []racing.EngineFinish{{Rank: 1, HorseID: 41, Number: 1}, {Rank: 2, HorseID: 67, Number: 2}}}
	for i := 0; i < 600; i++ {
		card.Result.Events = append(card.Result.Events, racing.PublicEngineEvent{Phase: "straight", Type: "early", HorseID: 41})
	}
	stages := racingNarrationStages(card)
	out := racingPublicNarration(stages[5], card, true)
	if len(utf16.Encode([]rune(out))) > 5900 || !strings.Contains(out, "省略") || !strings.Contains(out, "2着") {
		t.Fatal("public overflow lost result or exceeded limit")
	}
	embeds := racingNarrationEmbeds(out)
	var joined strings.Builder
	for _, embed := range embeds {
		if len(utf16.Encode([]rune(embed.Description))) > 4096 {
			t.Fatal("oversized embed")
		}
		joined.WriteString(embed.Description)
	}
	if len(embeds) > 10 || joined.String() != out {
		t.Fatal("embed split lost content")
	}
	pages := racingNarrationPages(card)
	if strings.Join(pages, "") != stages[5] {
		t.Fatal("pages lost narration")
	}
	for _, p := range pages {
		if len(utf16.Encode([]rune(p))) > 1700 {
			t.Fatal("oversized page")
		}
	}
}

func TestPublicButtonLayouts(t *testing.T) {
	id := racingRaceCard().ID
	open := racingCardButtons(id)[0].(discordgo.ActionsRow).Components
	result := racingResultButtons(id)[0].(discordgo.ActionsRow).Components
	if len(open) != 2 || len(result) != 1 || !strings.Contains(open[0].(discordgo.Button).CustomID, ":tickets:") || !strings.Contains(result[0].(discordgo.Button).CustomID, ":tickets:") {
		t.Fatal(open, result)
	}
}

type structuredNarration struct {
	racingFakeNarration
	components [][]discordgo.MessageComponent
}

func (c *structuredNarration) SendRacingNarration(ctx context.Context, channel, content string, components []discordgo.MessageComponent) (string, error) {
	c.components = append(c.components, components)
	return c.SendRacingMessage(ctx, channel, content)
}

func (c *structuredNarration) EditRacingNarration(ctx context.Context, channel, id, content string, components []discordgo.MessageComponent) error {
	c.components = append(c.components, components)
	return c.EditRacingMessage(ctx, channel, id, content)
}

func TestNarrationComponentsAndRecovery(t *testing.T) {
	card := racingRaceCard()
	card.Result = &racing.PublicEngineResult{Finish: []racing.EngineFinish{{Rank: 1, HorseID: 41, Number: 1}}}
	client := new(structuredNarration)
	n := RacingNarrator{Reader: &racingFakeReader{card: card}, Client: client, Channel: "200", Wait: func(context.Context, time.Duration) error { return nil }}
	p, err := n.Narrate(t.Context(), card.ID, RacingNarrationProgress{})
	if err != nil || !p.Complete || len(client.components) != 6 {
		t.Fatal(p, err, client.components)
	}
	for i, components := range client.components {
		if i < 5 && len(components) != 0 || i == 5 && len(components) != 1 {
			t.Fatalf("stage %d components %v", i, components)
		}
	}
	recovered := new(structuredNarration)
	n = RacingNarrator{Reader: &racingFakeReader{card: card}, Client: recovered, Channel: "200", Summary: true,
		Wait: func(context.Context, time.Duration) error { t.Fatal("summary waited"); return nil }}
	p, err = n.Narrate(t.Context(), card.ID, RacingNarrationProgress{MessageID: "500", NextStage: 1})
	if err != nil || !p.Complete || recovered.edits != 1 || len(recovered.components[0]) != 1 || !strings.Contains(recovered.output[0], "**発走**") {
		t.Fatal(p, err)
	}
}

func TestNarrationGolden(t *testing.T) {
	card := racingRaceCard()
	card.Result = &racing.PublicEngineResult{Pace: "high", Events: []racing.PublicEngineEvent{
		{Phase: "start", Type: "start_delay", HorseID: 41},
		{Phase: "early", Type: "recovery_success", HorseID: 41},
		{Phase: "middle", Type: "runaway", HorseID: 67},
		{Phase: "straight", Type: "fade", HorseID: 67},
		{Phase: "finish", Type: "duel", HorseID: 41},
	}}
	want := "**発走**\nさあ、スタートです。\n1番一号馬、出遅れています。\n\n" +
		"**序盤**\nレースは序盤へ。\n出遅れた1番一号馬、立て直してきました。\n\n" +
		"**中盤**\nレースは中盤に入ります。\nレースはハイペースです。\n2番二号馬が大逃げを打っています。\n\n" +
		"**最後の直線**\nレースは直線へ。\n2番二号馬、脚色が鈍ります。\n\n" +
		"**ゴール前**\nまもなくゴールです。\n1番一号馬、ゴール前で競り合いです。"
	if got := strings.Join(racingNarrationBlocks(card), "\n\n"); got != want {
		t.Fatalf("normal narration changed:\n%s", got)
	}
	card.Grade = "G1"
	graded := racingNarrationBlocks(card)
	if graded[0] != "**発走**\nいよいよ重賞がスタートしました！\n1番一号馬、出遅れています。" || graded[4] != "**ゴール前**\n重賞のゴールが近づいてきました。\n1番一号馬、ゴール前で競り合いです。" {
		t.Fatal(graded)
	}
}

func TestNarrationPagesAreBoundToActorAndRace(t *testing.T) {
	card := racingRaceCard()
	card.Result = &racing.PublicEngineResult{Finish: []racing.EngineFinish{{Rank: 1, HorseID: 41, Number: 1}}}
	for i := 0; i < 200; i++ {
		card.Result.Events = append(card.Result.Events, racing.PublicEngineEvent{Phase: "straight", Type: "early", HorseID: 41})
	}
	s := NewRacingDiscord(&racingFakeReader{card: card}, new(racingFakeFinance), "100")
	client := new(racingFakeDiscord)
	_, err := s.Handle(t.Context(), client, racingCommand("300", "race", "result", &discordgo.ApplicationCommandInteractionDataOption{Name: "race-id", Type: discordgo.ApplicationCommandOptionString, Value: card.ID}))
	if err != nil || !client.private || len(client.buttons) != 1 {
		t.Fatal(client.text, err)
	}
	button := racingButton(t, client)
	_, err = s.Handle(t.Context(), client, racingClick("301", "904", button))
	if err != nil || !strings.Contains(client.text, "本人") {
		t.Fatal("foreign actor accepted", client.text, err)
	}
	_, err = s.Handle(t.Context(), client, racingClick("300", "905", button))
	if err != nil || !strings.Contains(client.text, "2 / ") {
		t.Fatal("owner cannot page", client.text, err)
	}
}

type narrationTicketReader struct {
	*racingFakeReader
	ticket usecase.RacingOwnTicket
	user   string
}

func (r *narrationTicketReader) TicketForRace(_ context.Context, user, race string) (usecase.RacingOwnTicket, error) {
	r.user = user
	if race != r.card.ID {
		return usecase.RacingOwnTicket{}, usecase.ErrFinanceMissing
	}
	return r.ticket, nil
}

func TestResultTicketStates(t *testing.T) {
	card := racingRaceCard()
	card.Result = &racing.PublicEngineResult{}
	reader := &narrationTicketReader{racingFakeReader: &racingFakeReader{card: card}, ticket: usecase.RacingOwnTicket{RaceID: card.ID, Horse: "一号馬", Status: usecase.TicketOpen, OddsTenths: 20, Stake: 100}}
	s := NewRacingDiscord(reader, new(racingFakeFinance), "100")
	actor := racingActor{Guild: "100", Channel: "200", User: "300"}
	text, _, err := s.handlePublic(t.Context(), "tickets", card.ID, actor)
	if err != nil || reader.user != "300" || !strings.Contains(text, "払戻処理中") || strings.Contains(text, "純収支") {
		t.Fatal(text, err)
	}
	reader.ticket.Status, reader.ticket.Payout = usecase.TicketWon, 200
	text, _, err = s.handlePublic(t.Context(), "tickets", card.ID, actor)
	if err != nil || !strings.Contains(text, "純収支 +100 F$") || !strings.Contains(text, "払戻 200 F$") {
		t.Fatal(text, err)
	}
	reader.ticket.Status, reader.ticket.Payout = usecase.TicketRefunded, 100
	text, _, err = s.handlePublic(t.Context(), "tickets", card.ID, actor)
	if err != nil || !strings.Contains(text, "純収支 +0 F$") {
		t.Fatal(text, err)
	}
}

func TestNarrationLongNamesKeepPublishedStages(t *testing.T) {
	card := racingRaceCard()
	card.Entries = nil
	card.Result = &racing.PublicEngineResult{Pace: "high"}
	// The engine allows eight horses and at most one event per horse in
	// start/early/middle/finish, plus up to three in straight.
	for i := 1; i <= 8; i++ {
		name := fmt.Sprintf("馬%d", i) + strings.Repeat("🏇", 80)
		card.Entries = append(card.Entries, usecase.PublicFinanceEntry{HorseID: i, Number: i, Name: name})
		card.Result.Finish = append(card.Result.Finish, racing.EngineFinish{HorseID: i, Number: i, Rank: i})
		card.Result.Events = append(card.Result.Events,
			racing.PublicEngineEvent{Phase: "start", Type: "start_delay", HorseID: i},
			racing.PublicEngineEvent{Phase: "early", Type: "recovery_success", HorseID: i},
			racing.PublicEngineEvent{Phase: "middle", Type: "move_up", HorseID: i},
			racing.PublicEngineEvent{Phase: "straight", Type: "standard", HorseID: i},
			racing.PublicEngineEvent{Phase: "straight", Type: "blocked", HorseID: i},
			racing.PublicEngineEvent{Phase: "straight", Type: "fade", HorseID: i},
			racing.PublicEngineEvent{Phase: "finish", Type: "duel", HorseID: i},
		)
	}
	stages := racingNarrationStages(card)
	var previous string
	omissionSeen := false
	for i, stage := range stages {
		out := racingPublicNarration(stage, card, i == len(stages)-1)
		if !strings.HasPrefix(out, previous) {
			t.Fatalf("stage %d changed earlier prose", i)
		}
		if len(utf16.Encode([]rune(out))) > 5900 {
			t.Fatalf("stage %d too long", i)
		}
		if i == 0 && strings.Contains(out, "省略") {
			t.Fatal("announced omission before a phase was omitted")
		}
		if strings.Contains(out, "省略") {
			omissionSeen = true
		}
		previous = out
	}
	if !omissionSeen {
		t.Fatal("fixture did not exercise the public limit")
	}
	for _, finish := range card.Result.Finish {
		if !strings.Contains(previous, fmt.Sprintf("%d着　%d番", finish.Rank, finish.Number)) {
			t.Fatalf("missing finish %d", finish.Rank)
		}
	}
	if got := strings.Join(racingNarrationPages(card), ""); got != stages[5] {
		t.Fatal("pages did not retain all event text")
	}
	t.Logf("events=%d full=%d published=%d UTF-16 units", len(card.Result.Events),
		len(utf16.Encode([]rune(stages[5]))), len(utf16.Encode([]rune(previous))))
}

func TestNarrationKeepsAdjacentHorseReferences(t *testing.T) {
	card := racingRaceCard()
	card.Result = &racing.PublicEngineResult{Events: []racing.PublicEngineEvent{
		{Phase: "straight", Type: "early", HorseID: 41},
		{Phase: "straight", Type: "blocked", HorseID: 41},
		{Phase: "straight", Type: "fade", HorseID: 67},
	}}
	block := racingNarrationBlocks(card)[3]
	if !strings.Contains(block, "1番一号馬") || !strings.Contains(block, "同馬") || !strings.Contains(block, "2番二号馬") {
		t.Fatal(block)
	}
	original := strings.Join(racingNarrationBlocks(card), "")
	var varied bool
	for i := 2; i <= 14; i++ {
		card.ID = fmt.Sprintf("2027-01-04/%02d", i)
		if strings.Join(racingNarrationBlocks(card), "") != original {
			varied = true
			break
		}
	}
	if !varied {
		t.Fatal("race identity did not vary narration")
	}
}

func TestNarrationCannotPublishOversizedFinish(t *testing.T) {
	card := racingRaceCard()
	card.Entries[0].Name = strings.Repeat("🏇", 3100)
	card.Result = &racing.PublicEngineResult{Finish: []racing.EngineFinish{{Rank: 1, HorseID: 41, Number: 1}}}
	client := new(structuredNarration)
	n := RacingNarrator{Reader: &racingFakeReader{card: card}, Client: client, Channel: "200"}
	_, err := n.Narrate(t.Context(), card.ID, RacingNarrationProgress{})
	if err == nil || client.sends != 0 || client.edits != 0 {
		t.Fatal("oversized finish was sent or accepted", err)
	}
}
