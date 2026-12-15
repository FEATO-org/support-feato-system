package usecase

import (
	"errors"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

type bonusFinanceFixture struct {
	RacingFinanceTx
	rows   []FinanceTicket
	writes []FinanceLedgerEntry
}

func (f *bonusFinanceFixture) Win5Event(string) (Win5Event, error) {
	return Win5Event{}, ErrFinanceMissing
}
func (f *bonusFinanceFixture) Receipt(string) (FinanceReceipt, error) {
	return FinanceReceipt{}, ErrFinanceMissing
}
func (f *bonusFinanceFixture) WeeklyBonusTickets(string) ([]FinanceTicket, error) { return f.rows, nil }
func (f *bonusFinanceFixture) Now() time.Time                                     { return time.Unix(3, 0) }
func (f *bonusFinanceFixture) AppendLedger(l FinanceLedgerEntry) error {
	f.writes = append(f.writes, l)
	return nil
}

func TestWeeklyBonusCheckedAmounts(t *testing.T) {
	tx := &bonusFinanceFixture{}
	for _, status := range []string{TicketOpen, TicketCancelled, TicketReplaced, TicketRefunded} {
		tx.rows = append(tx.rows, FinanceTicket{Status: status, User: "1", Stake: 10, Payout: 5000})
	}
	tx.rows = append(tx.rows, FinanceTicket{Status: TicketWon, User: "1", Stake: 10, Payout: 1010})
	totals, err := weeklyBonusTotals(tx, "2027-01-04")
	if err != nil || totals["1"].Bets != 1 || totals["1"].Payout != 1010 {
		t.Fatal(totals, err)
	}
	account := FinanceAccount{User: "1", Balance: fgb.Balances{Available: 10, Held: 90, Debt: 200}}
	stats := WeeklyBonusSummary{Week: "2027-01-04", Rule: "V2"}
	a, err := stats.award(tx, &account, totals["1"])
	if err != nil || a.Tier != 1 || a.Profit != 1000 || a.Amount != 500 ||
		account.Balance != (fgb.Balances{Available: 510, Held: 90, Debt: 200}) || len(tx.writes) != 1 {
		t.Fatal(a, account, tx.writes, err)
	}
	if _, err := stats.award(tx, &account, RacingTotals{}); err != nil || len(tx.writes) != 1 {
		t.Fatal("zero award ledger")
	}
	account.Balance = fgb.Balances{Available: math.MaxInt64}
	if _, err := stats.award(tx, &account, totals["1"]); !errors.Is(err, ErrFinanceInvariant) || len(tx.writes) != 1 {
		t.Fatal("balance overflow accepted", err)
	}
	stats.Total = math.MaxInt64
	if _, err := stats.award(tx, &account, totals["1"]); !errors.Is(err, ErrFinanceInvariant) || len(tx.writes) != 1 {
		t.Fatal("summary overflow accepted", err)
	}
	tx.rows = append(tx.rows, FinanceTicket{Status: TicketWon, User: "1", Stake: 10, Payout: math.MaxInt64})
	if _, err := weeklyBonusTotals(tx, "2027-01-04"); !errors.Is(err, ErrFinanceInvariant) {
		t.Fatal("payout overflow accepted", err)
	}
	for _, total := range []RacingTotals{{Stake: math.MaxInt64}, {Bets: math.MaxInt64}} {
		if err := total.add(FinanceTicket{Stake: 10, Status: TicketLost}); !errors.Is(err, ErrFinanceInvariant) {
			t.Fatal("invalid aggregate", err)
		}
	}
}

func TestWeeklyBonusTrialRollovers(t *testing.T) {
	model, err := newBonusTrial(25001, 2)
	if err != nil {
		t.Fatal(err)
	}
	rule := racing.StandardRule{Kind: racing.TicketWin, MinTenths: 10, MaxTenths: 1000}
	for i := range model.economy.agents {
		a := &model.economy.agents[i]
		if a.Strategy != "roll_restart" && a.Strategy != "roll_stop" {
			continue
		}
		s := model.states[a.ID]
		trade := func(price int, won, refund bool) {
			t.Helper()
			model.quotes = []bonusProbeQuote{{rule: rule, price: price, hit: won}}
			if err := model.trade(a, a.opened, refund); err != nil {
				t.Fatal(err)
			}
		}
		trade(13, true, false)
		trade(11, true, false)
		if s.roll != 140 || a.Payout != 273 {
			t.Fatal("truncation", s, a)
		}
		trade(30, false, true)
		if s.roll != 140 || a.Refund != 140 || a.Stake != 230 {
			t.Fatal("refund changed continuation", s, a)
		}
		trade(40, true, false)
		if s.roll != 300 {
			t.Fatal("missing cap", s)
		}
		trade(20, false, false)
		if s.roll != 100 || s.stop != (a.Strategy == "roll_stop") {
			t.Fatal("loss", s)
		}
	}
	if err := model.endWeek(); err != nil {
		t.Fatal(err)
	}
	for _, s := range model.states {
		if s.roll != 100 || s.stop {
			t.Fatal("weekly state leaked")
		}
	}
}

func TestWeeklyBonusTrialControl(t *testing.T) {
	for _, p := range []int64{-1, 0, 999, 1000, 4999, 5000, 5001} {
		if trialGrant(0, p) != 0 || trialGrant(2, p) != fgb.WeeklyBonus(p) || trialGrant(3, p)*2 != fgb.WeeklyBonus(p) ||
			p >= 1000 && trialGrant(1, p) != 500 {
			t.Fatal("wrong control", p)
		}
	}
	sample, err := SimulateWeeklyBonus(t.Context(), 25001, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sample.Slots != 14 || len(sample.Cutoffs[1]) != 4 {
		t.Fatal("bad sample size")
	}
	for name, base := range sample.Cutoffs[1]["V0"] {
		if base.Bonus != 0 || base.Paid != 0 {
			t.Fatal("control awarded")
		}
		// 初週最終まで比較群の残高差は生じない。購入額・確定払戻・乱数を照合。
		for _, m := range sample.Cutoffs[1] {
			r := m[name]
			if r.Stake != base.Stake || r.Payout != base.Payout || r.Bets != base.Bets || !reflect.DeepEqual(r.Profit, base.Profit) {
				t.Fatal("different input", name)
			}
		}
	}
	if len(sample.Cutoffs[1]["V0"]) != 18 {
		t.Fatal("missing strategy")
	}
}
