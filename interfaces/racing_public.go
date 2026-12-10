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
	return err == nil && slot >= 1 && slot <= 14
}

// RacingPublicButtons returns race-bound entry points for a public notice.
func RacingPublicButtons(raceID string) []discordgo.MessageComponent {
	if !validRacingPublicRace(raceID) {
		return nil
	}
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "出走表", Style: discordgo.SecondaryButton, CustomID: racingPublicPrefix + "card:" + raceID},
		discordgo.Button{Label: "購入済み馬券", Style: discordgo.SecondaryButton, CustomID: racingPublicPrefix + "tickets:" + raceID},
		discordgo.Button{Label: "馬券購入・変更・取消", Style: discordgo.PrimaryButton, CustomID: racingPublicPrefix + "bet:" + raceID},
		racingCourseButton(raceID),
	}}}
}

func (s *RacingDiscord) handlePublic(ctx context.Context, action, race string, actor racingActor) (string, []discordgo.MessageComponent, error) {
	switch action {
	case "course":
		return s.raceCourse(ctx, actor, race)
	case "card":
		card, err := s.reader.Card(ctx, race)
		return racingCard(card), nil, err
	case "tickets":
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
		return fmt.Sprintf("**本人の馬券** `%s`\n%s｜%d F$｜%s倍｜%s｜払戻 %d F$",
			t.RaceID, t.Horse, t.Stake, racingOdds(t.OddsTenths), racingTicketStatuses[t.Status], t.Payout), nil, nil
	case "bet":
		return s.startBetFlow(ctx, race, actor)
	default:
		return "", nil, errRacingPrompt
	}
}

func racingCourseButton(raceID string) discordgo.Button {
	return discordgo.Button{Label: "競馬場詳細", Style: discordgo.SecondaryButton, CustomID: racingPublicPrefix + "course:" + raceID}
}
