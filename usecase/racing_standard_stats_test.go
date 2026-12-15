package usecase

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

type standardRankFixture struct {
	RacingReadSnapshot
	tickets  []FinanceTicket
	accounts []FinanceAccount
}

func (f standardRankFixture) View(_ context.Context, work func(RacingReadSnapshot) error) error {
	return work(f)
}

func (f standardRankFixture) WalkWin5Tickets(RacingPeriod, string, func(Win5FinalTicket) error) error {
	return nil
}

func (f standardRankFixture) Accounts() ([]FinanceAccount, error) {
	return f.accounts, nil
}

func (f standardRankFixture) WalkSettledTickets(_ RacingPeriod, _ string, visit func(FinanceTicket) error) error {
	for _, ticket := range f.tickets {
		if err := visit(ticket); err != nil {
			return err
		}
	}
	return nil
}

func TestStandardROIFiveSettledTickets(t *testing.T) {
	f := standardRankFixture{accounts: []FinanceAccount{
		{User: "1", Joined: true}, {User: "2", Joined: true}, {User: "3", Joined: true}, {User: "4", Joined: true},
		{User: "5", Joined: false}, {User: "6", Joined: true},
	}}
	kinds := []racing.StandardKind{racing.TicketWin, racing.TicketPlace, racing.TicketQuinella, racing.TicketExacta, racing.TicketPlace}
	for _, status := range []string{TicketOpen, TicketCancelled, TicketReplaced, TicketRefunded} {
		f.tickets = append(f.tickets, FinanceTicket{User: "1", Stake: 10, Status: status})
	}
	for i := range 10 {
		f.tickets = append(f.tickets, FinanceTicket{User: "4", RaceID: "historical", Stake: 10, Payout: 20, Status: TicketWon})
		if i < 5 {
			f.tickets = append(f.tickets,
				FinanceTicket{User: "3", RaceID: FinanceRaceID("2027-01-04", i+1), Stake: 10, Status: TicketLost},
				FinanceTicket{User: "2", Kind: kinds[i], RaceID: "same race", Stake: 10, Payout: 11, Status: TicketWon},
				FinanceTicket{User: "5", RaceID: "left", Stake: 10, Payout: 100, Status: TicketWon},
				FinanceTicket{User: "6", RaceID: "same ratio", Stake: 20, Payout: 22, Status: TicketWon},
				FinanceTicket{User: "7", RaceID: "unknown", Stake: 10, Payout: 100, Status: TicketWon})
		}
		if i < 4 {
			f.tickets = append(f.tickets, FinanceTicket{User: "1", Stake: 10, Status: TicketLost})
		}
	}
	rows, err := NewRacingRead(f).FGRanking(context.Background(), true)
	if err != nil || len(rows) != 4 {
		t.Fatalf("rank rows: %+v, %v", rows, err)
	}
	wantUsers := []string{"4", "2", "6", "3"}
	wantRank := []int{1, 2, 2, 4}
	wantTickets := []int64{10, 5, 5, 5}
	wantROI := []float64{2, 1.1, 1.1, 0}
	for i, row := range rows {
		if row.User != wantUsers[i] || row.Rank != wantRank[i] || row.Tickets != wantTickets[i] || row.ROI == nil || *row.ROI != wantROI[i] || row.NetWorth != 0 {
			t.Errorf("row %d: %+v", i, row)
		}
	}
	var total RacingTotals
	for _, ticket := range f.tickets {
		if ticket.User == "2" {
			if err := total.add(ticket); err != nil {
				t.Fatal(err)
			}
		}
	}
	if total.Bets != 5 || total.Races != 1 {
		t.Fatalf("purchase and race counts conflated: %+v", total)
	}
}

func TestFGBNetWorthUsesJoinedNotActivityOrConsent(t *testing.T) {
	f := standardRankFixture{accounts: []FinanceAccount{
		{User: "2002", Joined: true, ConsentVersion: "2", Balance: fgb.Balances{Available: 60, Held: 70, Debt: 30}},
		{User: "2004", Joined: false, ConsentVersion: FGBConsentVersion, Balance: fgb.Balances{Available: 1000}},
		{User: "2003", Joined: true, ConsentVersion: "1", Balance: fgb.Balances{Debt: 20}},
		{User: "2001", Joined: true, ConsentVersion: FGBConsentVersion, Balance: fgb.Balances{Available: 100}},
	}}
	ranks, err := NewRacingRead(f).FGRanking(t.Context(), false)
	if err != nil || len(ranks) != 3 {
		t.Fatal(ranks, err)
	}
	for i, want := range []FGBRank{{User: "2001", Rank: 1, NetWorth: 100}, {User: "2002", Rank: 1, NetWorth: 100}, {User: "2003", Rank: 3, NetWorth: -20}} {
		if ranks[i] != want {
			t.Fatal(ranks)
		}
	}
	raw, err := json.Marshal(ranks)
	if err != nil || strings.Contains(string(raw), "2001") || strings.Contains(string(raw), "User") {
		t.Fatalf("ID in ranking JSON %s: %v", raw, err)
	}
}

type weeklyRoleVersionTx struct {
	RacingFinanceTx
	kind string
}

func (f *weeklyRoleVersionTx) SaveWeeklyRoleTransition(_, _, _, kind string, _, _ fgb.Role) error {
	f.kind = kind
	return nil
}

func TestFGBRankingPreservesWeeklyRoleConsent(t *testing.T) {
	for version, want := range map[string]string{"1": "withheld", "2": "continued", "3": "continued", "unknown": "withheld"} {
		tx := new(weeklyRoleVersionTx)
		err := recordWeeklyRole(tx, "event", "week", FinanceAccount{ConsentVersion: version}, fgb.Role{}, "continued")
		if err != nil || tx.kind != want {
			t.Fatalf("weekly role for v%s: got %q %v", version, tx.kind, err)
		}
	}
}
