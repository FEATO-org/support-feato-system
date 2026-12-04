package interfaces

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type racingDeliveryReader interface {
	Card(context.Context, string) (usecase.PublicRacingCard, error)
	WeeklyFor(context.Context, string) (usecase.RacingWeekly, error)
	Account(context.Context, string) (usecase.FinanceAccount, error)
}

type RacingDeliveryWorker struct {
	Store                 usecase.RacingDeliveryStore
	Reader                racingDeliveryReader
	Client                RacingNarrationClient
	Roles                 *RacingRoleSync
	Channel, Guild        string
	Messages, RoleEnabled bool
	Timeout               time.Duration
}

func (w *RacingDeliveryWorker) RunOnce(ctx context.Context) error {
	role := ""
	if w.Roles != nil {
		role = w.Roles.RoleID
	}
	if err := w.Store.Reconcile(ctx, w.Channel, w.Guild, role, w.Messages, w.RoleEnabled); err != nil {
		return err
	}
	// A single worker loop bounds concurrent calls. Multiple replicas can claim
	// different jobs, but the DB lease and send-intent protect each message.
	for count := 0; count < 32; count++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		var messageChannel, roleGuild string
		if w.Messages {
			messageChannel = w.Channel
		}
		if w.RoleEnabled {
			roleGuild = w.Guild
		}
		j, ok, err := w.Store.Claim(ctx, 2*time.Minute, messageChannel, roleGuild, role)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		timeout := w.Timeout
		if timeout <= 0 || timeout > time.Minute {
			timeout = time.Minute
		}
		workCtx, cancel := context.WithTimeout(ctx, timeout)
		err = w.deliver(workCtx, j)
		cancel()
		kind := ""
		if err != nil {
			kind = deliveryFailure(err, j.Attempts)
		}
		delay := deliveryBackoff(j.Attempts)
		if err = w.Store.Finish(ctx, j, kind, delay); err != nil {
			return err
		}
	}
	return nil
}

