package usecase

import (
	"context"
	"testing"
)

type standardRankFixture struct {
	RacingReadSnapshot
	tickets []FinanceTicket
}

func (f standardRankFixture) View(_ context.Context, work func(RacingReadSnapshot) error) error {
	return work(f)
}

func (f standardRankFixture) RankingConsents() (map[string]string, error) {
	return map[string]string{"1": "four", "2": "five in one", "3": "five races", "4": "historical ten"}, nil
}

func (f standardRankFixture) Account(user string) (FinanceAccount, error) {
	return FinanceAccount{User: user}, nil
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
	var f standardRankFixture
	for _, status := range []string{TicketOpen, TicketCancelled, TicketReplaced, TicketRefunded} {
		f.tickets = append(f.tickets, FinanceTicket{User: "1", Stake: 10, Status: status})
	}
	for i := range 10 {
		f.tickets = append(f.tickets, FinanceTicket{User: "4", RaceID: "historical", Stake: 10, Payout: 20, Status: TicketWon})
		if i < 5 {
			f.tickets = append(f.tickets,
				FinanceTicket{User: "3", RaceID: FinanceRaceID("2027-01-04", i+1), Stake: 10, Status: TicketLost},
				FinanceTicket{User: "2", RaceID: "same race", Stake: 10, Payout: 11, Status: TicketWon})
		}
		if i < 4 {
			f.tickets = append(f.tickets, FinanceTicket{User: "1", Stake: 10, Status: TicketLost})
		}
	}
	rows, err := NewRacingRead(f).FGRanking(context.Background(), true)
	if err != nil || len(rows) != 3 {
		t.Fatalf("rank rows: %+v, %v", rows, err)
	}
	wantNames := []string{"historical ten", "five in one", "five races"}
	wantROI := []float64{2, 1.1, 0}
	for i, row := range rows {
		if row.Name != wantNames[i] || row.AccountROI == nil || *row.AccountROI != wantROI[i] {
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
