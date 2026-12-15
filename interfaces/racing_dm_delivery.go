package interfaces

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type RacingDMStore interface {
	ReconcileDM(context.Context, string) error
	ClaimDM(context.Context, time.Duration) (usecase.RacingDMJob, bool, error)
	DMEligible(context.Context, usecase.RacingDMJob, string) (bool, error)
	CheckpointDM(context.Context, usecase.RacingDMJob) error
	FinishDM(context.Context, usecase.RacingDMJob, string, time.Duration) error
}

type RacingDMClient interface {
	OpenRacingDM(context.Context, string) (*discordgo.Channel, error)
	RacingDMChannel(context.Context, string) (*discordgo.Channel, error)
	RacingDMMessage(context.Context, string, string) (*discordgo.Message, error)
	SendRacingDM(context.Context, string, string) (string, error)
}

type RacingDMWorker struct {
	Store  RacingDMStore
	Reader interface {
		SettlementForRace(context.Context, string) (usecase.RacingSettlement, error)
	}
	Client       RacingDMClient
	Guild, BotID string
}

func (w *RacingDMWorker) RunOnce(ctx context.Context) error {
	if err := w.Store.ReconcileDM(ctx, w.Guild); err != nil {
		return err
	}
	for i := 0; i < 8; i++ {
		j, ok, err := w.Store.ClaimDM(ctx, 2*time.Minute)
		if err != nil || !ok {
			return err
		}
		workCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err = w.deliver(workCtx, j)
		cancel()
		failure := ""
		if err != nil {
			failure = deliveryFailure(err, j.Attempts)
			if racingRESTCode(err) == 50007 {
				failure = "permanent"
			}
		}
		if err := w.Store.FinishDM(ctx, j, failure, deliveryBackoff(j.Attempts)); err != nil {
			return err
		}
	}
	return nil
}

func validRacingDMChannel(channel *discordgo.Channel, user string) bool {
	return channel != nil && channel.Type == discordgo.ChannelTypeDM && validRacingDiscordID(channel.ID) &&
		len(channel.Recipients) == 1 && channel.Recipients[0] != nil && channel.Recipients[0].ID == user
}

func (w *RacingDMWorker) deliver(ctx context.Context, j usecase.RacingDMJob) error {
	if !validRacingDiscordID(w.Guild) || !validRacingDiscordID(w.BotID) || !validRacingDiscordID(j.User) {
		return ErrRacingDeliveryPermission
	}
	eligible, err := w.Store.DMEligible(ctx, j, w.Guild)
	if err != nil || !eligible {
		return err
	}
	if j.Uncertain && j.MessageID == "" {
		return ErrRacingNarrationUncertain
	}
	var channel *discordgo.Channel
	if j.Channel == "" {
		channel, err = w.Client.OpenRacingDM(ctx, j.User)
	} else {
		channel, err = w.Client.RacingDMChannel(ctx, j.Channel)
	}
	if err != nil {
		return err
	}
	if !validRacingDMChannel(channel, j.User) || j.Channel != "" && channel.ID != j.Channel {
		return ErrRacingDeliveryPermission
	}
	if j.Channel == "" {
		j.Channel = channel.ID
		if err := w.Store.CheckpointDM(ctx, j); err != nil {
			return err
		}
	}
	var content string
	var settlement usecase.RacingSettlement
	_, win5Err := usecase.Win5Week(j.RaceID)
	if win5Err == nil {
		reader, ok := w.Reader.(interface {
			Win5(context.Context, string, string, string) (usecase.Win5View, error)
		})
		if !ok {
			return ErrRacingDeliveryPermission
		}
		v, err := reader.Win5(ctx, w.Guild, j.User, j.RaceID)
		if err != nil {
			return err
		}
		if !v.Final || v.Ticket.ID <= 0 || v.ID != j.RaceID {
			return ErrRacingDeliveryPermission
		}
		content = renderWin5(v)
	} else {
		settlement, err = w.Reader.SettlementForRace(ctx, j.RaceID)
		if err != nil {
			return err
		}
		content, err = racingDMContent(settlement, j.User)
	}
	if err != nil {
		return err
	}
	if j.MessageID != "" {
		message, err := w.Client.RacingDMMessage(ctx, j.Channel, j.MessageID)
		if err != nil {
			return err
		}
		if message == nil || message.ID != j.MessageID || message.ChannelID != j.Channel || message.Author == nil || message.Author.ID != w.BotID {
			return ErrRacingDeliveryPermission
		}
		if message.Content != content {
			if win5Err == nil {
				return ErrRacingDeliveryPermission
			}
			// 旧版で送信済みなら枚数を追記する前の形式とも完全一致で照合する。再送はしない。
			legacy, err := renderRacingDM(settlement, j.User, false)
			if err != nil || message.Content != legacy {
				return ErrRacingDeliveryPermission
			}
		}
		return nil
	}
	eligible, err = w.Store.DMEligible(ctx, j, w.Guild)
	if err != nil || !eligible {
		return err
	}
	j.Uncertain = true
	if err := w.Store.CheckpointDM(ctx, j); err != nil {
		return err
	}
	// Recheck after recording send intent and immediately before the request.
	eligible, err = w.Store.DMEligible(ctx, j, w.Guild)
	if err != nil || !eligible {
		j.Uncertain = false
		if checkpointErr := w.Store.CheckpointDM(ctx, j); checkpointErr != nil {
			return checkpointErr
		}
		return err
	}
	id, err := w.Client.SendRacingDM(ctx, j.Channel, content)
	if err != nil {
		if !errors.Is(err, ErrRacingNarrationUncertain) {
			j.Uncertain = false
			if checkpointErr := w.Store.CheckpointDM(ctx, j); checkpointErr != nil {
				return checkpointErr
			}
		}
		return err
	}
	if !validRacingDiscordID(id) {
		return ErrRacingNarrationUncertain
	}
	j.MessageID, j.Uncertain = id, false
	return w.Store.CheckpointDM(ctx, j)
}