func deliveryBackoff(attempt int) time.Duration {
	if attempt > 8 {
		attempt = 8
	}
	if attempt < 1 {
		attempt = 1
	}
	delay := time.Second * time.Duration(1<<uint(attempt))
	var jitter [2]byte
	if _, err := rand.Read(jitter[:]); err == nil {
		delay += time.Duration(binary.BigEndian.Uint16(jitter[:])%1000) * time.Millisecond
	}
	return delay
}
func deliveryFailure(err error, attempt int) string {
	if errors.Is(err, ErrRacingNarrationUncertain) {
		return "uncertain"
	}
	if errors.Is(err, ErrRacingNarrationMissing) {
		return "message_missing"
	}
	if errors.Is(err, ErrRacingDeliveryPermission) || errors.Is(err, ErrRacingRolePermission) {
		return "permission"
	}
	if errors.Is(err, ErrRacingRoleUnsafe) {
		return "role_unsafe"
	}
	if errors.Is(err, ErrRacingDiscordMemberMissing) {
		return "member_missing"
	}
	if attempt >= 10 {
		return "permanent"
	}
	var limited *racingRateLimit
	if errors.As(err, &limited) || errors.Is(err, ErrRacingDiscordRateLimit) {
		return "rate_limit"
	}
	if errors.Is(err, ErrRacingDiscordServer) {
		return "server_error"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return "transient"
}

func (w *RacingDeliveryWorker) deliver(ctx context.Context, j usecase.RacingDeliveryJob) error {
	if j.Kind == "role" {
		if !w.RoleEnabled || w.Roles == nil || j.Destination != w.Guild {
			return ErrRacingRoleUnsafe
		}
		before, err := w.Reader.Account(ctx, j.Subject)
		if err != nil {
			return err
		}
		if err = w.Roles.Sync(ctx, w.Guild, j.Subject); err != nil {
			return err
		}
		after, err := w.Reader.Account(ctx, j.Subject)
		if err != nil {
			return err
		}
		if before.Joined != after.Joined || before.Role.Desired != after.Role.Desired {
			return w.Roles.Sync(ctx, w.Guild, j.Subject)
		}
		return nil
	}
	if !w.Messages || j.Destination != w.Channel {
		return usecase.ErrFinanceState
	}
	channelReader, ok := w.Client.(interface {
		Channels(context.Context, string) ([]*discordgo.Channel, error)
	})
	if !ok || !validRacingDiscordID(w.Guild) || !validRacingDiscordID(w.Channel) {
		return ErrRacingRoleUnsafe
	}
	channels, err := channelReader.Channels(ctx, w.Guild)
	if err != nil {
		return err
	}
	found := false
	for _, channel := range channels {
		if channel != nil && channel.ID == w.Channel && channel.GuildID == w.Guild {
			found = true
			break
		}
	}
	if !found {
		return ErrRacingRoleUnsafe
	}
	if j.SendUncertain && j.MessageID == "" {
		return ErrRacingNarrationUncertain
	}
	if j.Kind == "result" {
		card, err := w.Reader.Card(ctx, j.Subject)
		if err != nil {
			return err
		}
		if time.Since(card.Scheduled) > 2*time.Minute && j.MessageID != "" {
			if err := w.Client.EditRacingMessage(ctx, w.Channel, j.MessageID, limitRacingText(racingResult(card))); err != nil {
				return err
			}
			return nil
		}
		narrator := RacingNarrator{Reader: w.Reader, Client: w.Client, Channel: w.Channel, Summary: time.Since(card.Scheduled) > 2*time.Minute,
			Checkpoint: func(ctx context.Context, p RacingNarrationProgress) error {
				j.MessageID = p.MessageID
				j.Stage = p.NextStage
				j.SendUncertain = p.SendUncertain
				return w.Store.Checkpoint(ctx, j)
			}}
		_, err = narrator.Narrate(ctx, j.Subject, RacingNarrationProgress{RaceID: j.Subject, Channel: w.Channel, MessageID: j.MessageID, NextStage: j.Stage, SendUncertain: j.SendUncertain})
		return err
	}
	var content string
	switch j.Kind {
	case "open":
		card, err := w.Reader.Card(ctx, j.Subject)
		if err != nil {
			return err
		}
		if card.State != usecase.BettingOpen {
			return nil
		}
		content = racingCard(card)
	case "weekly":
		report, err := w.Reader.WeeklyFor(ctx, j.Subject)
		if err != nil {
			return err
		}
		content = fmt.Sprintf("**FGB週間報告（JST %s〜%s前）**\n成立・精算済み %d競走｜精算待ち %d", report.Period.From.Format("2006/01/02"), report.Period.To.Format("2006/01/02"), report.Completed, report.AwaitingSettlement)
		if t := report.PublicFinance; t != nil {
			content += fmt.Sprintf("\n購入 %d件｜賭金 %d F$｜払戻 %d F$｜ROI %s", t.Bets, t.Stake, t.Payout, racingRate(t.ROI))
		} else {
			content += "\n公開できる購入集計はありません（購入者5人以上の場合に表示）。"
		}
	default:
		return usecase.ErrFinanceState
	}
	if j.MessageID != "" {
		return w.Client.EditRacingMessage(ctx, w.Channel, j.MessageID, limitRacingText(content))
	}
	j.SendUncertain = true
	if err := w.Store.Checkpoint(ctx, j); err != nil {
		return err
	}
	id, err := w.Client.SendRacingMessage(ctx, w.Channel, limitRacingText(content))
	if err != nil {
		if !errors.Is(err, ErrRacingNarrationUncertain) {
			j.SendUncertain = false
			if e := w.Store.Checkpoint(ctx, j); e != nil {
				return e
			}
		}
		return err
	}
	if id == "" {
		return ErrRacingNarrationUncertain
	}
	j.MessageID = id
	j.SendUncertain = false
	return w.Store.Checkpoint(ctx, j)
}
