package main

import (
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/FEATO-org/support-feato-system/infrastructure"
	"github.com/FEATO-org/support-feato-system/usecase"
)

const historyUsage = "usage: racing history generate -seed N [-weeks 52] [-before YYYY-MM-DD] [-dry-run | -apply -plan-digest SHA256] | status"

func runHistory(ctx context.Context, args []string, getenv func(string) string, out, diagnostic io.Writer) error {
	if len(args) == 0 {
		return errors.New(historyUsage)
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(diagnostic)
	var req usecase.RacingHistoryRequest
	var dry bool
	switch args[0] {
	case "status":
	case "generate":
		flags.Int64Var(&req.Seed, "seed", 0, "explicit signed 64-bit seed (required, including 0)")
		flags.IntVar(&req.Weeks, "weeks", 52, fmt.Sprintf("complete weeks (1..%d)", usecase.MaxRacingHistoryWeeks))
		flags.StringVar(&req.Before, "before", "", "exclusive JST Monday YYYY-MM-DD; default: earliest normal racing week")
		flags.BoolVar(&dry, "dry-run", false, "preview without writing (default)")
		flags.BoolVar(&req.Apply, "apply", false, "publish only the reviewed plan")
		flags.StringVar(&req.PlanDigest, "plan-digest", "", "PlanDigest from a reviewed dry-run (required for -apply)")
	case "-h", "--help":
		fmt.Fprintln(out, historyUsage)
		return nil
	default:
		return errors.New(historyUsage)
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New(historyUsage)
	}
	if args[0] == "generate" {
		seedSet := false
		flags.Visit(func(f *flag.Flag) { seedSet = seedSet || f.Name == "seed" })
		digest, err := hex.DecodeString(req.PlanDigest)
		if !seedSet || req.Weeks < 1 || req.Weeks > usecase.MaxRacingHistoryWeeks ||
			req.Apply && (dry || err != nil || len(digest) != 32) || !req.Apply && req.PlanDigest != "" {
			return errors.New(historyUsage)
		}
	}
	db, err := openRacingDB(getenv)
	if err != nil {
		return err
	}
	defer db.Close()
	history := infrastructure.NewRacingHistoryRepository(db)
	if args[0] == "status" {
		receipts, err := history.Status(ctx)
		if err != nil {
			return err
		}
		return writeJSON(out, receipts)
	}
	report, err := history.Generate(ctx, req)
	if report.PlanDigest != "" {
		if writeErr := writeJSON(out, report); writeErr != nil {
			return writeErr
		}
	}
	return err
}
