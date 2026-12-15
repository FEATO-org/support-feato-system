package main

import (
	"context"
	"errors"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/FEATO-org/support-feato-system/config"
	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type racingCommands struct {
	client     interfaces.RacingDiscordSession
	admin      *interfaces.RacingAdminDiscord
	allowed    []string
	settings   func(context.Context) (usecase.RacingSettings, error)
	newAdapter func(string) *interfaces.RacingDiscord
}

// API の登録状態は認可の根拠にしない。移行中の旧投稿・確認ボタンも対象。
// 初回応答の時間を残し、設定を確認できない要求は未設定のアダプターで拒否する。
func (r racingCommands) interact(ctx context.Context, _ *discordgo.Session, i *discordgo.InteractionCreate) {
	handled, err := r.admin.Handle(ctx, r.client, i)
	if !handled {
		guild := ""
		if slices.Contains(r.allowed, i.GuildID) {
			check, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
			current, readErr := r.settings(check)
			if readErr == nil && check.Err() == nil && current.GuildID == i.GuildID {
				guild = current.GuildID
			}
			cancel()
		}
		handled, err = r.newAdapter(guild).Handle(ctx, r.client, i)
	}
	if handled && err != nil && ctx.Err() == nil {
		log.Printf("racing job=interaction_response %s", racingFailureFields(err))
	}
}

type commandKey struct {
	kind discordgo.ApplicationCommandType
	name string
}

func keyOf(c *discordgo.ApplicationCommand) commandKey { return commandKey{c.Type, c.Name} }

type commandRegistry struct {
	handlers  map[commandKey]func(context.Context, *discordgo.Session, *discordgo.InteractionCreate)
	core, all []*discordgo.ApplicationCommand
}

var errRegistry = errors.New("invalid command registry")

func validOptions(options []*discordgo.ApplicationCommandOption, depth int) bool {
	if len(options) > 25 || (len(options) > 0 && depth > 3) {
		return false
	}
	names := make(map[string]bool, len(options))
	for _, opt := range options {
		if opt == nil || strings.TrimSpace(opt.Name) == "" || names[opt.Name] || strings.TrimSpace(opt.Description) == "" ||
			opt.Type < discordgo.ApplicationCommandOptionSubCommand || opt.Type > discordgo.ApplicationCommandOptionAttachment ||
			!validOptions(opt.Options, depth+1) {
			return false
		}
		names[opt.Name] = true
		for _, choice := range opt.Choices {
			if choice == nil || choice.Name == "" || choice.Value == nil {
				return false
			}
		}
	}
	return true
}

// READY 時に一度構築し、以後は同期と Interaction から読み取るだけ。
// この Bot は slash のみを管理する。別種別の同名コマンドは所有しない。
func buildRegistry(entries []interfaces.DiscordCommand) (*commandRegistry, error) {
	reg := &commandRegistry{handlers: make(map[commandKey]func(context.Context, *discordgo.Session, *discordgo.InteractionCreate))}
	for _, entry := range entries {
		d := entry.Definition
		if d == nil || d.Type != discordgo.ChatApplicationCommand || d.Name == "" || strings.TrimSpace(d.Name) != d.Name ||
			strings.TrimSpace(d.Description) == "" || entry.Handle == nil || reg.handlers[keyOf(d)] != nil || !validOptions(d.Options, 1) {
			return nil, errRegistry
		}
		if (d.Name == "race" || d.Name == "race-admin" || d.Name == "fgb") && len(d.Options) == 0 {
			return nil, errRegistry
		}
		reg.handlers[keyOf(d)] = entry.Handle
		// サーバーが付与する欄だけを外す。権限やネストした options は保持する。
		dto := *d
		dto.ID, dto.ApplicationID, dto.GuildID, dto.Version = "", "", "", ""
		reg.all = append(reg.all, &dto)
	}
	// 通常・管理だけのリストを誤って公開先へ送ることも拒否する。
	for _, name := range []string{"dice", "generate-character", "create-system-user", "race-admin", "race", "fgb"} {
		if reg.handlers[commandKey{discordgo.ChatApplicationCommand, name}] == nil {
			return nil, errRegistry
		}
	}
	slices.SortFunc(reg.all, func(a, b *discordgo.ApplicationCommand) int { return strings.Compare(a.Name, b.Name) })
	for _, d := range reg.all {
		if d.Name != "race" && d.Name != "fgb" {
			reg.core = append(reg.core, d)
		}
	}
	return reg, nil
}

func (r *commandRegistry) dispatch(routes racingCommands, begin interfaces.BeginDiscordRequest) func(*discordgo.Session, *discordgo.InteractionCreate) {
	return func(s *discordgo.Session, i *discordgo.InteractionCreate) {
		if i == nil || i.Interaction == nil || i.AppID != routes.client.ApplicationID {
			return
		}
		handle := routes.interact
		switch i.Type {
		case discordgo.InteractionApplicationCommand:
			data, ok := i.Data.(discordgo.ApplicationCommandInteractionData)
			if !ok {
				return
			}
			handle = r.handlers[commandKey{data.CommandType, data.Name}]
			if handle == nil {
				return
			}
		case discordgo.InteractionMessageComponent, discordgo.InteractionModalSubmit:
			// CustomID は Application Command と別の名前空間。従来の検証に渡す。
		default:
			return
		}
		ctx, finish, ok := begin()
		if !ok {
			return
		}
		defer finish()
		handle(ctx, s, i)
	}
}

func (r racingCommands) entries(ordinary []interfaces.DiscordCommand) []interfaces.DiscordCommand {
	entries := slices.Clone(ordinary)
	for _, d := range append(interfaces.RacingDiscordCommands(), interfaces.RacingAdminCommand()) {
		entries = append(entries, interfaces.DiscordCommand{Definition: d, Handle: r.interact})
	}
	return entries
}

func newCommandOwner(cfg config.DiscordSettings, entries []interfaces.DiscordCommand, routes racingCommands, begin interfaces.BeginDiscordRequest, timer interfaces.RacingTimer) commandOwner {
	disabled := func(reason string) commandOwner {
		return commandOwner{run: func(context.Context) { log.Printf("discord job=command_sync status=disabled reason=%s", reason) }}
	}
	if len(cfg.GuildIDs) == 0 {
		return disabled("no_guilds")
	}
	if routes.client.Session == nil || !config.ValidDiscordID(routes.client.ApplicationID) || !slices.Equal(cfg.GuildIDs, routes.allowed) {
		return disabled("invalid_scope")
	}
	for _, guild := range cfg.GuildIDs {
		if !config.ValidDiscordID(guild) {
			return disabled("invalid_scope")
		}
	}
	syncer := &commandSync{client: routes.client, allowed: cfg.GuildIDs, settings: routes.settings,
		applied: make(map[string][]commandReceipt)}
	prepare := func() {
		if routes.admin == nil || routes.newAdapter == nil || routes.settings == nil {
			return
		}
		reg, err := buildRegistry(routes.entries(entries))
		if err == nil {
			routes.client.Session.AddHandler(reg.dispatch(routes, begin))
			syncer.registry = reg
		}
	}
	// 通常は受付開始前に準備完了。不完全なら API は呼ばず同じタイマーで再検証する。
	prepare()
	return commandOwner{
		run: func(ctx context.Context) {
			timer.Run(ctx, func(task context.Context) error {
				if syncer.registry == nil {
					prepare()
					if syncer.registry == nil {
						log.Print("discord job=command_sync failure=invalid_registry")
						return errRegistry
					}
				}
				return syncer.reconcile(task)
			})
		},
		cleanup: syncer.cleanupPolicy(cfg),
	}
}
