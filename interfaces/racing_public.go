package interfaces

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

const racingPublicPrefix = "sfs-race-public:"

func validRacingPublicRace(id string) bool {
	parts := strings.Split(id, "/")
	if len(parts) != 2 || len(parts[1]) != 2 {
		return false
	}
	date, err := time.Parse("2006-01-02", parts[0])
	if err != nil || date.Weekday() != time.Monday {
		return false
	}
	slot, err := strconv.Atoi(parts[1])
	return err == nil && slot >= 1 && slot <= 14 && id == usecase.FinanceRaceID(parts[0], slot)
}

// RacingPublicButtons は発売案内・予告の共通レイアウト。旧 card: の
// 受付は残すが、出走表そのものへ戻るボタンは新規投稿に付けない。
func RacingPublicButtons(raceID string) []discordgo.MessageComponent {
	if !validRacingPublicRace(raceID) {
		return nil
	}
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "購入済み馬券", Style: discordgo.SecondaryButton, CustomID: racingPublicPrefix + "tickets:" + raceID},
		discordgo.Button{Label: "馬券購入・変更・取消", Style: discordgo.PrimaryButton, CustomID: racingPublicPrefix + "bet:" + raceID},
	}}, racingCardInfoRow(raceID)}
}

// 購入操作と、出走表に紐付く読み取り専用の導線は別の行に置く。
func racingCardInfoRow(raceID string) discordgo.ActionsRow {
	return discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		racingCourseButton(raceID),
		discordgo.Button{Label: "競馬新聞", Style: discordgo.SecondaryButton, CustomID: racingPublicPrefix + "paper:" + raceID},
		discordgo.Button{Label: "馬詳細", Style: discordgo.SecondaryButton, CustomID: racingPublicPrefix + "horse:" + raceID},
		discordgo.Button{Label: "調教師詳細", Style: discordgo.SecondaryButton, CustomID: racingPublicPrefix + "trainer:" + raceID},
	}}
}

func racingCardButtons(raceID string) []discordgo.MessageComponent {
	return RacingPublicButtons(raceID)
}

func racingResultButtons(raceID string) []discordgo.MessageComponent {
	buttons := racingCardButtons(raceID)
	if len(buttons) == 0 {
		return nil
	}
	row := buttons[0].(discordgo.ActionsRow)
	row.Components = row.Components[:1]
	return []discordgo.MessageComponent{row}
}

func (s *RacingDiscord) handlePublic(ctx context.Context, action, race string, actor racingActor) (string, []discordgo.MessageComponent, error) {
	switch action {
	case "course":
		return s.raceCourse(ctx, actor, race)
	case "paper":
		return s.openPaper(ctx, actor, race)
	case "horse", "trainer":
		p := paperStart(actor, race)
		p.action = entryHorses
		if action == "trainer" {
			p.action = entryTrainers
		}
		return s.handlePaperPrompt(ctx, p, "")
	case "card":
		card, err := s.reader.Card(ctx, race)
		if err != nil {
			return "", nil, err
		}
		if card.ID != race {
			return "", nil, usecase.ErrFinanceMissing
		}
		return racingCard(card), []discordgo.MessageComponent{racingCardInfoRow(race)}, nil
	case "tickets":
		if _, ok := s.reader.(racingManagementReader); ok {
			return s.standardManagement(ctx, actor, race, 1)
		}
		reader, ok := s.reader.(interface {
			TicketForRace(context.Context, string, string) (usecase.RacingOwnTicket, error)
		})
		if !ok {
			return "", nil, usecase.ErrFinanceState
		}
		t, err := reader.TicketForRace(ctx, actor.User, race)
		if errors.Is(err, usecase.ErrFinanceMissing) {
			return "競走 `" + race + "` の馬券はありません。", nil, nil
		}
		if err != nil {
			return "", nil, err
		}
		status := racingTicketStatuses[t.Status]
		if t.Status == usecase.TicketOpen {
			card, cardErr := s.reader.Card(ctx, race)
			if cardErr != nil {
				return "", nil, cardErr
			}
			if card.Result != nil || card.Cancelled {
				status = "払戻処理中"
			}
		}
		text := fmt.Sprintf("**本人の馬券** `%s`\n%s｜購入額 %d F$｜%s｜%s", t.RaceID, t.Horse, t.Stake, racingOddsLabel(t.OddsTenths, t.RuleVersion == "2"), status)
		if t.Status == usecase.TicketWon || t.Status == usecase.TicketLost || t.Status == usecase.TicketRefunded {
			text += fmt.Sprintf("｜払戻 %d F$｜純収支 %+d F$", t.Payout, t.Payout-t.Stake)
		}
		return text, nil, nil
	case "bet":
		if _, ok := s.reader.(racingManagementReader); ok {
			return s.startStandardPurchase(ctx, actor, race)
		}
		return s.startBetFlow(ctx, race, actor)
	default:
		return "", nil, errRacingPrompt
	}
}

func racingCourseButton(raceID string) discordgo.Button {
	return discordgo.Button{Label: "競馬場詳細", Style: discordgo.SecondaryButton, CustomID: racingPublicPrefix + "course:" + raceID}
}
