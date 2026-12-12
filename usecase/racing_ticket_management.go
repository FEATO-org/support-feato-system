package usecase

import (
	"context"
	"errors"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
)

// RacingTicketManagement is a private, consistent view of one owner's race.
type RacingTicketManagement struct {
	Card              PublicRacingCard
	Account           FinanceAccount
	Tickets           []FinanceTicket
	History           []FinanceTicket
	Total, Additional int64
}

// TicketManagement takes no mutation lock. Every value is revalidated in the
// finance transaction after confirmation.
func (s *RacingRead) TicketManagement(ctx context.Context, user, race string) (out RacingTicketManagement, err error) {
	if !snowflake(user) {
		return out, ErrInvalidBet
	}
	err = s.store.View(ctx, func(tx RacingReadSnapshot) error {
		var e error
		out.Account, e = tx.Account(user)
		if errors.Is(e, ErrFinanceMissing) {
			return ErrParticipation
		}
		if e != nil {
			return e
		}
		if race == "" {
			out.Card, e = nextRacingCard(tx)
		} else {
			out.Card, e = racingCardID(tx, race)
		}
		if e != nil {
			return e
		}
		reader, ok := tx.(interface {
			CurrentTickets(string, string) ([]FinanceTicket, error)
		})
		if !ok {
			return ErrFinanceState
		}
		out.Tickets, e = reader.CurrentTickets(out.Card.ID, user)
		if e != nil {
			return e
		}
		if reader, ok := tx.(interface {
			TicketsForRace(string, string) ([]FinanceTicket, error)
		}); ok {
			out.History, e = reader.TicketsForRace(user, out.Card.ID)
			if e != nil {
				return e
			}
		}
		limit := out.Card.PurchaseLimit()
		for _, ticket := range out.Tickets {
			if !fgb.ValidStakeForLimit(ticket.Stake, limit) || out.Total > limit-ticket.Stake {
				return ErrFinanceInvariant
			}
			out.Total += ticket.Stake
		}
		out.Additional = max(int64(0), min(limit-out.Total, out.Account.Balance.Available)) / fgb.StakeUnit * fgb.StakeUnit
		return nil
	})
	return
}
