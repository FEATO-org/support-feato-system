package interfaces

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

var errRacingTipRejected = errors.New("racing tip rejected")

type racingTipStore interface {
	BeginRacingTip(context.Context, usecase.RacingDeliveryJob, string) (usecase.RacingTipDelivery, error)
}

type racingTipClient interface {
	SendRacingTip(context.Context, string, usecase.RacingTipMessage) (string, error)
	VerifyRacingTip(context.Context, string, string, string, usecase.RacingTipDelivery) (time.Time, error)
}

func (w *RacingDeliveryWorker) deliverTip(ctx context.Context, j usecase.RacingDeliveryJob) error {
	store, ok := w.Store.(racingTipStore)
	client, valid := w.Client.(racingTipClient)
	if !ok || !valid || !validRacingDiscordID(w.Guild) || !validRacingDiscordID(j.Destination) {
		return ErrRacingDeliveryPermission
	}
	if j.SendUncertain {
		if j.MessageID == "" {
			return ErrRacingNarrationUncertain
		}
		// 管理者の既送信 ID は照合限定。失敗しても送信・編集・保留解除はしない。
		proof, err := store.BeginRacingTip(ctx, j, w.Guild)
		if err != nil {
			return err
		}
		posted, err := client.VerifyRacingTip(ctx, w.Guild, j.Destination, j.MessageID, proof)
		if err != nil {
			return err
		}
		j.SendUncertain, j.NoticePublished, j.PublishedAt = false, true, posted
		return w.Store.Checkpoint(ctx, j)
	}
	if j.MessageID != "" {
		return ErrRacingNarrationUncertain
	}
	if !w.Messages || j.Destination != w.Channel {
		return usecase.ErrDeliveryOutOfScope
	}
	if w.ValidateMessage == nil {
		return ErrRacingDeliveryPermission
	}
	if err := w.ValidateMessage(ctx, w.Guild, j.Destination); err != nil {
		return err
	}
	started := time.Now()
	tip, err := store.BeginRacingTip(ctx, j, w.Guild)
	if err != nil {
		return err
	}
	// ローカルの時刻そのものではなく、DB が示す残り時間と単調時計を使う。
	sendCtx, cancel := context.WithDeadline(ctx, started.Add(tip.Remaining))
	defer cancel()
	if sendCtx.Err() != nil {
		err = usecase.ErrDeliveryDeadline
	} else {
		var id string
		id, err = client.SendRacingTip(sendCtx, j.Destination, tip.Message)
		if err == nil {
			if !validRacingDiscordID(id) {
				return ErrRacingNarrationUncertain
			}
			j.MessageID, j.NoticePublished = id, true
			return w.Store.Checkpoint(ctx, j)
		}
	}
	// 応答喪失・5xx・タイムアウトは不明として保留。拒否が明白な場合だけ intent を解く。
	var limited *racingRateLimit
	if !errors.Is(err, usecase.ErrDeliveryDeadline) && !errors.Is(err, ErrRacingDeliveryPermission) &&
		!errors.Is(err, errRacingTipRejected) && !errors.Is(err, ErrRacingDiscordRateLimit) && !errors.As(err, &limited) {
		return ErrRacingNarrationUncertain
	}
	if e := w.Store.Checkpoint(ctx, j); e != nil {
		return e
	}
	return err
}

func racingTipEmbed(m usecase.RacingTipMessage) *discordgo.MessageEmbed {
	return &discordgo.MessageEmbed{
		Author: &discordgo.MessageEmbedAuthor{Name: m.Header},
		Title:  m.Title, Description: m.Body, Footer: &discordgo.MessageEmbedFooter{Text: m.Footer},
	}
}

func (s RacingDiscordSession) SendRacingTip(ctx context.Context, channel string, tip usecase.RacingTipMessage) (string, error) {
	message := &discordgo.MessageSend{Embeds: []*discordgo.MessageEmbed{racingTipEmbed(tip)}, AllowedMentions: racingMentions()}
	sent, err := s.Session.ChannelMessageSendComplex(channel, message, discordgo.WithContext(ctx),
		discordgo.WithRetryOnRatelimit(false), discordgo.WithRestRetries(0))
	if err != nil {
		// 入力の明示的な拒否は未送信。5xx・応答欠損とは区別して番号を保留しない。
		var rest *discordgo.RESTError
		if errors.As(err, &rest) && rest.Response != nil {
			switch rest.Response.StatusCode {
			case http.StatusBadRequest:
				return "", errRacingTipRejected
			case http.StatusUnauthorized:
				return "", ErrRacingDeliveryPermission
			}
		}
		return "", narrationAPIError(err, true)
	}
	if sent == nil || sent.ChannelID != channel || !validRacingDiscordID(sent.ID) {
		return "", ErrRacingNarrationUncertain
	}
	return sent.ID, nil
}

// 過去の同番号を誤って採用しないよう、元チャンネル・投稿者・日付・全文を一致させる。
func (s RacingDiscordSession) VerifyRacingTip(ctx context.Context, guild, channel, id string, tip usecase.RacingTipDelivery) (time.Time, error) {
	if !validRacingDiscordID(s.BotUserID) || !validRacingDiscordID(id) {
		return time.Time{}, ErrRacingDeliveryPermission
	}
	opts := []discordgo.RequestOption{discordgo.WithContext(ctx), discordgo.WithRetryOnRatelimit(false), discordgo.WithRestRetries(0)}
	ch, err := s.Session.Channel(channel, opts...)
	if err != nil {
		return time.Time{}, narrationAPIError(err, false)
	}
	if ch == nil || ch.ID != channel || ch.GuildID != guild || ch.Type != discordgo.ChannelTypeGuildText {
		return time.Time{}, ErrRacingDeliveryPermission
	}
	m, err := s.Session.ChannelMessage(channel, id, opts...)
	if err != nil {
		return time.Time{}, narrationAPIError(err, false)
	}
	if m == nil || m.ID != id || m.ChannelID != channel || m.Author == nil || !m.Author.Bot || m.Author.ID != s.BotUserID ||
		m.WebhookID != "" || m.Content != "" || len(m.Embeds) != 1 || m.Timestamp.Before(tip.Slot) ||
		!m.Timestamp.Before(tip.Slot.Add(usecase.RacingTipWindow)) {
		return time.Time{}, ErrRacingNarrationUncertain
	}
	e := m.Embeds[0]
	if e == nil || e.Author == nil || e.Footer == nil || len(e.Fields) != 0 || e.Author.Name != tip.Message.Header ||
		e.Title != tip.Message.Title || e.Description != tip.Message.Body || e.Footer.Text != tip.Message.Footer {
		return time.Time{}, ErrRacingNarrationUncertain
	}
	return m.Timestamp, nil
}
