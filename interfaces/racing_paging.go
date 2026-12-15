package interfaces

import (
	"context"
	"fmt"
	"strings"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

func (s *RacingDiscord) racingPageButtons(actor racingActor, action, alias string, page, total int) ([]discordgo.MessageComponent, error) {
	page = max(1, page)
	pages := (total + usecase.RacingPageSize - 1) / usecase.RacingPageSize
	var buttons []discordgo.MessageComponent
	for _, step := range []struct {
		label string
		page  int
	}{{"前へ", page - 1}, {"次へ", page + 1}} {
		if step.page < 1 || step.page > pages || step.page > 100 {
			continue
		}
		id, err := s.flowToken(racingPrompt{actor: actor, action: "page:" + action, alias: alias, cursor: int64(step.page)})
		if err != nil {
			return nil, err
		}
		buttons = append(buttons, discordgo.Button{Label: step.label, Style: discordgo.SecondaryButton, CustomID: id})
	}
	var other, label string
	switch action {
	case "race-ranking":
		other, label = "horse", "競走馬"
		if alias == other {
			other, label = "trainer", "調教師"
		}
	case "fgb-ranking":
		other, label = "net", "純資産"
		if alias == other {
			other, label = "roi", "回収率"
		}
	}
	if other != "" {
		id, err := s.flowToken(racingPrompt{actor: actor, action: "page:" + action, alias: other, cursor: 1})
		if err != nil {
			return nil, err
		}
		buttons = append(buttons, discordgo.Button{Label: label, Style: discordgo.SecondaryButton, CustomID: id})
	}
	if len(buttons) == 0 {
		return nil, nil
	}
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: buttons}}, nil
}

func (s *RacingDiscord) handlePagePrompt(ctx context.Context, p racingPrompt) (string, []discordgo.MessageComponent, error) {
	if p.cursor < 1 || p.cursor > 100 {
		return "", nil, errRacingPrompt
	}
	call := racingInvocation{options: map[string]*discordgo.ApplicationCommandInteractionDataOption{
		"page": {Type: discordgo.ApplicationCommandOptionInteger, Value: float64(p.cursor)},
	}}
	switch p.action {
	case "page:history-result":
		return s.historyResultPage(ctx, p.alias, p.actor, int(p.cursor))
	case "page:result":
		if !validRacingPublicRace(p.alias) {
			return "", nil, errRacingPrompt
		}
		card, err := s.reader.Card(ctx, p.alias)
		if err != nil {
			return "", nil, err
		}
		return s.racingResultPage(card, p.actor, int(p.cursor))
	case "page:schedule":
		call.root, call.name = "race", "schedule"
		if p.alias != "" {
			call.options["week"] = &discordgo.ApplicationCommandInteractionDataOption{Type: discordgo.ApplicationCommandOptionString, Value: p.alias}
		}
	case "page:race-ranking":
		if p.alias != "horse" && p.alias != "trainer" {
			return "", nil, errRacingPrompt
		}
		call.root, call.name = "race", "ranking"
		call.options["kind"] = &discordgo.ApplicationCommandInteractionDataOption{Type: discordgo.ApplicationCommandOptionString, Value: p.alias}
	case "page:fgb-ranking":
		if p.alias != "net" && p.alias != "roi" {
			return "", nil, errRacingPrompt
		}
		call.root, call.name = "fgb", "ranking"
		call.options["action"] = &discordgo.ApplicationCommandInteractionDataOption{Type: discordgo.ApplicationCommandOptionString, Value: p.alias}
	default:
		return "", nil, errRacingPrompt
	}
	return s.handleCommand(ctx, call, p.actor)
}

// 履歴のページングも本人向けトークンに固定。通常開催の公開ID検証は緩めない。
func (s *RacingDiscord) historyResultPage(ctx context.Context, id string, actor racingActor, page int) (string, []discordgo.MessageComponent, error) {
	reader, ok := s.reader.(interface {
		HistoryResult(context.Context, string) (usecase.PublicRacingCard, error)
	})
	suffix, generated := strings.CutPrefix(id, usecase.RacingHistoryIDPrefix)
	if !ok || !generated || !validRacingPublicRace(suffix) {
		return "", nil, usecase.ErrFinanceMissing
	}
	card, err := reader.HistoryResult(ctx, id)
	if err != nil {
		return "", nil, err
	}
	if card.ID != id {
		return "", nil, errRacingPrompt
	}
	return s.racingResultPage(card, actor, page)
}

func (s *RacingDiscord) racingResultPage(card usecase.PublicRacingCard, actor racingActor, page int) (string, []discordgo.MessageComponent, error) {
	action, title := "page:result", "競走"
	if strings.HasPrefix(card.ID, usecase.RacingHistoryIDPrefix) {
		action, title = "page:history-result", "生成履歴（馬券発売なし）"
	}
	pages := racingNarrationPages(card)
	if page < 1 || page > len(pages) {
		return "", nil, errRacingPrompt
	}
	var buttons []discordgo.MessageComponent
	for _, step := range []struct {
		label string
		page  int
	}{{"前へ", page - 1}, {"次へ", page + 1}} {
		if step.page < 1 || step.page > len(pages) || step.page > 100 {
			continue
		}
		id, err := s.flowToken(racingPrompt{actor: actor, action: action, alias: card.ID, cursor: int64(step.page)})
		if err != nil {
			return "", nil, err
		}
		buttons = append(buttons, discordgo.Button{Label: step.label, Style: discordgo.SecondaryButton, CustomID: id})
	}
	var components []discordgo.MessageComponent
	if len(buttons) > 0 {
		components = []discordgo.MessageComponent{discordgo.ActionsRow{Components: buttons}}
	}
	return fmt.Sprintf("**%s %s | %d / %d ページ**\n%s", title, card.ID, page, len(pages), pages[page-1]), components, nil
}
