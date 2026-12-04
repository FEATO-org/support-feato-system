package interfaces

import (
	"context"
	"math/rand/v2"
	"time"
)

// RacingTimer invokes one bounded operation at a time. The first pass also
// handles reconciliation after restart. Shutdown cancels the current pass.
type RacingTimer struct {
	Poll, Timeout, RetryMax time.Duration
	Wait                    func(context.Context, time.Duration) error
	Jitter                  func(time.Duration) time.Duration
}

func (t RacingTimer) Run(ctx context.Context, pass func(context.Context) error) {
	wait := t.Wait
	if wait == nil {
		wait = racingWait
	}
	jitter := t.Jitter
	if jitter == nil {
		jitter = func(delay time.Duration) time.Duration {
			// Full worker outages should not cause every replica to hit the
			// database simultaneously when the backoff expires.
			return delay/2 + time.Duration(rand.Int64N(int64(delay/2)+1))
		}
	}
	backoff := t.Poll
	for ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(ctx, t.Timeout)
		err := pass(attempt)
		cancel()
		delay := t.Poll
		if err != nil {
			delay = jitter(backoff)
			backoff = min(backoff*2, t.RetryMax)
		} else {
			backoff = t.Poll
		}
		if ctx.Err() != nil || wait(ctx, delay) != nil {
			return
		}
	}
}
