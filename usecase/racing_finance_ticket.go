package usecase

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
)

type FinanceBet struct {
	User, RaceID, Interaction string
	HorseID                   int
	Stake                     int64
	ExpectedTicketID          int64
	ExpectedOddsTenths        int
}

type FinanceBetReceipt struct {
	Ticket FinanceTicket
	Replay bool
}

func (s *RacingFinance) Purchase(ctx context.Context, bet FinanceBet) (FinanceBetReceipt, error) {
	return s.updateTicket(ctx, bet, "purchase")
}

func (s *RacingFinance) Change(ctx context.Context, bet FinanceBet) (FinanceBetReceipt, error) {
	return s.updateTicket(ctx, bet, "change")
}

func (s *RacingFinance) CancelTicket(ctx context.Context, id, user, interaction string) (FinanceBetReceipt, error) {
	return s.updateTicket(ctx, FinanceBet{User: user, RaceID: id, Interaction: interaction}, "cancel")
}

func (s *RacingFinance) CancelConfirmedTicket(ctx context.Context, id, user, interaction string, expected int64) (FinanceBetReceipt, error) {
	if expected <= 0 {
		return FinanceBetReceipt{}, ErrInvalidBet
	}
	return s.updateTicket(ctx, FinanceBet{User: user, RaceID: id, Interaction: interaction, ExpectedTicketID: expected}, "cancel")
}

func (s *RacingFinance) updateTicket(ctx context.Context, bet FinanceBet, action string) (FinanceBetReceipt, error) {
	var receipt FinanceBetReceipt
	if !snowflake(bet.Interaction) {
		return receipt, ErrInvalidBet
	}
	key := "interaction:" + bet.Interaction
	fingerprint := fmt.Sprintf("%s:%s:%s:%d:%d", action, bet.User, bet.RaceID, bet.HorseID, bet.Stake)
	if bet.ExpectedTicketID > 0 {
		fingerprint += fmt.Sprintf(":ticket:%d", bet.ExpectedTicketID)
	}
	if bet.ExpectedOddsTenths > 0 {
		fingerprint += fmt.Sprintf(":odds:%d", bet.ExpectedOddsTenths)
	}
	err := s.store.Transact(ctx, func(tx RacingFinanceTx) error {
		replay, err := financeReplay(tx, key, fingerprint, &receipt.Ticket)
		receipt.Replay = replay
		if replay || err != nil {
			return err
		}
		p, err := racingPermission(tx)
		if err != nil {
			return err
		}
		if !p.CanCollect() || action != "cancel" && (!s.admissions || p.Mode != RacingActive) {
			return ErrFinanceState
		}
		if !snowflake(bet.User) {
			return ErrInvalidBet
		}
		if _, _, err := splitFinanceRaceID(bet.RaceID); err != nil {
			return ErrInvalidBet
		}
		if action != "cancel" && (!fgb.ValidStake(bet.Stake) || bet.HorseID <= 0) {
			return ErrInvalidBet
		}
		r, err := tx.Race(bet.RaceID)
		if err != nil {
			return err
		}
		if r.State != BettingOpen || !tx.Now().Before(r.Scheduled.Add(-5*time.Minute)) {
			return ErrBettingClosed
		}
		a, err := tx.Account(bet.User)
		if errors.Is(err, ErrFinanceMissing) {
			return ErrParticipation
		}
		if err != nil {
			return err
		}
		if action != "cancel" && (!a.Joined || a.ConsentVersion != FGBConsentVersion) {
			return ErrParticipation
		}
		old, err := tx.CurrentTicket(bet.RaceID, bet.User)
		switch {
		case err != nil && !errors.Is(err, ErrFinanceMissing):
			return err
		case action == "purchase" && err == nil:
			return ErrFinanceConflict
		case action != "purchase" && err != nil:
			return err
		}
		if bet.ExpectedTicketID > 0 && old.ID != bet.ExpectedTicketID {
			return ErrFinanceConflict
		}
		if action == "cancel" {
			receipt.Ticket, err = releaseFinanceTicket(tx, &a, old, TicketCancelled, "ticket cancellation")
		} else {
			receipt.Ticket, err = makeFinanceTicket(tx, &a, r, old, bet, p)
		}
		if err != nil {
			return err
		}
		if bet.ExpectedOddsTenths != 0 && receipt.Ticket.OddsTenths != bet.ExpectedOddsTenths {
			return ErrFinanceConflict
		}
		if err := tx.SaveAccount(a); err != nil {
			return err
		}
		return saveFinanceReceipt(tx, key, fingerprint, receipt.Ticket)
	})
	if err != nil {
		return FinanceBetReceipt{}, err
	}
	return receipt, nil
}

