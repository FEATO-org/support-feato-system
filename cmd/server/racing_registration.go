package main

import (
	"context"
	"log"
	"slices"
	"sync/atomic"
	"time"

	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

// 登録だけを観測し、SDK の再試行設定も呼び出し元が受け取るエラーも変えない。
type loggedRacingRegistrar struct {
	client interfaces.RacingCommandRegistrar
	job    string
}

func (r loggedRacingRegistrar) RegisterRacingCommand(ctx context.Context, guild string, command *discordgo.ApplicationCommand) error {
	started := time.Now()
	err := r.client.RegisterRacingCommand(ctx, guild, command)
	log.Printf("racing job=%s %s", r.job, interfaces.DiscordCommandFields("create", command.Name, time.Since(started), err))
	return err
}

// タイマーと登録先の切替を、金融処理や実際の Gateway 接続なしに検証できるようにする。
type racingRegistration struct {
	client     interfaces.RacingDiscordSession
	admin      *interfaces.RacingAdminDiscord
	allowed    []string
	settings   func(context.Context) (usecase.RacingSettings, error)
	ordinary   *atomic.Pointer[interfaces.RacingDiscord]
	newAdapter func(string) *interfaces.RacingDiscord
}

func (r racingRegistration) run(ctx context.Context, timer interfaces.RacingTimer) {
	admin := loggedRacingRegistrar{client: r.client, job: "admin_registration"}
	public := loggedRacingRegistrar{client: r.client, job: "discord_registration"}
	fallback := r.ordinary.Load()
	adminRegistered := false
	registeredGuild := ""
	timer.Run(ctx, func(task context.Context) error {
		if !adminRegistered {
			if err := r.admin.Register(task, admin); err != nil {
				return err
			}
			adminRegistered = true
			if len(r.allowed) > 0 {
				log.Print("racing job=admin_registration status=ok")
			}
		}
		settings, err := r.settings(task)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("racing job=registration_settings %s", racingFailureFields(err))
			}
			return err
		}
		if settings.GuildID == "" || !slices.Contains(r.allowed, settings.GuildID) {
			r.ordinary.Store(fallback)
			registeredGuild = ""
			return nil
		}
		if settings.GuildID == registeredGuild {
			return nil
		}
		adapter := r.newAdapter(settings.GuildID)
		if err := adapter.Register(task, public); err != nil {
			return err
		}
		r.ordinary.Store(adapter)
		if err := cleanupRacingCommands(task, r.client, r.allowed, settings.GuildID); err != nil {
			return err
		}
		// 公開2件の部分成功、旧スコープ整理の失敗は完了に含めない。
		registeredGuild = settings.GuildID
		log.Print("racing job=discord_registration status=ok")
		return nil
	})
}

// The previous adapter registered only guild-scoped commands. Remove those
// names from other allowed guilds after the current installation is available.
func cleanupRacingCommands(ctx context.Context, client interfaces.RacingDiscordSession, allowed []string, installed string) error {
	listed := false
	for _, guild := range allowed {
		if guild == installed {
			continue
		}
		started := time.Now()
		commands, err := client.Session.ApplicationCommands(client.ApplicationID, guild, discordgo.WithContext(ctx))
		log.Printf("racing job=discord_scope_cleanup %s", interfaces.DiscordCommandFields("list", "race,fgb", time.Since(started), err))
		if err != nil {
			return err
		}
		listed = true
		for _, command := range commands {
			if command == nil || command.Type != discordgo.ChatApplicationCommand || command.Name != "race" && command.Name != "fgb" {
				continue
			}
			started := time.Now()
			err := client.Session.ApplicationCommandDelete(client.ApplicationID, guild, command.ID, discordgo.WithContext(ctx))
			log.Printf("racing job=discord_scope_cleanup %s", interfaces.DiscordCommandFields("delete", command.Name, time.Since(started), err))
			if err != nil {
				return err
			}
		}
	}
	if listed {
		log.Print("racing job=discord_scope_cleanup status=ok")
	}
	return nil
}
