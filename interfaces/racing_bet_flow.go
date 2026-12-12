package interfaces

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

const racingModalOpenPrefix = "sfs-racing-modal:"

type racingModalClient interface {
	OpenRacingStakeModal(context.Context, *discordgo.Interaction, string) error
}

func (s RacingDiscordSession) OpenRacingStakeModal(ctx context.Context, i *discordgo.Interaction, id string) error {
	return s.Session.InteractionRespond(i, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseModal, Data: &discordgo.InteractionResponseData{
		CustomID: id, Title: "金額を入力", Components: []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.TextInput{CustomID: "stake", Label: "金額（10 F$単位）", Style: discordgo.TextInputShort, Required: true, MinLength: 2, MaxLength: 4},
		}}},
	}}, discordgo.WithContext(ctx))
}

func (s *RacingDiscord) flowToken(p racingPrompt) (string, error) {
	p.expires = s.now().Add(2 * time.Minute)
	p.interaction = ""
	return s.tokens.add(p, s.now())
}

func (s *RacingDiscord) flowCard(ctx context.Context, race string) (usecase.PublicRacingCard, error) {
	card, err := s.reader.Next(ctx)
	if err != nil {
		return card, err
	}
	if card.ID != race {
		return card, errRacingRaceChanged
	}
	if card.State != usecase.BettingOpen {
		return card, usecase.ErrBettingClosed
	}
	return card, nil
}

func (s *RacingDiscord) startBetFlow(ctx context.Context, race string, actor racingActor) (string, []discordgo.MessageComponent, error) {
	if _, err := s.flowCard(ctx, race); err != nil {
		return "", nil, err
	}
	id, err := s.flowToken(racingPrompt{actor: actor, action: "flow-action", race: race})
	if err != nil {
		return "", nil, err
	}
	menu := discordgo.SelectMenu{CustomID: id, Placeholder: "操作を選択", MaxValues: 1, Options: []discordgo.SelectMenuOption{
		{Label: "購入", Value: "buy"}, {Label: "変更", Value: "change"}, {Label: "取消", Value: "cancel"},
	}}
	return "競走 `" + race + "` の操作を選んでください。購入済みの場合は変更・取消を選んでください。", []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{menu}}}, nil
}

func (s *RacingDiscord) handleBetFlow(ctx context.Context, p racingPrompt, value string) (string, []discordgo.MessageComponent, error) {
	card, err := s.flowCard(ctx, p.race)
	if err != nil {
		return "", nil, err
	}
	if p.action == "flow-action" {
		if value != "buy" && value != "change" && value != "cancel" {
			return "", nil, usecase.ErrInvalidBet
		}
		if value == "cancel" {
			return s.flowPreview(ctx, p, "cancel", 0)
		}
		p.action = "flow-horse:" + value
		id, err := s.flowToken(p)
		if err != nil {
			return "", nil, err
		}
		options := make([]discordgo.SelectMenuOption, 0, len(card.Entries))
		for _, e := range card.Entries {
			if e.Number < 1 || e.Number > 8 {
				continue
			}
			options = append(options, discordgo.SelectMenuOption{Label: limitRacingOption(fmt.Sprintf("%d番 %s", e.Number, e.Name)), Value: strconv.Itoa(e.Number), Description: racingOdds(e.OddsTenths) + "倍"})
		}
		if len(options) == 0 || len(options) > 25 {
			return "", nil, usecase.ErrFinanceState
		}
		return "競走 `" + p.race + "` の馬番を選んでください。", []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{CustomID: id, Placeholder: "馬番を選択", MaxValues: 1, Options: options}}}}, nil
	}
	if strings.HasPrefix(p.action, "flow-horse:") {
		number, err := strconv.Atoi(value)
		if err != nil || number < 1 || number > 8 {
			return "", nil, usecase.ErrInvalidBet
		}
		found := false
		for _, e := range card.Entries {
			if e.Number == number {
				found = true
				break
			}
		}
		if !found {
			return "", nil, usecase.ErrInvalidBet
		}
		action := strings.TrimPrefix(p.action, "flow-horse:")
		p.horse = number
		p.action = "flow-stake:" + action
		id, err := s.flowToken(p)
		if err != nil {
			return "", nil, err
		}
		p.action = "flow-modal:" + action
		modal, err := s.flowToken(p)
		if err != nil {
			return "", nil, err
		}
		return fmt.Sprintf("競走 `%s` の%d番。金額を選んでください。", p.race, number), []discordgo.MessageComponent{
			discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{CustomID: id, Placeholder: "金額を選択", MaxValues: 1, Options: racingStakeOptions(card.PurchaseLimit())}}},
			discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.Button{Label: "金額を入力", Style: discordgo.SecondaryButton, CustomID: racingModalOpenPrefix + modal}}},
		}, nil
	}
	for _, prefix := range []string{"flow-stake:", "flow-submit:"} {
		if strings.HasPrefix(p.action, prefix) {
			stake, err := strconv.ParseInt(value, 10, 64)
			if err != nil || !fgb.ValidStakeForLimit(stake, card.PurchaseLimit()) {
				return "", nil, usecase.ErrInvalidBet
			}
			return s.flowPreview(ctx, p, strings.TrimPrefix(p.action, prefix), stake)
		}
	}
	return "", nil, errRacingPrompt
}

func racingStakeOptions(limit int64) []discordgo.SelectMenuOption {
	amounts := []int64{10, 50, 100, fgb.LegacyStakeLimit}
	if limit == fgb.StandardStakeLimit {
		amounts = append(amounts, 500, limit)
	}
	options := make([]discordgo.SelectMenuOption, 0, len(amounts))
	for _, amount := range amounts {
		number := strconv.FormatInt(amount, 10)
		options = append(options, discordgo.SelectMenuOption{Label: number + " F$", Value: number})
	}
	return options
}

func limitRacingOption(s string) string {
	encoded := utf16.Encode([]rune(s))
	if len(encoded) <= 100 {
		return s
	}
	end := 99
	if encoded[end-1] >= 0xd800 && encoded[end-1] <= 0xdbff {
		end--
	}
	return string(utf16.Decode(encoded[:end])) + "…"
}

func (s *RacingDiscord) flowPreview(ctx context.Context, p racingPrompt, action string, stake int64) (string, []discordgo.MessageComponent, error) {
	if action != "buy" && action != "change" && action != "cancel" {
		return "", nil, errRacingPrompt
	}
	preview, err := s.reader.BetPreview(ctx, p.actor.User, action, p.horse, stake)
	if err != nil {
		return "", nil, err
	}
	if preview.Card.ID != p.race {
		return "", nil, errRacingRaceChanged
	}
	message := fmt.Sprintf("**単勝券の確認**\n`%s`｜%d番 %s｜%d F$｜%s\n的中時の払戻見込 %d F$（元本込み）｜締切 %s", preview.Card.ID, preview.Entry.Number, preview.Entry.Name, preview.Stake, racingOddsLabel(preview.Entry.OddsTenths, preview.Card.PurchaseLimit() == fgb.StandardStakeLimit), preview.Payout, racingTime(preview.Card.Cutoff))
	if action == "cancel" {
		message += fmt.Sprintf("\n取消で拘束済みの%d F$が返還されます。", preview.Stake)
	}
	buttons, err := s.prompt(s.now(), racingPrompt{actor: p.actor, action: action, race: p.race, horse: preview.Entry.HorseID, odds: preview.Entry.OddsTenths, amount: preview.Stake, ticket: preview.TicketID}, "確認して実行")
	return message, buttons, err
}
