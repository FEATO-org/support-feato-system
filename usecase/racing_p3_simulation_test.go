package usecase

import (
	"context"
	"testing"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
)

func TestP3SimulationUsesSameRacesAndBalancedLedger(t *testing.T) {
	plain, err := SimulateRacingP3(context.Background(), 25001, 2)
	if err != nil {
		t.Fatal(err)
	}
	withEconomy, err := SimulateRacingP3Economy(context.Background(), 25001, 2)
	if err != nil {
		t.Fatal(err)
	}
	if plain.Races != 28 || plain.Races != withEconomy.Races || plain.Starts != withEconomy.Starts || plain.RaceBrierSum != withEconomy.RaceBrierSum || plain.RaceLogLossSum != withEconomy.RaceLogLossSum {
		t.Fatal("economic operations changed the underlying races or odds")
	}
	e := withEconomy.Economy
	if e == nil || len(e.Agents) != 100 || len(e.Weeks) != 14 || e.LedgerMismatch != 0 {
		t.Fatalf("invalid economic report: %+v", e)
	}
	for _, a := range e.Agents {
		if a.Balance.Held != 0 || a.Balance.NetWorth() != 1000+a.Payout-a.Stake || a.Balance.Debt != a.Loan-a.Repayment {
			t.Fatalf("agent %d has inconsistent balances", a.ID)
		}
	}
}

func TestP3NoLoanDoesNotConsumeDailyKey(t *testing.T) {
	e, err := newP3Economy(1)
	if err != nil {
		t.Fatal(err)
	}
	a := &e.agents[0]
	if err := e.loan(a, e.nextDay); err != nil {
		t.Fatal(err)
	}
	for _, stake := range []int64{300, 300, 300, 100} {
		if err := e.apply(a, fgb.Reserve(stake)); err != nil {
			t.Fatal(err)
		}
		if err := e.apply(a, fgb.Forfeit(stake)); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.loan(a, e.nextDay); err != nil {
		t.Fatal(err)
	}
	if a.Balance.Available != 100 || a.Balance.Debt != 100 || a.LoanDays != 1 {
		t.Fatalf("unexpected balance after reactivation: %+v", a.Balance)
	}
	if err := e.loan(a, e.nextDay); err != nil {
		t.Fatal(err)
	}
	if a.Balance.Debt != 100 || a.LoanDays != 1 {
		t.Fatal("duplicate same-day loan")
	}
}

func TestP3CancellationRemovesActualStart(t *testing.T) {
	plain, err := SimulateRacingP3(context.Background(), 25001, 12)
	if err != nil {
		t.Fatal(err)
	}
	economic, err := SimulateRacingP3Economy(context.Background(), 25001, 12)
	if err != nil {
		t.Fatal(err)
	}
	if economic.Economy.CancelledRaces != 1 {
		t.Fatalf("expected one cancellation, got %d", economic.Economy.CancelledRaces)
	}
	if plain.RaceBrierSum == economic.RaceBrierSum {
		t.Fatal("cancellation did not affect subsequent actual-start history")
	}
}
