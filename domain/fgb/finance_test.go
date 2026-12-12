package fgb

import (
	"math"
	"math/rand"
	"testing"
	"time"
)

func TestApplyBoundaries(t *testing.T) {
	tests := []struct {
		name  string
		start Balances
		delta Delta
		want  Balances
		fail  bool
	}{
		{"hold", Balances{Available: 100, Debt: 20}, Delta{Available: -30, Held: 30}, Balances{Available: 70, Held: 30, Debt: 20}, false},
		{"insufficient", Balances{Available: 10}, Delta{Available: -11}, Balances{}, true},
		{"minimum delta", Balances{Available: math.MaxInt64}, Delta{Available: math.MinInt64}, Balances{}, true},
		{"balance overflow", Balances{Available: math.MaxInt64}, Delta{Available: 1}, Balances{}, true},
		{"asset sum overflow", Balances{Available: math.MaxInt64}, Delta{Held: 1}, Balances{}, true},
		{"debt overflow", Balances{Debt: math.MaxInt64}, Delta{Debt: 1}, Balances{}, true},
		{"invalid input", Balances{Available: -1}, Delta{Available: 1}, Balances{}, true},
		{"invalid input assets", Balances{Available: math.MaxInt64, Held: 1}, Delta{Held: -1}, Balances{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Apply(tt.start, tt.delta)
			if (err != nil) != tt.fail || (!tt.fail && got != tt.want) {
				t.Fatalf("Apply(%+v, %+v) = %+v, %v; want %+v, failure %v", tt.start, tt.delta, got, err, tt.want, tt.fail)
			}
		})
	}
}

func TestStakeAndPayout(t *testing.T) {
	for _, stake := range []int64{-10, 0, 9, 11, 299, 301, math.MaxInt64} {
		if ValidStake(stake) {
			t.Errorf("accepted stake %d", stake)
		}
		if _, err := Payout(stake, 15); err == nil {
			t.Errorf("paid invalid stake %d", stake)
		}
	}
	for _, stake := range []int64{10, 20, 290, 300} {
		if !ValidStake(stake) {
			t.Errorf("rejected stake %d", stake)
		}
	}
	for _, odds := range []int{-1, 0, 10, 1001, math.MaxInt} {
		if _, err := Payout(10, odds); err == nil {
			t.Errorf("paid invalid odds %d", odds)
		}
	}
	for _, tt := range []struct {
		stake int64
		odds  int
		want  int64
	}{{10, 11, 11}, {300, 1000, 30000}, {10, 17, 17}} {
		got, err := Payout(tt.stake, tt.odds)
		if err != nil || got != tt.want {
			t.Errorf("Payout(%d, %d) = %d, %v; want %d", tt.stake, tt.odds, got, err, tt.want)
		}
	}
}

func TestLoanAndRepayProperties(t *testing.T) {
	rng := rand.New(rand.NewSource(22))
	for range 10000 {
		b := Balances{Available: rng.Int63n(250), Held: rng.Int63n(250), Debt: rng.Int63n(1000)}
		loan := Loan(b)
		afterLoan, err := Apply(b, loan)
		if err != nil || afterLoan.NetWorth() != b.NetWorth() || afterLoan.Available+afterLoan.Held != max(int64(100), b.Available+b.Held) {
			t.Fatalf("loan invariant: before %+v, delta %+v, after %+v, error %v", b, loan, afterLoan, err)
		}
		repay := Repay(afterLoan)
		afterRepay, err := Apply(afterLoan, repay)
		if err != nil || afterRepay.NetWorth() != afterLoan.NetWorth() || afterRepay.Held != b.Held || (afterRepay.Available != 0 && afterRepay.Debt != 0) {
			t.Fatalf("repay invariant: before %+v, delta %+v, after %+v, error %v", afterLoan, repay, afterRepay, err)
		}
	}
	if _, err := Apply(Balances{Debt: math.MaxInt64}, Loan(Balances{Debt: math.MaxInt64})); err == nil {
		t.Fatal("loan exceeding integer debt limit was accepted")
	}
}

