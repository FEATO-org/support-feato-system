package interfaces

import (
	"context"
	"errors"
	"time"

	"github.com/FEATO-org/support-feato-system/usecase"
)

// RacingLegacyResultWorker is run serially by a timer independent of delivery.
// It reads at most one existing Discord message per pass.
type RacingLegacyResultWorker struct {
	Store interface {
		LegacyResultCandidate(context.Context, string, string) (usecase.RacingLegacyResult, bool, error)
		ConfirmLegacyResult(context.Context, usecase.RacingLegacyResult) (bool, error)
	}
	Reader interface {
		Card(context.Context, string) (usecase.PublicRacingCard, error)
	}
	Verifier interface {
		VerifyLegacyRacingResult(context.Context, string, string, string, usecase.PublicRacingCard) error
	}

	retryAfter time.Time
}

// RunOnce returns a bounded outcome for logging. The error controls timer
// backoff and must not be logged directly.
func (w *RacingLegacyResultWorker) RunOnce(ctx context.Context, guild, channel string) (race, outcome string, err error) {
	if time.Now().Before(w.retryAfter) {
		return "", "", nil
	}
	candidate, ok, err := w.Store.LegacyResultCandidate(ctx, guild, channel)
	if err != nil {
		return "", "candidate_query_failed", err
	}
	if !ok {
		return "", "", nil
	}
	card, err := w.Reader.Card(ctx, candidate.RaceID)
	if err != nil {
		return candidate.RaceID, "saved_result_unavailable", err
	}
	if card.ID != candidate.RaceID {
		return candidate.RaceID, "saved_result_unavailable", usecase.ErrFinanceInvariant
	}
	err = w.Verifier.VerifyLegacyRacingResult(ctx, candidate.Guild, candidate.Channel, candidate.MessageID, card)
	if err != nil {
		var limited *racingRateLimit
		switch {
		case errors.As(err, &limited):
			w.retryAfter = time.Now().Add(limited.delay)
			outcome = "rate_limit"
		case errors.Is(err, ErrRacingLegacyResultMismatch):
			outcome = "message_mismatch"
		default:
			outcome = deliveryFailure(err, 0)
		}
		return candidate.RaceID, outcome, err
	}
	confirmed, err := w.Store.ConfirmLegacyResult(ctx, candidate)
	if err != nil {
		return candidate.RaceID, "proof_write_failed", err
	}
	if !confirmed {
		return candidate.RaceID, "candidate_changed", nil
	}
	return candidate.RaceID, "confirmed_at_database_time", nil
}