func racingDMContent(s usecase.RacingSettlement, user string) (string, error) {
	return renderRacingDM(s, user, true)
}

func renderRacingDM(s usecase.RacingSettlement, user string, showCount bool) (string, error) {
	var owner *usecase.RacingSettlementOwner
	for i := range s.Owners {
		if s.Owners[i].User == user {
			owner = &s.Owners[i]
			break
		}
	}
	if owner == nil {
		return "", usecase.ErrFinanceInvariant
	}
	entries := make(map[int]usecase.PublicFinanceEntry, len(s.Race.Entries))
	for _, entry := range s.Race.Entries {
		entries[entry.HorseID] = entry
	}
	header := fmt.Sprintf("**馬券の精算結果**\n%s｜%s\n%s JST\n", s.Race.Name, s.Race.ID, s.Race.Scheduled.In(usecase.RacingJST()).Format("2006/01/02 15:04"))
	var lines, compact []string
	for _, ticket := range owner.Tickets {
		kind, selection := ticket.Kind, ticket.Selection
		if kind == "" {
			kind, selection = racing.TicketWin, []int{ticket.HorseID}
		}
		label := map[racing.StandardKind]string{racing.TicketWin: "単勝", racing.TicketPlace: "複勝", racing.TicketQuinella: "馬連", racing.TicketExacta: "馬単"}[kind]
		ids, _, err := racing.NormalizeStandardSelection(kind, selection)
		if err != nil {
			return "", usecase.ErrFinanceInvariant
		}
		if kind == racing.TicketQuinella && entries[ids[0]].Number > entries[ids[1]].Number {
			ids[0], ids[1] = ids[1], ids[0]
		}
		var names, numbers []string
		for _, id := range ids {
			entry, ok := entries[id]
			if !ok {
				return "", usecase.ErrFinanceInvariant
			}
			names = append(names, fmt.Sprintf("%d番 %s", entry.Number, entry.Name))
			numbers = append(numbers, fmt.Sprint(entry.Number))
		}
		separator := "－"
		if kind == racing.TicketExacta {
			separator = "→"
		}
		status := map[string]string{usecase.TicketWon: "的中", usecase.TicketLost: "不的中", usecase.TicketRefunded: "返還"}[ticket.Status]
		lines = append(lines, fmt.Sprintf("%s %s｜%s｜購入 %d F$｜%s｜払戻 %d F$", label, strings.Join(names, separator), racingOddsLabel(ticket.OddsTenths, ticket.RuleVersion == "2"), ticket.Stake, status, ticket.Payout))
		odds := racingOdds(ticket.OddsTenths) + "倍"
		if ticket.OddsTenths == 10 {
			odds += "元返し"
		}
		compact = append(compact, fmt.Sprintf("%s %s %s %s %d→%d", label, strings.Join(numbers, separator), odds, status, ticket.Stake, ticket.Payout))
	}
	finish := ""
	if s.Race.Result != nil {
		for _, result := range s.Race.Result.Finish {
			entry := entries[result.HorseID]
			finish += fmt.Sprintf("%d着 %d番 %s　", result.Rank, result.Number, entry.Name)
		}
	}
	footer := fmt.Sprintf("\n購入合計 %d F$｜払戻合計 %d F$｜純収支 %+d F$", owner.Stake, owner.Payout, owner.Net)
	if showCount {
		footer = fmt.Sprintf("\n確定馬券 %d枚", len(owner.Tickets)) + footer
	}
	full := header + strings.Join(lines, "\n") + "\n" + finish + footer
	if len(utf16.Encode([]rune(full))) <= 1990 {
		return full, nil
	}
	full = header + "購入額→払戻額（F$）\n" + strings.Join(compact, "\n") + footer
	if len(utf16.Encode([]rune(full))) <= 1990 {
		return full, nil
	}
	if !showCount || len(utf16.Encode([]rune(header+footer))) > 1900 {
		header = "**馬券の精算結果** " + s.Race.ID + "\n"
	}
	return header + "券明細は /race tickets でご確認ください。" + footer, nil
}

func (s RacingDiscordSession) OpenRacingDM(ctx context.Context, user string) (*discordgo.Channel, error) {
	return s.Session.UserChannelCreate(user, discordgo.WithContext(ctx), discordgo.WithRetryOnRatelimit(false), discordgo.WithRestRetries(0))
}
func (s RacingDiscordSession) RacingDMChannel(ctx context.Context, id string) (*discordgo.Channel, error) {
	return s.Session.Channel(id, discordgo.WithContext(ctx), discordgo.WithRetryOnRatelimit(false), discordgo.WithRestRetries(0))
}
func (s RacingDiscordSession) RacingDMMessage(ctx context.Context, channel, id string) (*discordgo.Message, error) {
	return s.Session.ChannelMessage(channel, id, discordgo.WithContext(ctx), discordgo.WithRetryOnRatelimit(false), discordgo.WithRestRetries(0))
}
func (s RacingDiscordSession) SendRacingDM(ctx context.Context, channel, content string) (string, error) {
	message, err := s.Session.ChannelMessageSendComplex(channel, &discordgo.MessageSend{Content: content, AllowedMentions: racingMentions()}, discordgo.WithContext(ctx), discordgo.WithRetryOnRatelimit(false), discordgo.WithRestRetries(0))
	if err != nil {
		return "", narrationAPIError(err, true)
	}
	if message == nil {
		return "", ErrRacingNarrationUncertain
	}
	return message.ID, nil
}
