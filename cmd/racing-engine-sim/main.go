// racing-engine-sim runs reproducible P1 schedule samples and P2 race comparisons.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"syscall"

	"github.com/FEATO-org/support-feato-system/usecase"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 && args[0] == "lanes" {
		return runLanes(ctx, args[1:], stdout, stderr)
	}
	flags := flag.NewFlagSet("racing-engine-sim", flag.ContinueOnError)
	flags.SetOutput(stderr)
	seed := flags.Int64("seed", 1, "master and simulation seed")
	weeks := flags.Int("weeks", 1, "consecutive P1 schedule weeks")
	races := flags.Int("races", 1000, "outcome races replayed from frozen schedule inputs")
	comparisons := flags.Int("comparisons", 100, "paired races per controlled scenario")
	masters := flags.Int("masters", 1, "number of consecutive independent master seeds")
	diagnostics := flags.Bool("diagnostics", false, "enable P2.1 stratified diagnostics")
	config := flags.String("config", "", "engine config version (default current)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("all arguments must be flags")
	}
	if *masters < 1 {
		return errors.New("masters must be positive")
	}
	if *seed > math.MaxInt64-int64(*masters-1) {
		return errors.New("master seed range overflows int64")
	}
	options := usecase.EngineSimulationOptions{Seed: *seed, Weeks: *weeks, Races: *races, Comparisons: *comparisons, ConfigVersion: *config, Diagnostics: *diagnostics}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	if *masters == 1 {
		report, err := usecase.SimulateRacingEngine(ctx, options)
		if err != nil {
			return err
		}
		return encoder.Encode(report)
	}
	reports := make([]usecase.EngineSimulationReport, 0, *masters)
	for i := 0; i < *masters; i++ {
		options.Seed = *seed + int64(i)
		report, err := usecase.SimulateRacingEngine(ctx, options)
		if err != nil {
			return fmt.Errorf("master seed %d: %w", options.Seed, err)
		}
		reports = append(reports, report)
	}
	return encoder.Encode(reports)
}
