package interfaces

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestRacingTimerStartupBackoffAndCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var seen []time.Duration
	const poll = 5 * time.Second
	timer := RacingTimer{Poll: poll, Timeout: time.Second, RetryMax: 4 * poll, Jitter: func(d time.Duration) time.Duration { return d },
		Wait: func(_ context.Context, d time.Duration) error {
			seen = append(seen, d)
			return nil
		}}
	passes := 0
	timer.Run(ctx, func(attempt context.Context) error {
		passes++
		if _, ok := attempt.Deadline(); !ok {
			t.Fatal("pass has no deadline")
		}
		switch passes {
		case 1, 2, 3, 4, 6:
			return errors.New("fixture failure")
		case 7:
			cancel()
		}
		return nil
	})
	if want := []time.Duration{poll, 2 * poll, 4 * poll, 4 * poll, poll, poll}; !slices.Equal(want, seen) || passes != 7 {
		t.Fatalf("passes %d, waits %v, want %v", passes, seen, want)
	}
	timer.Run(ctx, func(context.Context) error { t.Fatal("started a pass after cancellation"); return nil })
}
