package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type EEWSender interface {
	ChannelMessageSendComplex(string, *discordgo.MessageSend, ...discordgo.RequestOption) (*discordgo.Message, error)
	ChannelMessageEditComplex(*discordgo.MessageEdit, ...discordgo.RequestOption) (*discordgo.Message, error)
}
type EEWDiscordNotifier struct {
	sender  EEWSender
	channel string
}

func NewEEWDiscordNotifier(sender EEWSender, channel string) *EEWDiscordNotifier {
	return &EEWDiscordNotifier{sender: sender, channel: channel}
}

// SDK 内の 429 待機は time.Sleep で取り消せない。明確なレート制限だけは
// 同じ通知の期限内で Retry-After を待ち、結果不明のエラーは再送しない。
func notifyEEW(ctx context.Context, send func(...discordgo.RequestOption) (*discordgo.Message, error)) (*discordgo.Message, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		msg, err := send(discordgo.WithContext(ctx), discordgo.WithRetryOnRatelimit(false))
		var limit *discordgo.RateLimitError
		if !errors.As(err, &limit) || limit == nil || limit.RateLimit == nil || limit.TooManyRequests == nil || limit.RetryAfter <= 0 {
			return msg, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(limit.RetryAfter):
		}
	}
}

func (n *EEWDiscordNotifier) Send(ctx context.Context, m usecase.EEWEvent, kind string, issue time.Time) (usecase.EEWMessageRef, error) {
	msg, err := notifyEEW(ctx, func(options ...discordgo.RequestOption) (*discordgo.Message, error) {
		return n.sender.ChannelMessageSendComplex(n.channel, &discordgo.MessageSend{
			Embeds:          []*discordgo.MessageEmbed{makeEmbed(m, kind, issue)},
			AllowedMentions: &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}},
		}, options...)
	})
	if err != nil {
		return usecase.EEWMessageRef{}, err
	}
	if msg == nil || msg.ID == "" {
		return usecase.EEWMessageRef{}, errors.New("missing EEW message reference")
	}
	return usecase.EEWMessageRef{ID: msg.ID, Channel: n.channel}, nil
}

func (n *EEWDiscordNotifier) Edit(ctx context.Context, ref usecase.EEWMessageRef, m usecase.EEWEvent, kind string, issue time.Time) error {
	embeds := []*discordgo.MessageEmbed{makeEmbed(m, kind, issue)}
	_, err := notifyEEW(ctx, func(options ...discordgo.RequestOption) (*discordgo.Message, error) {
		return n.sender.ChannelMessageEditComplex(&discordgo.MessageEdit{
			ID: ref.ID, Channel: ref.Channel, Embeds: &embeds,
			AllowedMentions: &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}},
		}, options...)
	})
	var rest *discordgo.RESTError
	if errors.As(err, &rest) && rest != nil && rest.Response != nil && rest.Response.StatusCode == http.StatusNotFound && rest.Message != nil && rest.Message.Code == 10008 {
		return usecase.ErrEEWMessageNotFound
	}
	return err
}

func makeEmbed(m usecase.EEWEvent, kind string, issue time.Time) *discordgo.MessageEmbed {
	title := "緊急地震速報（警報）"
	description := ""
	if m.Test {
		title = "【訓練・テスト】" + title
		description = "これはテスト情報です。実際の緊急地震速報ではありません。\n"
	}
	title += "（" + kind + "）"
	fields := []*discordgo.MessageEmbedField{{Name: "イベントID", Value: m.Issue.EventID, Inline: true}, {Name: "報番号", Value: m.Issue.Serial, Inline: true}, {Name: "発表時刻", Value: m.Issue.Time, Inline: true}}
	if m.Earthquake != nil {
		h := m.Earthquake.Hypocenter
		if h.Name != "" {
			fields = append(fields, &discordgo.MessageEmbedField{Name: "震源地", Value: h.Name, Inline: true})
		}
		if h.Magnitude != nil && *h.Magnitude >= 0 {
			fields = append(fields, &discordgo.MessageEmbedField{Name: "マグニチュード", Value: fmt.Sprintf("%.1f", *h.Magnitude), Inline: true})
		}
		if h.Depth != nil && *h.Depth >= 0 {
			fields = append(fields, &discordgo.MessageEmbedField{Name: "深さ", Value: fmt.Sprintf("%.0f km", *h.Depth), Inline: true})
		}
	}
	max := -1
	for _, a := range m.Areas {
		if a.ScaleTo != nil && int(*a.ScaleTo) > max {
			max = int(*a.ScaleTo)
		}
	}
	scales := map[int]string{0: "0", 10: "1", 20: "2", 30: "3", 40: "4", 45: "5弱", 50: "5強", 55: "6弱", 60: "6強", 70: "7", 99: "程度以上"}
	if v, ok := scales[max]; ok {
		fields = append(fields, &discordgo.MessageEmbedField{Name: "予想最大震度（上限）", Value: strings.TrimSpace(v), Inline: true})
	}
	return &discordgo.MessageEmbed{Title: title, Description: description, Fields: fields, Timestamp: issue.UTC().Format(time.RFC3339), Color: 0xffff00, Provider: &discordgo.MessageEmbedProvider{Name: "P2P 地震情報", URL: "https://www.p2pquake.net/app/web/"}}
}
