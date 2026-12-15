package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/FEATO-org/support-feato-system/config"
	"github.com/FEATO-org/support-feato-system/infrastructure"
	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

func main() {
	log.SetFlags(log.Llongfile)
	if err := run(); err != nil {
		log.Printf("server stopped: %v", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return runServer(ctx, os.Getenv)
}

func runServer(ctx context.Context, getenv func(string) string) error {
	settings, err := config.LoadDiscordSettings(getenv)
	if err != nil {
		return err
	}
	// Bot の必須値の検証は CLI・マイグレーターの接続方法に影響させない。
	dbEnv := make(map[string]string)
	for _, key := range []string{"DBUSER", "DBHOST", "DBPASSWORD", "DBPASSWORD_FILE"} {
		dbEnv[key] = getenv(key)
	}
	if strings.TrimSpace(dbEnv["DBUSER"]) == "" || strings.TrimSpace(dbEnv["DBHOST"]) == "" {
		return errors.New("DBUSER and DBHOST are required")
	}
	db, err := config.NewDBWithEnv(func(k string) string { return dbEnv[k] })
	if err != nil {
		return err
	}
	return newServer(db, settings, config.DefaultRacingOperationsConfig(), *config.NewP2PEarthquake()).serve(ctx)
}

func ordinaryDiscord(ctx context.Context, dbtx *sql.DB, guildIDList []string, discordConfig *config.DiscordConfig) interfaces.DiscordInterfaces {
	dice := usecase.NewDice()
	character := usecase.NewCharacter(infrastructure.NewCharacterGenerator())
	systemUser := usecase.NewSystemUser(infrastructure.NewSystemUserRepository(dbtx))

	discordCommandInterfaces := interfaces.NewDiscordCommandInterfaces(ctx, dice, character, systemUser, guildIDList...)

	discordInterfaces := interfaces.NewDiscordInterfaces(discordCommandInterfaces, guildIDList, *discordConfig)
	return discordInterfaces
}

func newServer(db *sql.DB, settings config.DiscordSettings, racing config.RacingOperationsConfig, p2p config.P2PEarthquake) *server {
	store := infrastructure.NewRacingFinanceRepository(db)
	finance := usecase.NewRacingFinance(store)
	ops := usecase.NewRacingOperations(store, finance)

	return &server{
		db: db, shutdownLimit: 8 * time.Second, retryDelay: 15 * time.Second,
		mode: settings.AppMode, cleanupEnabled: settings.DeleteCommandsOnShutdown,
		newGateway: func(ctx context.Context) (*gateway, error) {
			return newDiscordGateway(ctx, settings.Token)
		},
		startFinance: func(ctx context.Context, workers *sync.WaitGroup) {
			startRacingFinance(ctx, workers, ops, racing)
		},
		startDiscord: func(ctx context.Context, workers *sync.WaitGroup, dg *discordgo.Session, id botIdentity, begin interfaces.BeginDiscordRequest) commandOwner {
			ordinary := ordinaryDiscord(ctx, db, settings.GuildIDs, &settings.DiscordConfig)
			ordinary.AddCommandHandler(dg, begin)
			ordinary.AddComponentHandler(dg, begin)
			ordinary.AddMessageHandler(dg, begin)
			ordinary.AddGuildLeaveHandler(dg, begin)
			registration := startRacingDiscord(ctx, workers, db, dg, id, begin, settings.GuildIDs, racing, store, ops, finance)
			startEEW(ctx, workers, dg, settings.NotifyChannelID, p2p)
			return legacyCommandOwner(ordinary, registration, racing)
		},
	}
}

func startEEW(ctx context.Context, workers *sync.WaitGroup, dg *discordgo.Session, channel string, cfg config.P2PEarthquake) {
	if channel == "" {
		log.Print("discord job=notifications status=disabled reason=no_channel")
		return
	}
	notifier := infrastructure.NewEEWDiscordNotifier(dg, channel)
	receiver := interfaces.NewP2PEarthquakeInterfaces(cfg, ctx, usecase.NewEEW(notifier))
	workers.Go(func() {
		if err := receiver.ReceiveEEW(); err != nil && ctx.Err() == nil {
			log.Print("eew job=receiver failure=stopped")
		}
	})
}

// #60 の同期責任者に差し替えるまで既存の登録範囲を維持する。
// 旧登録方式では所有権を証明できないため、終了時削除は提供しない。
func legacyCommandOwner(ordinary interfaces.DiscordInterfaces, registration racingRegistration, cfg config.RacingOperationsConfig) commandOwner {
	return commandOwner{run: func(ctx context.Context) {
		if len(registration.allowed) == 0 {
			log.Print("discord job=command_registration status=disabled reason=no_guilds")
			return
		}
		var syncers sync.WaitGroup
		syncers.Go(func() {
			attempt, cancel := context.WithTimeout(ctx, cfg.FinanceTimeout)
			defer cancel()
			// 成否の診断はアダプター側で一度だけ記録する。
			_ = ordinary.CreateApplicationCommand(attempt, registration.client.Session, registration.client.ApplicationID)
		})
		registration.run(ctx, interfaces.RacingTimer{Poll: cfg.Poll, RetryMax: cfg.RetryMax, Timeout: cfg.FinanceTimeout})
		syncers.Wait()
	}}
}
