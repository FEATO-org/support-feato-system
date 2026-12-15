package interfaces

import (
	"context"
	"log"
	"time"

	"github.com/FEATO-org/support-feato-system/config"
	"github.com/bwmarrin/discordgo"
)

type DiscordInterfaces interface {
	AddGuildLeaveHandler(s *discordgo.Session, begin BeginDiscordRequest)
	AddMessageHandler(s *discordgo.Session, begin BeginDiscordRequest)
}

type discordInterfaces struct {
	discordConfig config.DiscordConfig
}

func NewDiscordInterfaces(discordConfig config.DiscordConfig) DiscordInterfaces {
	return &discordInterfaces{discordConfig: discordConfig}
}

func (di *discordInterfaces) AddMessageHandler(s *discordgo.Session, begin BeginDiscordRequest) {
	s.AddHandler(func(s *discordgo.Session, m *discordgo.MessageCreate) {
		ctx, finish, ok := begin()
		if !ok {
			return
		}
		defer finish()
		if m == nil || m.Message == nil || m.Author == nil || s.State == nil {
			return
		}
		s.State.RLock()
		skip := s.State.User == nil || m.Author.ID == s.State.User.ID
		s.State.RUnlock()
		if skip {
			return
		}
		// If the message is "ping" reply with "Pong!"
		if m.Content == "ping" {
			s.ChannelMessageSend(m.ChannelID, "Pong!", discordgo.WithContext(ctx))
			return
		}

		// If the message is "pong" reply with "Ping!"
		if m.Content == "pong" {
			s.ChannelMessageSend(m.ChannelID, "Ping!", discordgo.WithContext(ctx))
			return
		}
	})
}

func (di *discordInterfaces) AddGuildLeaveHandler(s *discordgo.Session, begin BeginDiscordRequest) {
	s.AddHandler(func(ss *discordgo.Session, event *discordgo.GuildMemberRemove) {
		ctx, finish, ok := begin()
		if !ok {
			return
		}
		defer finish()
		if di.discordConfig.NotifyChannelID == "" || event == nil || event.Member == nil || event.User == nil {
			return
		}
		_, err := ss.ChannelMessageSendEmbed(di.discordConfig.NotifyChannelID, &discordgo.MessageEmbed{
			Title:     event.User.Username + "がサーバーを去りました👋",
			Timestamp: interfaceToString(time.Now().Unix()),
			Color:     0xff00000,
		}, discordgo.WithContext(ctx))
		if err != nil && ctx.Err() == nil {
			log.Printf("discord job=guild_leave %s", discordCommandFailureFields(err))
		}
	})
}

// BeginDiscordRequest は受付中のみ、処理期限と待機対象から外す関数を返す。
type BeginDiscordRequest func() (context.Context, func(), bool)
