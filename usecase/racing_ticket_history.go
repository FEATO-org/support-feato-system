package usecase

import (
	"fmt"
	"slices"
	"strings"
)

// 本人履歴の1ページ内に限り、同じ競走の凍結表を共有する。
// 保存キーの馬ID順は表示順ではない。改名後も発売時の馬番・馬名を使う。
type ticketHistoryCache map[string]FinanceRace

func (cache ticketHistoryCache) label(tx RacingReadSnapshot, ticket FinanceTicket) (string, error) {
	race, ok := cache[ticket.RaceID]
	if !ok {
		var err error
		race, err = tx.Race(ticket.RaceID)
		if err != nil {
			return "", err
		}
		if err := ValidateFinanceOdds(race); err != nil {
			return "", err
		}
		cache[ticket.RaceID] = race
	}
	if _, err := ValidateFinanceTicket(ticket, race); err != nil {
		return "", err
	}
	selected := make([]PublicFinanceEntry, 0, len(ticket.Selection))
	for _, id := range ticket.Selection {
		for _, e := range race.Input.Entries {
			if e.Horse.ID != id {
				continue
			}
			if e.Number < 1 || e.Number > len(race.Input.Entries) || e.Horse.Name == "" ||
				slices.ContainsFunc(selected, func(other PublicFinanceEntry) bool { return other.Number == e.Number }) {
				return "", ErrFinanceInvariant
			}
			selected = append(selected, PublicFinanceEntry{Number: e.Number, Name: e.Horse.Name})
			break
		}
	}
	if len(selected) != len(ticket.Selection) {
		return "", ErrFinanceInvariant
	}
	separator := "→"
	if !ticket.Kind.Ordered() {
		separator = "－"
		sortTicketByBibs(selected)
	}
	labels := make([]string, 0, len(selected))
	for _, e := range selected {
		labels = append(labels, fmt.Sprintf("%d番 %s", e.Number, e.Name))
	}
	return strings.Join(labels, separator), nil
}

// 順不同の券は本人履歴・個別表示ともに、内部IDではなく発売時の馬番順で並べる。
func sortTicketByBibs(selected []PublicFinanceEntry) {
	slices.SortFunc(selected, func(a, b PublicFinanceEntry) int { return a.Number - b.Number })
}
