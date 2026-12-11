package usecase

import (
	"errors"
	"math"
	"testing"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

func settlementFixture() (FinanceRace, []RacingSettlementTicket) {
	r := FinanceRace{ID: "2026-12-07/01", State: Settled, ResultID: "result:2026-12-07/01",
		Input:  &racing.EngineInput{RaceID: "2026-12-07/01"},
		Odds:   &racing.OddsSnapshot{RaceID: "2026-12-07/01", Version: racing.OddsVersion},
		Result: &racing.EngineResult{RaceID: "2026-12-07/01"}}
	for i := 1; i <= 4; i++ {
		r.Input.Entries = append(r.Input.Entries, racing.EngineEntry{Horse: racing.Horse{ID: i}, Number: i})
		r.Odds.Entries = append(r.Odds.Entries, racing.OddsEntry{HorseID: i, Probability: 0.25, Tenths: 10 + i*10})
		r.Result.Finish = append(r.Result.Finish, racing.EngineFinish{HorseID: i, Number: i, Rank: i})
	}
	rows := []RacingSettlementTicket{
		{Ticket: FinanceTicket{ID: 1, RaceID: r.ID, User: "10", HorseID: 1, Kind: racing.TicketWin, Selection: []int{1}, SelectionKey: "1", OddsVersion: "1", RuleVersion: "1", OddsTenths: 20, Stake: 100, Payout: 200, Status: TicketWon, ResultID: r.ResultID}, Ledger: RacingSettlementLedger{Count: 1, User: "10", Kind: "payout", ResultID: r.ResultID, Delta: fgb.Delta{Available: 200, Held: -100}}},
		{Ticket: FinanceTicket{ID: 2, RaceID: r.ID, User: "20", HorseID: 2, Kind: racing.TicketWin, Selection: []int{2}, SelectionKey: "2", OddsVersion: "1", RuleVersion: "1", OddsTenths: 30, Stake: 100, Status: TicketLost, ResultID: r.ResultID}, Ledger: RacingSettlementLedger{Count: 1, User: "20", Kind: "loss", ResultID: r.ResultID, Delta: fgb.Delta{Held: -100}}},
		{Ticket: FinanceTicket{ID: 3, RaceID: r.ID, User: "10", Status: TicketCancelled}},
		{Ticket: FinanceTicket{ID: 4, RaceID: r.ID, User: "10", Status: TicketReplaced}},
	}
	return r, rows
}

func TestRacingAggregateSettlement(t *testing.T) {
	r, rows := settlementFixture()
	got, err := racingAggregateSettlement(r, rows)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Owners) != 2 || got.Owners[0].User != "10" || got.Owners[0].Net != 100 || got.Owners[1].Net != -100 || len(got.Owners[0].Tickets) != 1 {
		t.Fatalf("unexpected owners: %+v", got.Owners)
	}
	r.State, r.ResultID, r.Result = Refunded, "cancel:"+r.ID, nil
	rows = rows[:1]
	rows[0].Ticket.Status, rows[0].Ticket.ResultID, rows[0].Ticket.Payout = TicketRefunded, r.ResultID, 100
	rows[0].Ledger.Kind, rows[0].Ledger.ResultID, rows[0].Ledger.Delta.Available = "refund", r.ResultID, 100
	got, err = racingAggregateSettlement(r, rows)
	if err != nil || len(got.Owners) != 1 || got.Owners[0].Net != 0 {
		t.Fatalf("refund: %+v %v", got, err)
	}
}

func TestRacingAggregateSettlementRejectsInconsistentState(t *testing.T) {
	tests := map[string]func(*FinanceRace, []RacingSettlementTicket){
		"open":                           func(_ *FinanceRace, rows []RacingSettlementTicket) { rows[0].Ticket.Status = TicketOpen },
		"wrong result":                   func(_ *FinanceRace, rows []RacingSettlementTicket) { rows[0].Ledger.ResultID = "wrong" },
		"missing ledger":                 func(_ *FinanceRace, rows []RacingSettlementTicket) { rows[0].Ledger.Count = 0 },
		"duplicate ledger":               func(_ *FinanceRace, rows []RacingSettlementTicket) { rows[0].Ledger.Count = 2 },
		"wrong owner":                    func(_ *FinanceRace, rows []RacingSettlementTicket) { rows[0].Ledger.User = "20" },
		"wrong payout":                   func(_ *FinanceRace, rows []RacingSettlementTicket) { rows[0].Ticket.Payout = math.MaxInt64 },
		"cancelled with terminal ledger": func(_ *FinanceRace, rows []RacingSettlementTicket) { rows[2].Ledger.Count = 1 },
		"missing finish":                 func(r *FinanceRace, _ []RacingSettlementTicket) { r.Result.Finish = nil },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			r, rows := settlementFixture()
			mutate(&r, rows)
			_, err := racingAggregateSettlement(r, rows)
			if !errors.Is(err, ErrFinanceInvariant) {
				t.Fatalf("expected invariant error, got %v", err)
			}
		})
	}
}

func TestCertifiedReturnOfStakeCountsAsWinningTicket(t *testing.T) {
	r, _ := settlementFixture()
	r.Input.Entries = append(r.Input.Entries, racing.EngineEntry{Horse: racing.Horse{ID: 5}, Number: 5})
	r.Result.Finish = append(r.Result.Finish, racing.EngineFinish{HorseID: 5, Rank: 5, Number: 5})
	r.Odds.Entries = append(r.Odds.Entries, racing.OddsEntry{HorseID: 5, Probability: 0.0025, Tenths: 1000})
	for i := range r.Odds.Entries {
		r.Odds.Entries[i].Probability = 0.0025
		r.Odds.Entries[i].Tenths = 1000
	}
	r.Odds.Entries[0].Rating, r.Odds.Entries[0].Probability, r.Odds.Entries[0].Tenths = 120, 0.99, 11
	if err := racing.FreezeCertifiedOdds(r.Odds, racing.StandardSales{Place: true}, racing.StandardProfileR2C); err != nil {
		t.Fatal(err)
	}
	rule, odds, ok := r.Odds.StandardQuote(racing.TicketPlace, "1")
	if !ok || odds != 10 {
		t.Fatalf("expected certified return of stake, got %d", odds)
	}
	ticket := FinanceTicket{ID: 42, RaceID: r.ID, User: "10", HorseID: 1, Kind: racing.TicketPlace, Selection: []int{1},
		SelectionKey: "1", OddsVersion: rule.ModelVersion, RuleVersion: rule.Version, OddsTenths: odds, Stake: 1000, Payout: 1000,
		Status: TicketWon, ResultID: r.ResultID}
	projection, err := racingAggregateSettlement(r, []RacingSettlementTicket{{Ticket: ticket, Ledger: RacingSettlementLedger{
		Count: 1, User: "10", Kind: "payout", ResultID: r.ResultID, Delta: fgb.Delta{Available: 1000, Held: -1000}}}})
	if err != nil || len(projection.Owners) != 1 || projection.Owners[0].Tickets[0].Status != TicketWon {
		t.Fatalf("return of stake changed settlement status: %+v, %v", projection, err)
	}
	var totals RacingTotals
	if err := totals.add(ticket); err != nil {
		t.Fatal(err)
	}
	totals.rate()
	if totals.Bets != 1 || totals.ROI == nil || *totals.ROI != 1 {
		t.Fatalf("return of stake affects ROI incorrectly: %+v", totals)
	}
}