func TestTicketDeltas(t *testing.T) {
	initial, err := Apply(Balances{}, InitialGrant())
	if err != nil || initial.Available != 1000 {
		t.Fatalf("initial grant: %+v, %v", initial, err)
	}
	reserved, err := Apply(initial, Reserve(300))
	if err != nil || reserved != (Balances{Available: 700, Held: 300}) {
		t.Fatalf("reserve: %+v, %v", reserved, err)
	}
	released, err := Apply(reserved, Release(300))
	if err != nil || released != initial {
		t.Fatalf("release: %+v, %v", released, err)
	}
	forfeited, err := Apply(reserved, Forfeit(300))
	if err != nil || forfeited != (Balances{Available: 700}) {
		t.Fatalf("forfeit: %+v, %v", forfeited, err)
	}
	win, err := Win(300, 25)
	if err != nil {
		t.Fatal(err)
	}
	winner, err := Apply(reserved, win)
	if err != nil || winner != (Balances{Available: 1450}) {
		t.Fatalf("winner: %+v, %v", winner, err)
	}
	if _, err := Apply(winner, win); err == nil {
		t.Fatal("second payout spent nonexistent held funds")
	}
	if _, err := Win(0, 25); err == nil {
		t.Fatal("invalid winning stake was accepted")
	}
}

func TestActiveBoundary(t *testing.T) {
	opened := time.Date(2027, 1, 1, 0, 0, 0, 0, time.FixedZone("JST", 9*60*60))
	lastPurchase := opened.Add(10 * 24 * time.Hour)
	for _, tt := range []struct {
		name             string
		joined           bool
		opened, last, at time.Time
		want             bool
	}{
		{"opening", true, opened, time.Time{}, opened, true},
		{"before opening", true, opened, time.Time{}, opened.Add(-time.Nanosecond), false},
		{"just before dormancy", true, opened, time.Time{}, opened.Add(28*24*time.Hour - time.Nanosecond), true},
		{"exact dormancy", true, opened, time.Time{}, opened.Add(28 * 24 * time.Hour), false},
		{"purchase extends", true, opened, lastPurchase, lastPurchase.Add(28*24*time.Hour - time.Nanosecond), true},
		{"purchase boundary", true, opened, lastPurchase, lastPurchase.Add(28 * 24 * time.Hour), false},
		{"left", false, opened, lastPurchase, lastPurchase, false},
		{"missing opening", true, time.Time{}, time.Time{}, opened, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := Active(tt.joined, tt.opened, tt.last, tt.at); got != tt.want {
				t.Errorf("Active() = %v; want %v", got, tt.want)
			}
		})
	}
}

func TestRoleWeeklyAndLeave(t *testing.T) {
	var role Role
	for i := 0; i < 3; i++ {
		var err error
		role, err = role.Weekly(1)
		if err != nil {
			t.Fatal(err)
		}
	}
	if role != (Role{Desired: true, Consecutive: 3, Maximum: 3, Total: 3, Granted: 1}) {
		t.Fatalf("after debt weeks: %+v", role)
	}
	left := role.Leave()
	if left != (Role{Maximum: 3, Total: 3, Granted: 1}) {
		t.Fatalf("after leave: %+v", left)
	}
	role, err := role.Weekly(0)
	if err != nil || role != (Role{Maximum: 3, Total: 3, Granted: 1, Escaped: 1}) {
		t.Fatalf("after repayment: %+v, %v", role, err)
	}
	role, err = role.Weekly(0)
	if err != nil || role.Escaped != 1 {
		t.Fatalf("repeated debt-free week: %+v, %v", role, err)
	}
	if _, err := (Role{Total: math.MaxInt64}).Weekly(1); err == nil {
		t.Fatal("statistics overflow was accepted")
	}
	if _, err := (Role{Desired: true, Escaped: math.MaxInt64}).Weekly(0); err == nil {
		t.Fatal("escape overflow was accepted")
	}
	if _, err := (Role{}).Weekly(-1); err == nil {
		t.Fatal("negative debt was accepted")
	}
}

func TestPayoutForStandardContract(t *testing.T) {
	for _, tc := range []struct {
		stake              int64
		tenths, floor, cap int
		limit, want        int64
		ok                 bool
	}{
		{1000, 10, 10, 10000, StandardStakeLimit, 1000, true},
		{1000, 11, 10, 10000, StandardStakeLimit, 1100, true},
		{1000, 10000, 10, 10000, StandardStakeLimit, 1000000, true},
		{1010, 20, 10, 10000, StandardStakeLimit, 0, false},
		{310, 20, 11, 1000, LegacyStakeLimit, 0, false},
		{10, 10, 10, 1000, LegacyStakeLimit, 0, false},
		{10, 9, 10, 1000, StandardStakeLimit, 0, false},
		{10, 21, 10, 20, StandardStakeLimit, 0, false},
	} {
		got, err := PayoutForStandardContract(tc.stake, tc.tenths, tc.floor, tc.cap, tc.limit)
		if got != tc.want || (err == nil) != tc.ok {
			t.Errorf("%+v: payout %d, error %v", tc, got, err)
		}
	}
	if _, err := Payout(10, 10); err == nil {
		t.Fatal("old single-win contract accepted 1.0×")
	}
}
