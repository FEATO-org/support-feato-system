package interfaces

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/usecase"
)

type legacyProofFixture struct {
	fail        error
	changed     bool
	candidates  int
	reads       int
	confirms    int
	proofExists bool
}

var legacyProofCandidate = usecase.RacingLegacyResult{Guild: "111", Channel: "222", MessageID: "333", RaceID: "2026-12-07/01"}

func (f *legacyProofFixture) LegacyResultCandidate(context.Context, string, string) (usecase.RacingLegacyResult, bool, error) {
	f.candidates++
	return legacyProofCandidate, !f.proofExists, nil
}

func (f *legacyProofFixture) Card(_ context.Context, id string) (usecase.PublicRacingCard, error) {
	return usecase.PublicRacingCard{PublicFinanceRace: usecase.PublicFinanceRace{ID: id}}, nil
}

func (f *legacyProofFixture) VerifyLegacyRacingResult(_ context.Context, guild, channel, message string, card usecase.PublicRacingCard) error {
	f.reads++
	if guild != legacyProofCandidate.Guild || channel != legacyProofCandidate.Channel ||
		message != legacyProofCandidate.MessageID || card.ID != legacyProofCandidate.RaceID {
		return errors.New("worker did not verify the selected candidate")
	}
	return f.fail
}

func (f *legacyProofFixture) ConfirmLegacyResult(_ context.Context, candidate usecase.RacingLegacyResult) (bool, error) {
	f.confirms++
	if candidate != legacyProofCandidate || f.reads != 1 {
		return false, errors.New("candidate changed between worker verification and confirmation")
	}
	f.proofExists = !f.changed
	return f.proofExists, nil
}

func TestLegacyResultWorkerConfirmsOnlyAfterVerification(t *testing.T) {
	for _, tc := range []struct {
		name, outcome string
		fail          error
		changed       bool
	}{
		{name: "confirmed", outcome: "confirmed_at_database_time"},
		{name: "candidate changed", outcome: "candidate_changed", changed: true},
		{name: "mismatch", outcome: "message_mismatch", fail: ErrRacingLegacyResultMismatch},
		{name: "deleted", outcome: "message_missing", fail: ErrRacingNarrationMissing},
		{name: "forbidden", outcome: "permission", fail: ErrRacingDeliveryPermission},
		{name: "timeout", outcome: "timeout", fail: context.DeadlineExceeded},
		{name: "rate limit", outcome: "rate_limit", fail: &racingRateLimit{delay: time.Minute}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &legacyProofFixture{fail: tc.fail, changed: tc.changed}
			w := &RacingLegacyResultWorker{Store: f, Reader: f, Verifier: f}
			race, outcome, err := w.RunOnce(t.Context(), "111", "222")
			if race != legacyProofCandidate.RaceID || outcome != tc.outcome || !errors.Is(err, tc.fail) {
				t.Fatalf("outcome: %q %q %v", race, outcome, err)
			}
			if f.reads != 1 || (f.confirms == 1) != (tc.fail == nil) {
				t.Fatalf("reads=%d confirms=%d", f.reads, f.confirms)
			}
			if f.proofExists || tc.outcome == "rate_limit" {
				if _, outcome, err := w.RunOnce(t.Context(), "111", "222"); outcome != "" || err != nil || f.reads != 1 {
					t.Fatalf("repeated lookup: %q %v, reads=%d", outcome, err, f.reads)
				}
			}
			if tc.outcome == "rate_limit" && f.candidates != 1 {
				t.Fatalf("looked for more candidates during Retry-After: %d", f.candidates)
			}
		})
	}
}
