package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/FEATO-org/support-feato-system/config"
	"github.com/FEATO-org/support-feato-system/infrastructure"
	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
	"github.com/go-sql-driver/mysql"
)

func racingFailure(err error) string {
	var dbErr *mysql.MySQLError
	switch {
	case errors.Is(err, context.Canceled):
		return "shutdown"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, usecase.ErrFinanceInvariant):
		return "invariant"
	case errors.Is(err, usecase.ErrFinanceConflict):
		return "conflict"
	case errors.Is(err, usecase.ErrFinanceState):
		return "state"
	case errors.Is(err, usecase.ErrFinanceMissing):
		return "missing"
	case errors.As(err, &dbErr):
		switch dbErr.Number {
		case 1054, 1146:
			return "schema"
		case 1205, 1213:
			return "db_lock"
		}
		return "database"
	default:
		return "dependency"
	}
}

// racingFailureFields deliberately excludes driver messages and connection settings.
func racingFailureFields(err error) string {
	fields := "failure=" + racingFailure(err)
	var dbErr *mysql.MySQLError
	if !errors.As(err, &dbErr) || dbErr == nil {
		return fields
	}
	state := string(dbErr.SQLState[:])
	for _, c := range state {
		if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'Z') {
			state = "unknown"
			break
		}
	}
	return fmt.Sprintf("%s errno=%d sqlstate=%s", fields, dbErr.Number, state)
}

func startRacingFinance(ctx context.Context, workers *sync.WaitGroup, ops *usecase.RacingOperations, cfg config.RacingOperationsConfig) {
	timer := interfaces.RacingTimer{Poll: cfg.Poll, RetryMax: cfg.RetryMax, Timeout: cfg.FinanceTimeout}
	workers.Go(func() {
		timer.Run(ctx, func(task context.Context) error {
			started := time.Now()
			status, err := ops.Reconcile(task, true)
			if ctx.Err() == nil && err != nil {
				log.Printf("racing job=reconcile race=%s %s elapsed=%s", status.NextRaceID, racingFailureFields(err), time.Since(started).Round(time.Millisecond))
			}
			if !status.DatabaseTime.IsZero() && (status.DatabaseTime.Sub(started) > 30*time.Second || time.Since(status.DatabaseTime) > cfg.FinanceTimeout+30*time.Second) {
				log.Print("racing job=reconcile failure=db_clock_skew")
			}
			return err
		})
	})
}

