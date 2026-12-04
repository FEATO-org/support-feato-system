package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/infrastructure"
	"github.com/FEATO-org/support-feato-system/usecase"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: racing init|schedule|simulate|finance|trial-report|operations [flags]")
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	switch args[0] {
	case "init", "schedule":
		return runAdmin(ctx, flags, args[1:], getenv, stdout)
	case "trial-report":
		return runTrialReport(ctx, flags, args[1:], getenv, stdout)
	case "operations":
		return runOperations(ctx, args[1:], getenv, stdout, stderr)
	case "finance":
		return runFinance(ctx, args[1:], getenv, stdout, stderr)
	case "simulate":
		return runSimulation(ctx, flags, args[1:], stdout)
	case "-h", "--help":
		fmt.Fprintln(stdout, "usage: racing init|schedule|simulate|finance|trial-report|operations [flags]")
		return nil
	default:
		return fmt.Errorf("unknown racing command %q", args[0])
	}
}

func runAdmin(ctx context.Context, flags *flag.FlagSet, args []string, getenv func(string) string, out io.Writer) error {
	seed := flags.Int64("seed", 0, "explicit signed 64-bit generation seed (required)")
	dryRun := flags.Bool("dry-run", false, "generate and validate without writing to the database")
	var weekArg, version, masterVersion *string
	if flags.Name() == "schedule" {
		weekArg = flags.String("week", "", "JST Monday date in YYYY-MM-DD format (required)")
		version = flags.String("schedule-version", "", "schedule generator version (1 through 4; defaults from stored master)")
	} else {
		masterVersion = flags.String("master-version", racing.DefaultMasterVersion, "master generator version (1 or 2)")
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	hasSeed, hasScheduleVersion := false, false
	flags.Visit(func(f *flag.Flag) {
		hasSeed = hasSeed || f.Name == "seed"
		hasScheduleVersion = hasScheduleVersion || f.Name == "schedule-version"
	})
	if !hasSeed || flags.NArg() != 0 {
		return errors.New("supply -seed and use flags for all arguments")
	}
	var week time.Time
	if weekArg != nil {
		tokyo := racing.WeekStart(time.Now()).Location()
		var err error
		week, err = time.ParseInLocation("2006-01-02", *weekArg, tokyo)
		if err != nil || !week.Equal(racing.WeekStart(week)) {
			return errors.New("-week must be a Monday date in YYYY-MM-DD format")
		}
	}

	var service *usecase.Racing
	if *dryRun && weekArg == nil {
		service = usecase.NewRacing(nil)
	} else {
		dsn := getenv("RACING_DB_DSN")
		if dsn == "" {
			return errors.New("set RACING_DB_DSN for the intended database")
		}
		db, err := sql.Open("mysql", dsn)
		if err != nil {
			return errors.New("invalid RACING_DB_DSN")
		}
		defer db.Close()
		service = usecase.NewRacing(infrastructure.NewRacingRepository(db))
	}
	if weekArg != nil {
		var schedule racing.Schedule
		var err error
		if !hasScheduleVersion {
			schedule, err = service.ConfirmWeek(ctx, week, *seed, *dryRun)
		} else {
			schedule, err = service.ConfirmWeekVersion(ctx, week, *seed, *dryRun, *version)
		}
		if err != nil {
			return err
		}
		return writeJSON(out, schedule)
	}
	master, err := service.InitializeVersion(ctx, *seed, *dryRun, *masterVersion)
	if err != nil {
		return err
	}
	return writeJSON(out, master)
}

func runSimulation(ctx context.Context, flags *flag.FlagSet, args []string, out io.Writer) error {
	masters := flags.Int("masters", 100, "number of initial master seeds to validate structurally")
	seeds := flags.Int("seeds", 2, "number of independent program histories")
	weeks := flags.Int("weeks", 52, "weeks per program history")
	firstSeed := flags.Int64("seed", 1, "first seed in each consecutive seed range")
	version := flags.String("schedule-version", racing.ScheduleVersion, "schedule generator version (1 or 2)")
	candidate := flags.Bool("p011-candidate", false, "alias for -schedule-version 2")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *masters < 0 || *seeds < 0 || *weeks < 1 || flags.NArg() != 0 {
		return errors.New("use non-negative master and season counts and a positive week count")
	}
	if *candidate {
		*version = racing.OptimizedScheduleVersion
	}
	report, err := usecase.SimulateRacingVersion(ctx, *masters, *seeds, *weeks, *firstSeed, *version)
	if writeErr := writeJSON(out, report); writeErr != nil {
		return writeErr
	}
	if err != nil {
		return err
	}
	if len(report.MasterErrors) != 0 || report.Metrics.FullWeeks != report.Metrics.AttemptedWeeks {
		return errors.New("simulation found failed master generation or failed or invalid weeks")
	}
	return nil
}

func writeJSON(out io.Writer, value any) error {
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}
