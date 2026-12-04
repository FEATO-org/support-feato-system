// racing-v9-sim compares versioned schedules using one race per scheduled slot.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"os/signal"
	"syscall"
	"time"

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
	name := flag.String("profile", "V9", "BASE (master 1/schedule 2), M (2/2), V9 (2/3)")
	seed := flag.Int64("seed", 7301, "first master seed")
	masters := flag.Int("masters", 2, "number of consecutive master seeds")
	weeks := flag.Int("weeks", 2, "attempted weeks per master")
	workers := flag.Int("workers", 4, "number of masters generated concurrently")
	distribution := flag.Int("distribution", 0, "validate this many masters and report ability distributions instead of scheduling")
	flag.Parse()
	if *masters < 1 || *weeks < 1 || *workers < 1 || *distribution < 0 || flag.NArg() != 0 ||
		*seed > math.MaxInt64-int64(max(*masters, *distribution)-1) {
		return fmt.Errorf("invalid duration, seed range or worker count")
	}
	out := json.NewEncoder(os.Stdout)
	started := time.Now()
	if *distribution > 0 {
		report, err := usecase.InspectV9Masters(ctx, *seed, *distribution)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "elapsed=%s\n", time.Since(started).Round(time.Millisecond))
		return out.Encode(report)
	}
	profile, err := usecase.RacingV9Profile(*name)
	if err != nil {
		return err
	}
	// Each worker owns an independent master. Write JSON in seed order.
	type result struct {
		season usecase.V9Season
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
				report, err := usecase.SimulateRacingV9(ctx, profile, *seed+int64(i), *weeks)
				results[i] <- result{report, err}
				if err != nil {
					cancel()
				}
			}
		}()
	}
	var generation time.Duration
	for _, ch := range results {
		value := <-ch
		if value.err != nil {
			return value.err
		}
		generation += value.season.GenerationTime
		if err := out.Encode(value.season); err != nil {
			return err
		}
	}
	fmt.Fprintf(os.Stderr, "elapsed=%s generation-sum=%s\n", time.Since(started).Round(time.Millisecond), generation.Round(time.Millisecond))
	return nil
}
