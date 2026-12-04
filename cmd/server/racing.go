package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"sync"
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

func startRacingFinance(ctx context.Context, workers *sync.WaitGroup, ops *usecase.RacingOperations, cfg config.RacingOperationsConfig) {
	timer := interfaces.RacingTimer{Poll: cfg.Poll, RetryMax: cfg.RetryMax, Timeout: cfg.FinanceTimeout}
	if cfg.Automation {
		workers.Go(func() {
			timer.Run(ctx, func(task context.Context) error {
				started := time.Now()
				status, err := ops.Reconcile(task, cfg.Admissions)
				if ctx.Err() == nil && err != nil {
					log.Printf("racing job=reconcile race=%s failure=%s elapsed=%s", status.NextRaceID, racingFailure(err), time.Since(started).Round(time.Millisecond))
				}
				if !status.DatabaseTime.IsZero() && (status.DatabaseTime.Sub(started) > 30*time.Second || time.Since(status.DatabaseTime) > cfg.FinanceTimeout+30*time.Second) {
					log.Print("racing job=reconcile failure=db_clock_skew")
				}
				return err
			})
		})
	}
}

func startRacingDiscord(ctx context.Context, workers *sync.WaitGroup, db *sql.DB, dg *discordgo.Session, cfg config.RacingOperationsConfig, ops *usecase.RacingOperations, finance *usecase.RacingFinance) {
	if cfg.Discord.GuildID == "" {
		return
	}
	reader := usecase.NewRacingRead(infrastructure.NewRacingReadRepository(db))
	client := interfaces.RacingDiscordSession{Session: dg, ApplicationID: dg.State.User.ID}
	if cfg.Notifications || cfg.RoleSync {
		var roles *interfaces.RacingRoleSync
		if cfg.RoleSync {
			roles = &interfaces.RacingRoleSync{Accounts: reader, Client: client, GuildID: cfg.Discord.GuildID,
				RoleID: cfg.Discord.RoleID, BotID: client.ApplicationID}
		}
		delivery := &interfaces.RacingDeliveryWorker{Store: infrastructure.NewRacingDeliveryRepository(db),
			Reader: reader, Client: client, Roles: roles, Channel: cfg.NotificationChannel, Guild: cfg.Discord.GuildID,
			Messages: cfg.Notifications, RoleEnabled: cfg.RoleSync, Timeout: cfg.DeliveryTimeout}
		deliveryTimer := interfaces.RacingTimer{Poll: cfg.Poll, RetryMax: cfg.RetryMax, Timeout: cfg.DeliveryTimeout + 10*time.Second}
		workers.Go(func() {
			deliveryTimer.Run(ctx, func(task context.Context) error {
				err := delivery.RunOnce(task)
				if err != nil && ctx.Err() == nil {
					log.Printf("racing job=delivery failure=%s", racingFailure(err))
				}
				return err
			})
		})
	}
	timer := interfaces.RacingTimer{Poll: cfg.Poll, RetryMax: cfg.RetryMax, Timeout: cfg.FinanceTimeout}
	adapter := interfaces.NewRacingDiscord(reader, finance, cfg.Discord.GuildID, cfg.Discord.ChannelIDs)
	workers.Go(func() {
		registration, stop := context.WithCancel(ctx)
		defer stop()
		timer.Run(registration, func(task context.Context) error {
			status, err := ops.Status(task)
			if err == nil && !status.Active {
				err = usecase.ErrFinanceMissing
			}
			if err != nil {
				if ctx.Err() == nil {
					log.Printf("racing job=discord_startup failure=%s", racingFailure(err))
				}
				return err
			}
			if err := adapter.Register(task, client); err != nil {
				if ctx.Err() == nil {
					log.Print("racing job=discord_registration failure=discord")
				}
				return err
			}
			remove := dg.AddHandler(func(_ *discordgo.Session, i *discordgo.InteractionCreate) {
				request, cancel := context.WithTimeout(ctx, config.RacingInteractionTimeout)
				defer cancel()
				if handled, err := adapter.Handle(request, client, i); handled && err != nil && ctx.Err() == nil {
					log.Print("racing Discord interaction response failed")
				}
			})
			defer remove()
			<-ctx.Done()
			stop()
			return nil
		})
	})
}
