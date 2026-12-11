// Package fgb contains the pure calculations for the game's virtual currency.
package fgb

import (
	"errors"
	"math"
	"time"
)

var ErrInvalidBalance = errors.New("invalid or overflowing balance")

type Balances struct {
	Available int64
	Held      int64
	Debt      int64
}

type Delta struct {
	Available int64
	Held      int64
	Debt      int64
}

// Apply validates both the original balance and the entire resulting balance.
// Keeping total assets within int64 also makes NetWorth safe to calculate.
func Apply(b Balances, d Delta) (Balances, error) {
	if b.Available < 0 || b.Held < 0 || b.Debt < 0 || b.Available > math.MaxInt64-b.Held {
		return Balances{}, ErrInvalidBalance
	}
	available, okAvailable := addNonnegative(b.Available, d.Available)
	held, okHeld := addNonnegative(b.Held, d.Held)
	debt, okDebt := addNonnegative(b.Debt, d.Debt)
	if !okAvailable || !okHeld || !okDebt || available > math.MaxInt64-held {
		return Balances{}, ErrInvalidBalance
	}
	return Balances{Available: available, Held: held, Debt: debt}, nil
}

func addNonnegative(value, delta int64) (int64, bool) {
	if delta > 0 && value > math.MaxInt64-delta {
		return 0, false
	}
	if delta < 0 && delta < -value {
		return 0, false
	}
	return value + delta, true
}

// NetWorth requires balances validated by Apply.
func (b Balances) NetWorth() int64 {
	return b.Available + b.Held - b.Debt
}

const (
	LegacyStakeLimit   int64 = 300
	StandardStakeLimit int64 = 1000
	StakeUnit          int64 = 10
)

func ValidStake(stake int64) bool {
	return ValidStakeForLimit(stake, LegacyStakeLimit)
}

func ValidStakeForLimit(stake, limit int64) bool {
	return (limit == LegacyStakeLimit || limit == StandardStakeLimit) && stake >= StakeUnit && stake <= limit && stake%StakeUnit == 0
}

// Payout returns the gross payout, including the original stake.
func Payout(stake int64, oddsTenths int) (int64, error) {
	return StandardPayout(stake, oddsTenths, 1000)
}

// StandardPayout takes the validated frozen ceiling of a normal racing ticket.
func StandardPayout(stake int64, oddsTenths, ceiling int) (int64, error) {
	return PayoutForStandardContract(stake, oddsTenths, 11, ceiling, LegacyStakeLimit)
}

// PayoutForStandardContract applies the frozen limits before computing the
// gross payout. A winning multiplier of 1.0 returns the stake.
func PayoutForStandardContract(stake int64, oddsTenths, floor, ceiling int, limit int64) (int64, error) {
	if !ValidStakeForLimit(stake, limit) || floor < 10 || (limit == LegacyStakeLimit && floor < 11) ||
		oddsTenths < floor || ceiling > 10000 || oddsTenths > ceiling || stake > math.MaxInt64/int64(oddsTenths) {
		return 0, errors.New("invalid stake or odds")
	}
	return stake * int64(oddsTenths) / 10, nil
}

func InitialGrant() Delta { return Delta{Available: 1000} }

// Reserve, Release and Forfeit require a valid stake. Apply must be used to
// check the resulting balances, and the ticket transition must be atomic.
func Reserve(stake int64) Delta { return Delta{Available: -stake, Held: stake} }

func Release(stake int64) Delta { return Delta{Available: stake, Held: -stake} }

func Forfeit(stake int64) Delta { return Delta{Held: -stake} }

func Win(stake int64, oddsTenths int) (Delta, error) {
	payout, err := Payout(stake, oddsTenths)
	if err != nil {
		return Delta{}, err
	}
	return Delta{Available: payout, Held: -stake}, nil
}

// Loan returns the daily top-up for an active account with valid balances.
func Loan(b Balances) Delta {
	if b.Available >= 100 || b.Held >= 100-b.Available {
		return Delta{}
	}
	amount := 100 - b.Available - b.Held
	return Delta{Available: amount, Debt: amount}
}

// Repay uses available funds only. Apply validates its result and any overflow.
func Repay(b Balances) Delta {
	amount := min(b.Available, b.Debt)
	return Delta{Available: -amount, Debt: -amount}
}

// Active uses the opening time until the first purchase. Exactly 28 days after
// the reference time the account is inactive, regardless of local time zone.
func Active(joined bool, opened, lastPurchase, at time.Time) bool {
	if !joined || opened.IsZero() || at.IsZero() {
		return false
	}
	reference := opened
	if !lastPurchase.IsZero() {
		reference = lastPurchase
	}
	return !at.Before(reference) && at.Before(reference.Add(28*24*time.Hour))
}

type Role struct {
	Desired     bool
	Consecutive int64
	Maximum     int64
	Total       int64
	Granted     int64
	Escaped     int64
}

// Weekly updates the role after weekly repayment has been applied.
func (r Role) Weekly(debt int64) (Role, error) {
	if debt < 0 || r.Consecutive < 0 || r.Maximum < 0 || r.Total < 0 || r.Granted < 0 || r.Escaped < 0 {
		return Role{}, errors.New("invalid role statistics or debt")
	}
	if debt > 0 {
		if r.Consecutive == math.MaxInt64 || r.Total == math.MaxInt64 || (!r.Desired && r.Granted == math.MaxInt64) {
			return Role{}, errors.New("role statistics overflow")
		}
		r.Consecutive++
		r.Total++
		r.Maximum = max(r.Maximum, r.Consecutive)
		if !r.Desired {
			r.Granted++
		}
		r.Desired = true
		return r, nil
	}
	if r.Desired {
		if r.Escaped == math.MaxInt64 {
			return Role{}, errors.New("role statistics overflow")
		}
		r.Escaped++
	}
	r.Desired = false
	r.Consecutive = 0
	return r, nil
}

// Leave clears the requested role without treating departure as repayment.
func (r Role) Leave() Role {
	r.Desired = false
	r.Consecutive = 0
	return r
}
