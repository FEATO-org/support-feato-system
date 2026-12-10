package usecase

import (
	"context"
	"math"
	"sort"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
)

// RacingSettlementLedger is the terminal ledger entry associated with a ticket.
type RacingSettlementLedger struct {
	Count                int64
	User, Kind, ResultID string
	Delta                fgb.Delta
}

type RacingSettlementTicket struct {
	Ticket FinanceTicket
	Ledger RacingSettlementLedger
}

// RacingSettlementOwner is internal data. Callers must project explicitly
// before displaying anything publicly.
type RacingSettlementOwner struct {
	User               string
	Tickets            []FinanceTicket
	Stake, Payout, Net int64
}

type RacingSettlement struct {
	Race   PublicFinanceRace
	Owners []RacingSettlementOwner
}

// SettlementForRace reads the race, terminal tickets and settlement ledger in
// one repeatable-read snapshot. An inconsistent result is never published.
func (s *RacingRead) SettlementForRace(ctx context.Context, id string) (out RacingSettlement, err error) {
	if _, _, err := splitFinanceRaceID(id); err != nil {
		return out, err
	}
	err = s.store.View(ctx, func(tx RacingReadSnapshot) error {
		r, err := tx.Race(id)
		if err != nil {
			return err
		}
		if r.State != Settled && r.State != Refunded {
			return ErrFinanceState
		}
		if r.ResultID == "" || r.SettledAt.IsZero() {
			return ErrFinanceInvariant
		}
		reader, ok := tx.(interface {
			SettlementTickets(string) ([]RacingSettlementTicket, error)
		})
		if !ok {
			return ErrFinanceState
		}
		tickets, err := reader.SettlementTickets(id)
		if err != nil {
			return err
		}
		out, err = racingAggregateSettlement(r, tickets)
		return err
	})
	if err != nil {
		return RacingSettlement{}, err
	}
	return out, nil
}

func racingAggregateSettlement(r FinanceRace, rows []RacingSettlementTicket) (RacingSettlement, error) {
	out := RacingSettlement{Race: r.public()}
	if r.Input == nil || r.Odds == nil {
		return out, ErrFinanceInvariant
	}
	winner := 0
	if r.State == Settled {
		if r.Result == nil || r.Result.RaceID != r.ID {
			return out, ErrFinanceInvariant
		}
		for _, finish := range r.Result.Finish {
			if finish.Rank == 1 {
				if winner != 0 {
					return out, ErrFinanceInvariant
				}
				winner = finish.HorseID
			}
		}
		if winner == 0 {
			return out, ErrFinanceInvariant
		}
	}
	horses := make(map[int]bool, len(r.Input.Entries))
	for _, entry := range r.Input.Entries {
		horses[entry.Horse.ID] = true
	}
	owners := make(map[string]*RacingSettlementOwner)
	for _, row := range rows {
		t := row.Ticket
		if t.RaceID != r.ID || t.ID <= 0 || !snowflake(t.User) {
			return RacingSettlement{}, ErrFinanceInvariant
		}
		if t.Status == TicketCancelled || t.Status == TicketReplaced {
			if row.Ledger.Count != 0 || t.ResultID != "" || t.Payout != 0 {
				return RacingSettlement{}, ErrFinanceInvariant
			}
			continue
		}
		if t.Status == TicketOpen {
			return RacingSettlement{}, ErrFinanceInvariant
		}
		payout, err := fgb.Payout(t.Stake, t.OddsTenths)
		if err != nil || !horses[t.HorseID] || t.ResultID != r.ResultID {
			return RacingSettlement{}, ErrFinanceInvariant
		}
		kind := ""
		switch t.Status {
		case TicketWon:
			if r.State != Settled || t.HorseID != winner || t.Payout != payout {
				return RacingSettlement{}, ErrFinanceInvariant
			}
			kind = "payout"
		case TicketLost:
			if r.State != Settled || t.HorseID == winner || t.Payout != 0 {
				return RacingSettlement{}, ErrFinanceInvariant
			}
			kind = "loss"
		case TicketRefunded:
			if r.State != Refunded || t.Payout != t.Stake {
				return RacingSettlement{}, ErrFinanceInvariant
			}
			kind = "refund"
		default:
			return RacingSettlement{}, ErrFinanceInvariant
		}
		l := row.Ledger
		if l.Count != 1 || l.User != t.User || l.Kind != kind || l.ResultID != r.ResultID || l.Delta.Available != t.Payout || l.Delta.Held != -t.Stake || l.Delta.Debt != 0 {
			return RacingSettlement{}, ErrFinanceInvariant
		}
		owner := owners[t.User]
		if owner == nil {
			owner = &RacingSettlementOwner{User: t.User}
			owners[t.User] = owner
		}
		if owner.Stake > math.MaxInt64-t.Stake || owner.Payout > math.MaxInt64-t.Payout {
			return RacingSettlement{}, ErrFinanceInvariant
		}
		owner.Stake += t.Stake
		owner.Payout += t.Payout
		owner.Tickets = append(owner.Tickets, t)
	}
	for _, owner := range owners {
		owner.Net = owner.Payout - owner.Stake
		out.Owners = append(out.Owners, *owner)
	}
	sort.Slice(out.Owners, func(i, j int) bool { return out.Owners[i].User < out.Owners[j].User })
	return out, nil
}