func makeFinanceTicket(tx RacingFinanceTx, a *FinanceAccount, r FinanceRace, old FinanceTicket, bet FinanceBet, permission RacingPermission) (FinanceTicket, error) {
	var ticket FinanceTicket
	if r.Odds == nil {
		return ticket, ErrFinanceInvariant
	}
	for _, e := range r.Odds.Entries {
		if e.HorseID == bet.HorseID {
			ticket.OddsTenths = e.Tenths
			break
		}
	}
	if ticket.OddsTenths == 0 {
		return ticket, ErrInvalidBet
	}
	if !a.Active(tx.Now()) {
		now := tx.Now().In(financeJST)
		midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, financeJST)
		if permission.CanLend(midnight) {
			if err := financeLoan(tx, a, now.Format(financeDate)); err != nil {
				return ticket, err
			}
		}
	}
	if old.ID != 0 {
		if _, err := releaseFinanceTicket(tx, a, old, TicketReplaced, "ticket change"); err != nil {
			return ticket, err
		}
	}
	if a.Balance.Available < bet.Stake {
		return ticket, ErrInsufficientFunds
	}
	ticket.RaceID, ticket.User, ticket.HorseID, ticket.Stake = bet.RaceID, bet.User, bet.HorseID, bet.Stake
	ticket.Status, ticket.Created = TicketOpen, tx.Now()
	id, err := tx.InsertTicket(ticket)
	if err != nil {
		return ticket, err
	}
	ticket.ID = id
	if err := writeFinanceLedger(tx, a, "reserve", strconv.FormatInt(id, 10), "single-win ticket", "", fgb.Reserve(ticket.Stake)); err != nil {
		return ticket, err
	}
	a.LastPurchase = tx.Now()
	return ticket, nil
}

func releaseFinanceTicket(tx RacingFinanceTx, a *FinanceAccount, ticket FinanceTicket, status, reason string) (FinanceTicket, error) {
	if err := writeFinanceLedger(tx, a, "release", strconv.FormatInt(ticket.ID, 10), reason, "", fgb.Release(ticket.Stake)); err != nil {
		return ticket, err
	}
	ticket.Status = status
	return ticket, tx.FinishTicket(ticket.ID, status, 0, "")
}

func settleFinanceTicket(tx RacingFinanceTx, ticket FinanceTicket, resultID string, winner int) error {
	if resultID == "" {
		return ErrFinanceInvariant
	}
	a, err := tx.Account(ticket.User)
	if err != nil {
		return err
	}
	status, kind := TicketLost, "loss"
	delta := fgb.Forfeit(ticket.Stake)
	switch {
	case winner == 0:
		status, kind, delta = TicketRefunded, "refund", fgb.Release(ticket.Stake)
	case winner == ticket.HorseID:
		status, kind = TicketWon, "payout"
		delta, err = fgb.Win(ticket.Stake, ticket.OddsTenths)
		if err != nil {
			return err
		}
	}
	ref := strconv.FormatInt(ticket.ID, 10)
	if err := writeFinanceLedger(tx, &a, kind, ref, resultID, "", delta); err != nil {
		return err
	}
	if err := tx.SaveAccount(a); err != nil {
		return err
	}
	return tx.FinishTicket(ticket.ID, status, delta.Available, resultID)
}
