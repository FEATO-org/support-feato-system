package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/FEATO-org/support-feato-system/config"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/infrastructure"
	"github.com/FEATO-org/support-feato-system/usecase"
)

func runOperations(ctx context.Context, args []string, getenv func(string) string, out, diagnostic io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: racing operations status|activate|reconcile|retry-delivery [flags]")
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(diagnostic)
	var week, job, message *string
	var apply, admissions, confirmedAbsent *bool
	switch args[0] {
	case "status":
	case "activate":
		week = flags.String("week", "", "initial JST Monday YYYY-MM-DD (immutable after activation)")
		apply = flags.Bool("apply", false, "authorize management boundary creation")
	case "reconcile":
		apply = flags.Bool("apply", false, "authorize financial and race state changes")
		admissions = flags.Bool("admissions", false, "allow new race sales and daily loans during reconciliation")
	case "retry-delivery":
		apply = flags.Bool("apply", false, "authorize retry of one failed delivery job")
		job = flags.String("job", "", "exact failed delivery key")
		message = flags.String("message", "", "manually verified Discord message ID for an uncertain send")
		confirmedAbsent = flags.Bool("confirmed-absent", false, "authorize resend after confirming the message is absent")
	case "-h", "--help":
		fmt.Fprintln(out, "usage: racing operations status|activate|reconcile|retry-delivery [flags]")
		return nil
	default:
		return errors.New("unknown racing operations command")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 || apply != nil && !*apply || week != nil && *week == "" || job != nil && (*job == "" || *message != "" && *confirmedAbsent) {
		return errors.New("supply required flags and explicit -apply for state changes")
	}
	dsn := getenv("RACING_DB_DSN")
	if dsn == "" {
		return errors.New("set RACING_DB_DSN for the authorized database")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return errors.New("invalid RACING_DB_DSN")
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	store := infrastructure.NewRacingFinanceRepository(db)
	ops := usecase.NewRacingOperations(store, usecase.NewRacingFinance(store))
	delivery := infrastructure.NewRacingDeliveryRepository(db)
	switch args[0] {
	case "retry-delivery":
		return delivery.Retry(ctx, *job, *message, *confirmedAbsent)
	case "activate":
		if err := ops.Activate(ctx, *week); err != nil {
			return err
		}
	case "reconcile":
		status, err := ops.Reconcile(ctx, *admissions)
		if writeErr := writeJSON(out, status); writeErr != nil {
			return writeErr
		}
		return err
	}
	status, err := ops.Status(ctx)
	if err != nil {
		return err
	}
	deliveryStatus, err := delivery.Diagnostics(ctx)
	if err != nil {
		return errors.New("racing delivery schema or database unavailable")
	}
	runtime, configErr := config.ReadRacingOperationsConfig(strings.Split(getenv("GUILD_IDS"), ","), getenv)
	report := struct {
		usecase.RacingOperationsStatus
		CurrentWeek                       string
		CurrentItemDelay, ClockDifference string
		Versions                          map[string]string
		Runtime                           config.RacingOperationsConfig
		RuntimeConfigError                string
		Delivery                          infrastructure.RacingDeliveryDiagnostic
	}{RacingOperationsStatus: status, Delivery: deliveryStatus, Runtime: runtime,
		Versions: map[string]string{"master_default": racing.DefaultMasterVersion, "schedule_default": racing.SlotScheduleVersion,
			"condition": racing.ConditionVersion, "engine": racing.EngineVersion, "engine_config": racing.EngineConfigVersion2,
			"odds": racing.OddsVersion}, CurrentWeek: racing.WeekStart(status.DatabaseTime).Format("2006-01-02"),
		ClockDifference: time.Since(status.DatabaseTime).Round(time.Millisecond).String(),
	}
	if !status.NextScheduled.IsZero() {
		report.CurrentItemDelay = max(0, status.DatabaseTime.Sub(status.NextScheduled)).Round(time.Millisecond).String()
	}
	if configErr != nil {
		report.RuntimeConfigError = configErr.Error()
	}
	return writeJSON(out, report)
}
