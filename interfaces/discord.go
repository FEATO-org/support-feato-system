package interfaces

import (
	"log"
	"time"

	"github.com/FEATO-org/support-feato-system/config"
	"github.com/bwmarrin/discordgo"
)

type DiscordInterfaces interface {
	CreateApplicationCommand(s *discordgo.Session)
	AddCommandHandler(s *discordgo.Session)
	AddComponentHandler(s *discordgo.Session)
	AddGuildLeaveHandler(s *discordgo.Session)
	AddMessageHandler(s *discordgo.Session)
	DeleteApplicationCommands(s *discordgo.Session)
}

type discordInterfaces struct {
	discordCommandInterfaces DiscordCommandInterfaces
	guildIDs                 []string
	commands                 map[string][]*discordgo.ApplicationCommand
	discordConfig            config.DiscordConfig
}

// AddComponentHandler implements DiscordInterfaces.
func (di *discordInterfaces) AddComponentHandler(s *discordgo.Session) {
	componentHandlers := di.discordCommandInterfaces.BuildMessageComponentHandlers()
	s.AddHandler(func(s *discordgo.Session, i *discordgo.InteractionCreate) {
		if i == nil || i.Interaction == nil || i.Type != discordgo.InteractionMessageComponent {
			return
		}
		data, ok := i.Data.(discordgo.MessageComponentInteractionData)
		if ok {
			if h := componentHandlers[data.CustomID]; h != nil {
				h(s, i)
			}
		}
	})
}

func NewDiscordInterfaces(discordCommandInterfaces DiscordCommandInterfaces, guildIDs []string, discordConfig config.DiscordConfig) DiscordInterfaces {
	return &discordInterfaces{
		discordCommandInterfaces: discordCommandInterfaces,
		guildIDs:                 guildIDs,
		commands:                 map[string][]*discordgo.ApplicationCommand{},
		discordConfig:            discordConfig,
	}
}

func (di *discordInterfaces) AddMessageHandler(s *discordgo.Session) {
	s.AddHandler(func(s *discordgo.Session, m *discordgo.MessageCreate) {
		if m.Author.ID == s.State.User.ID {
			return
		}
		// If the message is "ping" reply with "Pong!"
		if m.Content == "ping" {
			s.ChannelMessageSend(m.ChannelID, "Pong!")
			return
		}

		// If the message is "pong" reply with "Ping!"
		if m.Content == "pong" {
			s.ChannelMessageSend(m.ChannelID, "Ping!")
			return
		}
	})
}

func (di *discordInterfaces) AddGuildLeaveHandler(s *discordgo.Session) {
	s.AddHandler(func(ss *discordgo.Session, event *discordgo.GuildMemberRemove) {
		_, err := ss.ChannelMessageSendEmbed(di.discordConfig.NotifyChannelID, &discordgo.MessageEmbed{
			Title:     event.User.Username + "がサーバーを去りました👋",
			Timestamp: interfaceToString(time.Now().Unix()),
			Color:     0xff00000,
		})
		if err != nil {
			log.Println(err)
		}
	})
}

func (di *discordInterfaces) CreateApplicationCommand(s *discordgo.Session) {
	commands := di.discordCommandInterfaces.BuildCommands()
	for _, guildID := range di.guildIDs {
		registeredCommands := make([]*discordgo.ApplicationCommand, len(commands))
		for i, v := range commands {
			started := time.Now()
			cmd, err := s.ApplicationCommandCreate(s.State.User.ID, guildID, v)
			fields := DiscordCommandFields("create", v.Name, time.Since(started), err)
			if err != nil {
				// 既存の fail-fast は維持し、panic の値にも API 応答を含めない。
				log.Panicf("discord job=command_registration %s", fields)
			}
			log.Printf("discord job=command_registration %s", fields)
			registeredCommands[i] = cmd
		}
		di.commands[guildID] = registeredCommands
	}
	if len(di.guildIDs) > 0 && len(commands) > 0 {
		log.Print("discord job=command_registration status=ok")
	}
}

func (di *discordInterfaces) AddCommandHandler(s *discordgo.Session) {
	commandHandlers := di.discordCommandInterfaces.BuildCommandHandlers()
	s.AddHandler(func(s *discordgo.Session, i *discordgo.InteractionCreate) {
		if data, ok := slashCommandData(i); ok {
			if h := commandHandlers[data.Name]; h != nil {
				h(s, i)
			}
		}
	})
}

func (di *discordInterfaces) DeleteApplicationCommands(s *discordgo.Session) {
	guilds := s.State.Guilds
	for _, guild := range guilds {
		commands, err := s.ApplicationCommands(s.State.Application.ID, guild.ID)
		if err != nil {
			log.Panicf("Failed to get Application Commands: '%v' on '%v", err, guild.Name)
		}
		for _, command := range commands {
			err = s.ApplicationCommandDelete(s.State.Application.ID, guild.ID, command.ID)
			if err != nil {
				log.Panicf("Cannot delete '%v' on '%v' command: %v", command.Name, guild.Name, err)
			}
		}

	}
	log.Println("Completed application command delete.")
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
