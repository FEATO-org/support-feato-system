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
	mode := flag.String("mode", "generate", "generate, generate-slots, generate-wide-four, analyze, structure, candidate, place, trifecta, quinella, exacta, wide, trio, economy or candidate-economy")
	path := flag.String("dataset", "", "dataset path")
	seed := flag.Int64("seed", 25001, "master seed")
	weeks := flag.Int("weeks", 52, "weeks")
	budget := flag.Int64("budget", 100, "per-race budget for economy replay")
	model := flag.String("model", "R2", "certified candidate (e.g. R2 or R4X1)")
	strategy := flag.String("strategy", "uniform", "uniform, favorite, middle, longshot, all, or balance")
	caps := flag.String("caps", "C", "candidate caps A, B, C or D")
	source := flag.String("source", "", "source commit SHA and dirty state")
	temperature := flag.Float64("temperature", 15, "candidate model temperature")
	flag.Parse()
	if *path == "" || flag.NArg() != 0 {
		return fmt.Errorf("dataset path required")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch *mode {
	case "generate", "generate-slots", "generate-wide-four":
		// Exclusive creation prevents accidental destruction of existing datasets.
		file, err := os.OpenFile(*path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		generate := usecase.GenerateStandardDataset
		if *mode == "generate-slots" {
			generate = usecase.GenerateSlotStandardDataset
		} else if *mode == "generate-wide-four" {
			generate = usecase.GenerateWideFourDataset
		}
		summary, runErr := generate(ctx, file, *seed, *weeks, *source)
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
	case "trifecta", "quinella", "exacta", "wide", "trio":
		file, err := os.Open(*path)
		if err != nil {
			return err
		}
		defer file.Close()
		analyze := usecase.AnalyzeTrifecta
		switch *mode {
		case "quinella":
			analyze = usecase.AnalyzeQuinella
		case "exacta":
			analyze = usecase.AnalyzeExacta
		case "wide":
			analyze = usecase.AnalyzeWide
		case "trio":
			analyze = usecase.AnalyzeTrio
		}
		report, err := analyze(file)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(report)
	case "candidate", "place":
		file, err := os.Open(*path)
		if err != nil {
			return err
		}
		defer file.Close()
		analyze := usecase.AnalyzeCertifiedCandidates
		if *mode == "place" {
			analyze = usecase.AnalyzeCertifiedPlace
		}
		report, err := analyze(file, *model, *caps)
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
	case "candidate-economy":
		file, err := os.Open(*path)
		if err != nil {
			return err
		}
		defer file.Close()
		report, err := usecase.AnalyzeCertifiedEconomyStrategy(file, *model, *caps, *budget, *strategy)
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
		report, err := usecase.AnalyzeLegacyStandardEconomy(file, *temperature, *budget)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(report)
	default:
		return fmt.Errorf("unknown mode %q", *mode)
	}
}
