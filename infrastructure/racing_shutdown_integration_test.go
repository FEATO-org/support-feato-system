package infrastructure

import (
	"context"
	"errors"
	"testing"

	"github.com/FEATO-org/support-feato-system/usecase"
)

type cancelBeforeCommit struct {
	usecase.RacingFinanceStore
	cancel context.CancelFunc
}

func (s cancelBeforeCommit) Transact(ctx context.Context, work func(usecase.RacingFinanceTx) error) error {
	return s.RacingFinanceStore.Transact(ctx, func(tx usecase.RacingFinanceTx) error {
		if err := work(tx); err != nil {
			return err
		}
		// 台帳と receipt を書いた後、Commit の直前に終了シグナル相当の取消。
		s.cancel()
		return ctx.Err()
	})
}

func TestRacingShutdownRecoveryMariaDB(t *testing.T) {
	db := p5Database(t, "SFS_RACING_SHUTDOWN_TEST_DSN")
	newStore := func() *RacingFinanceRepository {
		store := NewRacingFinanceRepository(db)
		store.fixtureUnmanaged = true
		return store
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	interrupted := usecase.NewRacingFinance(cancelBeforeCommit{newStore(), cancel})
	if err := interrupted.Join(ctx, "501", "601", usecase.FGBConsentVersion); !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupt: %v", err)
	}
	const count = "SELECT (SELECT COUNT(*) FROM fgb_accounts) + (SELECT COUNT(*) FROM fgb_ledger) + (SELECT COUNT(*) FROM fgb_receipts)"
	if p5Count(t, db, count) != 0 {
		t.Fatal("partial transaction after shutdown")
	}
	// 再起動後に完了し、その応答も届かなかったとして同一 ID で再照合する。
	for range 2 {
		restarted := usecase.NewRacingFinance(newStore())
		if err := restarted.Join(t.Context(), "501", "601", usecase.FGBConsentVersion); err != nil {
			t.Fatal(err)
		}
		account, err := restarted.Account(t.Context(), "501")
		if err != nil || account.Balance.Available != 1000 ||
			p5Count(t, db, "SELECT COUNT(*) FROM fgb_receipts") != 1 ||
			p5Count(t, db, "SELECT COUNT(*) FROM fgb_ledger") != 2 {
			t.Fatalf("grant or receipt duplicated: %v", err)
		}
	}
}
