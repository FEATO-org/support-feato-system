package interfaces

import (
	"context"
	"crypto/sha256"
	"log"

	"github.com/bwmarrin/discordgo"
)

const commandUnavailable = "処理結果を確認できませんでした。時間をおいても解決しない場合は管理者にご連絡ください。"

type commandReplyState uint8

const (
	replyPending commandReplyState = iota
	replyDeferred
	replyFinished
)

// 通常コマンドは1操作1応答。初回応答か非公開遅延応答の編集だけを許可し、
// 結果不明の場合も初回応答の再送や followup に切り替えない。
type commandRequest struct {
	ctx         context.Context
	session     *discordgo.Session
	interaction *discordgo.Interaction
	data        discordgo.ApplicationCommandInteractionData
	state       commandReplyState
}

func (r *commandRequest) logFailure(class string) {
	// name は登録済みコマンドとの一致を検証済み。入力値、識別子、エラー本文は記録しない。
	ref := sha256.Sum256([]byte(r.interaction.ID))
	log.Printf("discord job=interaction command=%s failure=%s ref=%x", r.data.Name, class, ref[:6])
}

func (r *commandRequest) fail(class, text string) {
	r.logFailure(class)
	r.reply(text, true)
}

func (r *commandRequest) initial(kind discordgo.InteractionResponseType, text string, private bool) bool {
	if r.state != replyPending {
		r.logFailure("response_state")
		return false
	}
	r.state = replyFinished
	data := &discordgo.InteractionResponseData{Content: text, AllowedMentions: &discordgo.MessageAllowedMentions{}}
	if private {
		data.Flags = discordgo.MessageFlagsEphemeral
	}
	err := r.session.InteractionRespond(r.interaction, &discordgo.InteractionResponse{Type: kind, Data: data},
		discordgo.WithContext(r.ctx), discordgo.WithRestRetries(0), discordgo.WithRetryOnRatelimit(false))
	if err != nil {
		r.logFailure("response_initial")
		return false
	}
	return true
}

func (r *commandRequest) deferPrivate() bool {
	if !r.initial(discordgo.InteractionResponseDeferredChannelMessageWithSource, "", true) {
		return false
	}
	r.state = replyDeferred
	return true
}

func (r *commandRequest) reply(text string, private bool) {
	if r.state != replyDeferred {
		r.initial(discordgo.InteractionResponseChannelMessageWithSource, text, private)
		return
	}
	r.state = replyFinished
	_, err := r.session.InteractionResponseEdit(r.interaction, &discordgo.WebhookEdit{
		Content: &text, AllowedMentions: &discordgo.MessageAllowedMentions{},
	}, discordgo.WithContext(r.ctx), discordgo.WithRestRetries(0), discordgo.WithRetryOnRatelimit(false))
	if err != nil {
		r.logFailure("response_edit")
	}
}
