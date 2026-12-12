package usecase

import (
	"testing"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

func TestStandardMixedStructureVerifiesIntegerMinimum(t *testing.T) {
	entries := []racing.OddsEntry{{HorseID: 1, Probability: .25}, {HorseID: 2, Probability: .25},
		{HorseID: 3, Probability: .25}, {HorseID: 4, Probability: .25}}
	d, err := racing.NewRankDistribution(entries, 7.5)
	if err != nil {
		t.Fatal(err)
	}
	var tickets []standardStructureTicket
	for _, entry := range entries {
		tickets = append(tickets, standardStructureTicket{rule: racing.LegacyWinRule(), selection: []int{entry.HorseID}, price: 36})
	}
	if certified, profit, _ := checkMixedStandardStructure(d, entries, tickets); !certified || profit != 0 {
		t.Fatalf("safe uniform book: certified=%t, profit=%d", certified, profit)
	}
	for i := range tickets {
		tickets[i].price = 50
	}
	certified, profit, used := checkMixedStandardStructure(d, entries, tickets)
	if certified || profit != 30 || !used[racing.TicketWin] {
		t.Fatalf("missed integer witness: certified=%t profit=%d used=%v", certified, profit, used)
	}
}
