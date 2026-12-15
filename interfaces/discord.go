package interfaces

import (
	"context"
	"log"
	"time"

	"github.com/FEATO-org/support-feato-system/config"
	"github.com/bwmarrin/discordgo"
)

type DiscordInterfaces interface {
	CreateApplicationCommand(ctx context.Context, s *discordgo.Session, applicationID string) error
	AddCommandHandler(s *discordgo.Session, begin BeginDiscordRequest)
	AddComponentHandler(s *discordgo.Session, begin BeginDiscordRequest)
	AddGuildLeaveHandler(s *discordgo.Session, begin BeginDiscordRequest)
	AddMessageHandler(s *discordgo.Session, begin BeginDiscordRequest)
}

type discordInterfaces struct {
	discordCommandInterfaces DiscordCommandInterfaces
	guildIDs                 []string
	discordConfig            config.DiscordConfig
}

// AddComponentHandler implements DiscordInterfaces.
func (di *discordInterfaces) AddComponentHandler(s *discordgo.Session, begin BeginDiscordRequest) {
	s.AddHandler(func(s *discordgo.Session, i *discordgo.InteractionCreate) {
		if i == nil || i.Interaction == nil || i.Type != discordgo.InteractionMessageComponent {
			return
		}
		data, ok := i.Data.(discordgo.MessageComponentInteractionData)
		if ok {
			di.dispatch(begin, s, i, data.CustomID, DiscordCommandInterfaces.BuildMessageComponentHandlers)
		}
	})
}

func NewDiscordInterfaces(discordCommandInterfaces DiscordCommandInterfaces, guildIDs []string, discordConfig config.DiscordConfig) DiscordInterfaces {
	return &discordInterfaces{
		discordCommandInterfaces: discordCommandInterfaces,
		guildIDs:                 guildIDs,
		discordConfig:            discordConfig,
	}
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

func (di *discordInterfaces) CreateApplicationCommand(ctx context.Context, s *discordgo.Session, applicationID string) error {
	commands := di.discordCommandInterfaces.BuildCommands()
	for _, guildID := range di.guildIDs {
		for _, v := range commands {
			if err := ctx.Err(); err != nil {
				return err
			}
			started := time.Now()
			_, err := s.ApplicationCommandCreate(applicationID, guildID, v, discordgo.WithContext(ctx))
			log.Printf("discord job=command_registration %s", DiscordCommandFields("create", v.Name, time.Since(started), err))
			if err != nil {
				return err
			}
		}
	}
	if len(di.guildIDs) > 0 && len(commands) > 0 {
		log.Print("discord job=command_registration status=ok")
	}
	return nil
}

func (di *discordInterfaces) AddCommandHandler(s *discordgo.Session, begin BeginDiscordRequest) {
	s.AddHandler(func(s *discordgo.Session, i *discordgo.InteractionCreate) {
		if data, ok := slashCommandData(i); ok {
			di.dispatch(begin, s, i, data.Name, DiscordCommandInterfaces.BuildCommandHandlers)
		}
	})
}

// BeginDiscordRequest は受付中のみ、処理期限と待機対象から外す関数を返す。
type BeginDiscordRequest func() (context.Context, func(), bool)

type interactionHandlers = map[string]func(*discordgo.Session, *discordgo.InteractionCreate)

// 同時実行中の要求間で context を共有しないよう、要求ごとにアダプターを浅く複製する。
func (di discordCommandInterfaces) WithContext(ctx context.Context) DiscordCommandInterfaces {
	di.ctx = ctx
	return &di
}

func (di *discordInterfaces) dispatch(begin BeginDiscordRequest, s *discordgo.Session, i *discordgo.InteractionCreate, name string, build func(DiscordCommandInterfaces) interactionHandlers) {
	ctx, finish, ok := begin()
	if !ok {
		return
	}
	defer finish()
	if h := build(di.discordCommandInterfaces.WithContext(ctx))[name]; h != nil {
		h(s, i)
	}
}

func margeCommandHandlerMap(baseMap, appendMap map[string]func(s *discordgo.Session, i *discordgo.InteractionCreate)) map[string]func(s *discordgo.Session, i *discordgo.InteractionCreate) {
	marge := map[string]func(s *discordgo.Session, i *discordgo.InteractionCreate){}
	for k, v := range baseMap {
		marge[k] = v
	}
	for k, v := range appendMap {
		marge[k] = v
	}
	return (marge)
}
