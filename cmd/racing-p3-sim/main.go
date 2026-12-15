// racing-p3-sim measures odds against independent V9 master histories.
package main

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/FEATO-org/support-feato-system/usecase"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	seed := flag.Int64("seed", 25001, "first independent master seed")
	masters := flag.Int("masters", 15, "number of independent masters")
	weeks := flag.Int("weeks", 520, "weeks per master")
	workers := flag.Int("workers", 4, "number of concurrent masters")
	economy := flag.Bool("economy", false, "simulate 100 accounts on the first master")
	bonus := flag.Bool("weekly-bonus", false, "offline V0–V3 weekly bonus comparison, including P3's 100 accounts")
	cache := flag.String("schedules", "", "optional directory of synthetic R00-SEED.jsonl.gz schedules for -weekly-bonus")
	flag.Parse()
	if *bonus && *economy || !*bonus && *cache != "" {
		return fmt.Errorf("conflicting simulation modes")
	}
	if *masters < 1 || *weeks < 1 || *workers < 1 || flag.NArg() != 0 || *seed > math.MaxInt64-int64(*masters-1) {
		return fmt.Errorf("invalid simulation arguments")
	}
	type result struct {
		report any
		err    error
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make([]chan result, *masters)
	for i := range results {
		results[i] = make(chan result, 1)
	}
	for worker := range min(*workers, *masters) {
		go func() {
			for i := worker; i < *masters; i += min(*workers, *masters) {
				var report any
				var err error
				if *bonus {
					report, err = runBonusTrial(ctx, *seed+int64(i), *weeks, *cache)
				} else if *economy && i == 0 {
					report, err = usecase.SimulateRacingP3Economy(ctx, *seed+int64(i), *weeks)
				} else {
					report, err = usecase.SimulateRacingP3(ctx, *seed+int64(i), *weeks)
				}
				results[i] <- result{report, err}
				if err != nil {
					cancel()
					return
				}
			}
		}()
	}
	enc := json.NewEncoder(os.Stdout)
	for _, ch := range results {
		var outcome result
		select {
		case outcome = <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
		if outcome.err != nil {
			return outcome.err
		}
		if err := enc.Encode(outcome.report); err != nil {
			return err
		}
	}
	return nil
}

func runBonusTrial(ctx context.Context, seed int64, weeks int, cache string) (usecase.BonusTrialReport, error) {
	if cache == "" {
		return usecase.SimulateWeeklyBonus(ctx, seed, weeks, nil)
	}
	f, err := os.Open(filepath.Join(cache, fmt.Sprintf("R00-%d.jsonl.gz", seed)))
	if err != nil {
		return usecase.BonusTrialReport{}, err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return usecase.BonusTrialReport{}, err
	}
	defer z.Close()
	return usecase.SimulateWeeklyBonus(ctx, seed, weeks, z)
}
