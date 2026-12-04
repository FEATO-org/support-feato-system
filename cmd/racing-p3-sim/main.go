// racing-p3-sim measures odds against independent V9 master histories.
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
	flag.Parse()
	if *masters < 1 || *weeks < 1 || *workers < 1 || flag.NArg() != 0 || *seed > math.MaxInt64-int64(*masters-1) {
		return fmt.Errorf("invalid simulation arguments")
	}
	type result struct {
		report usecase.P3OddsReport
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
				var report usecase.P3OddsReport
				var err error
				if *economy && i == 0 {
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
