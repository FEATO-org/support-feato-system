package interfaces

import (
	"strings"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

// 通常の公開投稿の著者は READY の Bot ユーザー。Application ID や Webhook の
// 著者を代用しない。非公開・埋め込み非表示の投稿も結果公開の証明にはならない。
func racingBotPublication(m *discordgo.Message, channel, bot string) bool {
	const hidden = discordgo.MessageFlagsEphemeral | discordgo.MessageFlagsLoading | discordgo.MessageFlagsSuppressEmbeds
	return m != nil && validRacingDiscordID(m.ID) && m.ChannelID == channel && m.Type == discordgo.MessageTypeDefault &&
		m.WebhookID == "" && m.Flags&hidden == 0 && m.Author != nil && m.Author.Bot &&
		validRacingDiscordID(bot) && m.Author.ID == bot
}

// 旧投稿の読取と現在の投稿応答の両方で、保存された着順を最後まで照合する。
// Discord は各埋め込みの両端の空白を取り除く。自分で分割した境界だけを
// 許容し、本文中の空白・空行の除去や着順部分だけの一致は許可しない。
func racingPublicationText(m *discordgo.Message, text string) bool {
	expected := racingNarrationEmbeds(text)
	if m.Content != "" || len(m.Attachments) != 0 || len(expected) == 0 || len(m.Embeds) != len(expected) {
		return false
	}
	for i, embed := range m.Embeds {
		want := expected[i].Description
		if embed == nil || embed.Title != "" || len(embed.Fields) != 0 || embed.Footer != nil ||
			embed.Author != nil || embed.Image != nil || embed.Thumbnail != nil ||
			(embed.Description != want && embed.Description != strings.TrimSpace(want)) {
			return false
		}
	}
	return true
}

// 新規公開は最終本文と操作ボタンを一括反映した Message で確認する。
// Discord が自動採番する行・ボタンの ID は比較しない。
func racingNarrationReceipt(m *discordgo.Message, channel, id, bot, text string, controls []discordgo.MessageComponent) bool {
	if !racingBotPublication(m, channel, bot) || (id != "" && m.ID != id) ||
		!racingPublicationText(m, text) || len(m.Components) != len(controls) {
		return false
	}
	for i, component := range controls {
		want, ok := component.(discordgo.ActionsRow)
		got, row := m.Components[i].(*discordgo.ActionsRow)
		if !ok || !row || got == nil || len(got.Components) != len(want.Components) {
			return false
		}
		for k, item := range want.Components {
			expected, ok := item.(discordgo.Button)
			button, found := got.Components[k].(*discordgo.Button)
			if !ok || !found || button == nil || button.CustomID != expected.CustomID ||
				button.Label != expected.Label || button.Style != expected.Style || button.Disabled != expected.Disabled {
				return false
			}
		}
	}
	return true
}

// 欠損した保存結果の再描画と投稿内容が一致しても、公開完了とはしない。
func racingPublicationReady(card usecase.PublicRacingCard) bool {
	if card.PreActivationSkip || !validRacingPublicRace(card.ID) {
		return false
	}
	if card.Cancelled {
		return card.State == usecase.Cancelled || card.State == usecase.Refunded
	}
	if (card.State != usecase.ResultConfirmed && card.State != usecase.Settled) || card.Result == nil ||
		card.Result.RaceID != card.ID || len(card.Entries) == 0 || len(card.Result.Finish) != len(card.Entries) {
		return false
	}
	_, numbers := narrationStartField(card.Entries)
	if len(numbers) != len(card.Entries) {
		return false
	}
	for i, finish := range card.Result.Finish {
		if finish.Rank != i+1 || finish.Number <= 0 || numbers[finish.HorseID] != finish.Number {
			return false
		}
		delete(numbers, finish.HorseID)
	}
	return true
}