func startRacingDiscord(ctx context.Context, workers *sync.WaitGroup, db *sql.DB, dg *discordgo.Session, guilds []string, cfg config.RacingOperationsConfig, store *infrastructure.RacingFinanceRepository, ops *usecase.RacingOperations, finance *usecase.RacingFinance) {
	allowed := make([]string, 0, len(guilds))
	for _, guild := range guilds {
		if guild = strings.TrimSpace(guild); guild != "" && !slices.Contains(allowed, guild) {
			allowed = append(allowed, guild)
		}
	}
	reader := usecase.NewRacingRead(infrastructure.NewRacingReadRepository(db))
	client := interfaces.RacingDiscordSession{Session: dg, ApplicationID: dg.State.User.ID}
	jobsRepo := infrastructure.NewRacingAdminJobRepository(db)
	jobs := usecase.NewRacingAdminJobs(jobsRepo, usecase.NewRacing(infrastructure.NewRacingRepository(db)), finance)
	jobs.SetOperations(ops)
	rankGuild, rankFrom := config.FGBRankingPublication()
	jobs.SetRead(reader)
	admin := interfaces.NewRacingAdminDiscord(store, jobs, jobsRepo, ops, allowed, interfaces.NewRacingAdminValidator(client, client.ApplicationID))
	admin.SetFinance(finance)
	deliveryStore := infrastructure.NewRacingDeliveryRepository(db)
	admin.SetDeliveryDiagnostics(deliveryStore)
	fallback := interfaces.NewRacingDiscord(reader, finance, "")
	var ordinary atomic.Pointer[interfaces.RacingDiscord]
	ordinary.Store(fallback)
	remove := dg.AddHandler(func(_ *discordgo.Session, i *discordgo.InteractionCreate) {
		request, cancel := context.WithTimeout(ctx, config.RacingInteractionTimeout)
		defer cancel()
		handled, err := admin.Handle(request, client, i)
		if !handled {
			handled, err = ordinary.Load().Handle(request, client, i)
		}
		if handled && err != nil && ctx.Err() == nil {
			log.Printf("racing job=interaction_response %s", racingFailureFields(err))
		}
	})
	workers.Go(func() { <-ctx.Done(); remove() })

	registerTimer := interfaces.RacingTimer{Poll: cfg.Poll, RetryMax: cfg.RetryMax, Timeout: cfg.FinanceTimeout}
	workers.Go(func() {
		adminRegistered := false
		registeredGuild := ""
		registerTimer.Run(ctx, func(task context.Context) error {
			if !adminRegistered {
				if err := admin.Register(task, client); err != nil {
					log.Print("racing job=admin_registration failure=discord")
					return err
				}
				adminRegistered = true
			}
			settings, err := store.RacingSettings(task)
			if err != nil {
				if ctx.Err() == nil {
					log.Printf("racing job=registration_settings %s", racingFailureFields(err))
				}
				return err
			}
			if settings.GuildID == "" || !slices.Contains(allowed, settings.GuildID) {
				ordinary.Store(fallback)
				registeredGuild = ""
				return nil
			}
			if settings.GuildID == registeredGuild {
				return nil
			}
			adapter := interfaces.NewRacingDiscord(reader, finance, settings.GuildID)
			adapter.SetPromptDB(db)
			adapter.SetFGBRanking(rankGuild, rankFrom, store.RacingSettings)
			adapter.SetDMSettings(store)
			adapter.SetModeReader(store.RacingMode)
			if err := adapter.Register(task, client); err != nil {
				log.Print("racing job=discord_registration failure=discord")
				return err
			}
			ordinary.Store(adapter)
			if err := cleanupRacingCommands(task, client, allowed, settings.GuildID); err != nil {
				log.Print("racing job=discord_scope_cleanup failure=discord")
				return err
			}
			registeredGuild = settings.GuildID
			return nil
		})
	})

	jobTimer := interfaces.RacingTimer{Poll: cfg.Poll, RetryMax: cfg.RetryMax, Timeout: usecase.RacingAdminJobLease - time.Minute}
	workers.Go(func() {
		jobTimer.Run(ctx, func(task context.Context) error {
			_, err := jobs.RunOne(task)
			if err != nil && ctx.Err() == nil {
				log.Printf("racing job=admin %s", racingFailureFields(err))
			}
			return err
		})
	})

	deliveryTimer := interfaces.RacingTimer{Poll: cfg.Poll, RetryMax: cfg.RetryMax, Timeout: cfg.DeliveryTimeout + 10*time.Second}
	workers.Go(func() {
		deliveryTimer.Run(ctx, func(task context.Context) error {
			settings, err := store.RacingSettings(task)
			if err != nil {
				if ctx.Err() == nil {
					log.Printf("racing job=delivery_settings %s", racingFailureFields(err))
				}
				return err
			}
			if !slices.Contains(allowed, settings.GuildID) {
				return nil
			}
			var roles *interfaces.RacingRoleSync
			if settings.RoleSync {
				roles = &interfaces.RacingRoleSync{Accounts: reader, Client: client, GuildID: settings.GuildID,
					RoleID: settings.RoleID, BotID: client.ApplicationID, BeforeWrite: func(ctx context.Context) error {
						current, err := store.RacingSettings(ctx)
						if err != nil {
							return err
						}
						if !current.RoleSync || settings.GuildID != current.GuildID || settings.RoleID != current.RoleID {
							return usecase.ErrFinanceState
						}
						return nil
					}}
			}
			delivery := &interfaces.RacingDeliveryWorker{Store: deliveryStore, Reader: reader, Client: client,
				Roles: roles, Channel: settings.ChannelID, Guild: settings.GuildID,
				ValidateMessage: interfaces.NewRacingMessageValidator(client, client.ApplicationID),
				Messages:        settings.Notifications, RoleEnabled: settings.RoleSync, Timeout: cfg.DeliveryTimeout}
			err = delivery.RunOnce(task)
			if err != nil && ctx.Err() == nil {
				log.Printf("racing job=delivery %s", racingFailureFields(err))
			}
			return err
		})
	})
	// 既存投稿の照合は、締切告知やロール同期と別のタイマーで実行する。
	legacyWorker := interfaces.RacingLegacyResultWorker{Store: deliveryStore, Reader: reader, Verifier: client}
	legacyTimer := interfaces.RacingTimer{Poll: 15 * time.Second, RetryMax: 5 * time.Minute, Timeout: 5 * time.Second}
	workers.Go(func() {
		legacyTimer.Run(ctx, func(task context.Context) error {
			settings, err := store.RacingSettings(task)
			if err != nil {
				if ctx.Err() == nil {
					log.Print("racing job=legacy_result_proof outcome=settings_unavailable")
				}
				return err
			}
			if !settings.Notifications || !slices.Contains(allowed, settings.GuildID) {
				return nil
			}
			race, outcome, err := legacyWorker.RunOnce(task, settings.GuildID, settings.ChannelID)
			if outcome != "" && ctx.Err() == nil {
				log.Printf("racing job=legacy_result_proof race=%q outcome=%s", race, outcome)
			}
			return err
		})
	})
	dmTimer := interfaces.RacingTimer{Poll: cfg.Poll, RetryMax: cfg.RetryMax, Timeout: cfg.DeliveryTimeout + 10*time.Second}
	workers.Go(func() {
		dmTimer.Run(ctx, func(task context.Context) error {
			settings, err := store.RacingSettings(task)
			if err != nil {
				return err
			}
			if !slices.Contains(allowed, settings.GuildID) {
				return nil
			}
			worker := interfaces.RacingDMWorker{Store: deliveryStore, Reader: reader, Client: client, Guild: settings.GuildID, BotID: client.ApplicationID}
			return worker.RunOnce(task)
		})
	})
}

// The previous adapter registered only guild-scoped commands. Remove those
// names from other allowed guilds after the current installation is available.
func cleanupRacingCommands(ctx context.Context, client interfaces.RacingDiscordSession, allowed []string, installed string) error {
	for _, guild := range allowed {
		if guild == installed {
			continue
		}
		commands, err := client.Session.ApplicationCommands(client.ApplicationID, guild, discordgo.WithContext(ctx))
		if err != nil {
			return err
		}
		for _, command := range commands {
			if command == nil || command.Type != discordgo.ChatApplicationCommand || command.Name != "race" && command.Name != "fgb" {
				continue
			}
			if err := client.Session.ApplicationCommandDelete(client.ApplicationID, guild, command.ID, discordgo.WithContext(ctx)); err != nil {
				return err
			}
		}
	}
	return nil
}
