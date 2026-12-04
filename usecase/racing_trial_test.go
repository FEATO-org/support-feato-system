package usecase

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

type trialFixture struct {
	RacingReadSnapshot
	now     time.Time
	races   []FinanceRace
	tickets []FinanceTicket
	ledger  []RacingLedgerRow
}

func (f trialFixture) View(_ context.Context, work func(RacingReadSnapshot) error) error {
	return work(f)
}
func (f trialFixture) Now() time.Time                      { return f.now }
func (f trialFixture) Accounts() ([]FinanceAccount, error) { return nil, nil }
func inTrialPeriod(p RacingPeriod, t time.Time) bool {
	return (p.From.IsZero() || !t.Before(p.From)) && (p.To.IsZero() || t.Before(p.To))
}
func (f trialFixture) WalkRaces(p RacingPeriod, visit func(FinanceRace) error) error {
	for _, r := range f.races {
		if inTrialPeriod(p, r.Scheduled) {
			if err := visit(r); err != nil {
				return err
			}
		}
	}
	return nil
}
func (f trialFixture) WalkSettledTickets(p RacingPeriod, user string, visit func(FinanceTicket) error) error {
	for _, ticket := range f.tickets {
		if user != "" && ticket.User != user {
			continue
		}
		if ticket.Status != TicketWon && ticket.Status != TicketLost {
			continue
		}
		for _, r := range f.races {
			if r.ID == ticket.RaceID && r.State == Settled && inTrialPeriod(p, r.Scheduled) {
				if err := visit(ticket); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
func (f trialFixture) WalkLedger(p RacingPeriod, user string, visit func(RacingLedgerRow) error) error {
	for _, l := range f.ledger {
		if (user == "" || user == l.User) && inTrialPeriod(p, l.At) {
			if err := visit(l); err != nil {
				return err
			}
		}
	}
	return nil
}

func TestRacingTrialDisentanglesROIsAndJSTBoundaries(t *testing.T) {
	p, err := RacingDates("2027-01-04", "2027-01-11")
	if err != nil || p.From.UTC().Format(time.RFC3339) != "2027-01-03T15:00:00Z" {
		t.Fatalf("JST period %+v, %v", p, err)
	}
	if _, err := RacingDates("2027-01-11", "2027-01-04"); err == nil {
		t.Fatal("accepted reversed interval")
	}
	race := func(id, version string, at time.Time, head, winner int) FinanceRace {
		r := FinanceRace{ID: id, Scheduled: at, State: Settled, Input: &racing.EngineInput{Race: racing.Race{Division: 1, Distance: 1600}},
			Odds: &racing.OddsSnapshot{Version: version}, Result: &racing.EngineResult{Finish: []racing.EngineFinish{{HorseID: winner, Rank: 1}}}}
		for i := 1; i <= head; i++ {
			div := 1
			if i == head {
				div = 2
			}
			r.Input.Entries = append(r.Input.Entries, racing.EngineEntry{Horse: racing.Horse{ID: i, Division: div}})
			price := 20
			if i == head {
				price = 80
			}
			r.Odds.Entries = append(r.Odds.Entries, racing.OddsEntry{HorseID: i, Tenths: price})
		}
		return r
	}
	time1 := p.From.Add(time.Hour)
	time2 := time1.Add(24 * time.Hour)
	line := func(kind string, at time.Time, d fgb.Delta, b fgb.Balances) RacingLedgerRow {
		return RacingLedgerRow{FinanceLedgerEntry: FinanceLedgerEntry{User: "9001", Kind: kind, At: at, Delta: d, After: b}}
	}
	f := trialFixture{now: p.To.Add(time.Hour), races: []FinanceRace{
		race("a", "1", p.From, 4, 1),
		race("b", "other-fixture-version", time2, 6, 6),
		{ID: "c", Scheduled: time2, State: ResultConfirmed},
		{ID: "d", Scheduled: time2, State: Refunded},
		race("exclusive", "1", p.To, 4, 1),
	}, tickets: []FinanceTicket{
		{RaceID: "a", User: "9001", HorseID: 1, Status: TicketWon, Stake: 20, Payout: 40},
		{RaceID: "b", User: "9002", HorseID: 2, Status: TicketLost, Stake: 50},
		{RaceID: "b", User: "9002", HorseID: 6, Status: TicketReplaced, Stake: 90},
		{RaceID: "d", User: "9001", HorseID: 1, Status: TicketRefunded, Stake: 100, Payout: 100},
	}, ledger: []RacingLedgerRow{
		line("grant", p.From.Add(-time.Minute), fgb.Delta{Available: 1000}, fgb.Balances{Available: 1000}),
		line("loan", time1, fgb.Delta{Available: 50, Debt: 50}, fgb.Balances{Available: 1050, Debt: 50}),
		line("repayment", time2, fgb.Delta{Available: -20, Debt: -20}, fgb.Balances{Available: 1030, Debt: 30}),
		line("correction", time2, fgb.Delta{Available: -10}, fgb.Balances{Available: 1020, Debt: 30}),
		line("leave", p.To, fgb.Delta{}, fgb.Balances{Available: 1020, Debt: 30}),
	}}
	got, err := NewRacingRead(f).TrialReport(t.Context(), p, false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Completed != 2 || got.AwaitingSettlement != 1 || got.Refunded != 1 || got.Starts != 10 || got.FavoriteWins != 1 {
		t.Fatalf("race counts %+v", got)
	}
	check := func(n *float64, want float64) {
		t.Helper()
		if n == nil || math.Abs(*n-want) > 1e-12 {
			t.Fatalf("want %.8f, got %v", want, n)
		}
	}
	check(got.FavoriteWinRate, .5)
	check(got.UniformRaceROI, (2.0/4+8.0/6)/2)
	check(got.EqualEntrantROI, 1)
	check(got.FixedFavoriteROI, 1)
	check(got.Trading["all"].ROI, 40.0/70)
	check(got.StakeHHI, (20.0*20+50*50)/(70*70))
	if got.RaceGroups["odds_version/other-fixture-version"] != 1 || got.Trading["popularity/1"].Bets != 1 {
		t.Fatal("version/tied popularity incorrect")
	}
	if got.Participation.Retention == nil || *got.Participation.Retention != 1 || got.Participation.Leaves != 0 ||
		got.Ledger.NetChange.Int64() != -10 || got.Ledger.Loan.Int64() != 50 || got.Ledger.Repayment.Int64() != 20 ||
		got.Ledger.Correction.Int64() != -10 || got.NetWorth.Median != 990 || got.Debt.Median != 30 {
		t.Fatalf("ledger / retention %+v", got)
	}
}
