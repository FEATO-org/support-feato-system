// racing-standard-sim generates private validation datasets and reports.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/FEATO-org/support-feato-system/usecase"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	mode := flag.String("mode", "generate", "generate, analyze, structure or economy")
	path := flag.String("dataset", "", "dataset path")
	seed := flag.Int64("seed", 25001, "master seed")
	weeks := flag.Int("weeks", 52, "weeks")
	source := flag.String("source", "", "source commit SHA and dirty state")
	temperature := flag.Float64("temperature", 15, "candidate model temperature")
	flag.Parse()
	if *path == "" || flag.NArg() != 0 {
		return fmt.Errorf("dataset path required")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch *mode {
	case "generate":
		// Exclusive creation prevents accidental destruction of existing datasets.
		file, err := os.OpenFile(*path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		summary, runErr := usecase.GenerateStandardDataset(ctx, file, *seed, *weeks, *source)
		closeErr := file.Close()
		if runErr != nil {
			return runErr
		}
		if closeErr != nil {
			return closeErr
		}
		return json.NewEncoder(os.Stdout).Encode(summary)
	case "analyze":
		file, err := os.Open(*path)
		if err != nil {
			return err
		}
		defer file.Close()
		report, err := usecase.AnalyzeStandardDataset(file, *temperature)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(report)
	case "structure":
		file, err := os.Open(*path)
		if err != nil {
			return err
		}
		defer file.Close()
		report, err := usecase.AnalyzeStandardStructure(file, *temperature)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(report)
	case "economy":
		file, err := os.Open(*path)
		if err != nil {
			return err
		}
		defer file.Close()
		report, err := usecase.AnalyzeStandardEconomy(file, *temperature)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(report)
	default:
		return fmt.Errorf("unknown mode %q", *mode)
	}
}
