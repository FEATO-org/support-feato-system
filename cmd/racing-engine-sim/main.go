// racing-engine-sim runs reproducible P1 schedule samples and P2 race comparisons.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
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
	flags := flag.NewFlagSet("racing-engine-sim", flag.ContinueOnError)
	flags.SetOutput(stderr)
	seed := flags.Int64("seed", 1, "master and simulation seed")
	weeks := flags.Int("weeks", 1, "consecutive P1 schedule weeks")
	races := flags.Int("races", 1000, "outcome races replayed from frozen schedule inputs")
	comparisons := flags.Int("comparisons", 100, "paired races per controlled scenario")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("all arguments must be flags")
	}
	report, err := usecase.SimulateRacingEngine(ctx, usecase.EngineSimulationOptions{
		Seed: *seed, Weeks: *weeks, Races: *races, Comparisons: *comparisons,
	})
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(report)
}
