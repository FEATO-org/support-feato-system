package usecase

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

type FinanceBet struct {
	User, RaceID, Interaction string
	HorseID                   int
	Stake                     int64
	ExpectedTicketID          int64
	ExpectedOddsTenths        int
	Kind                      racing.StandardKind
	Selection                 []int
	ExpectedOddsVersion       string
	ExpectedRuleVersion       string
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

// Standard methods bind a new, versioned operation to the exact quote and
// expected active ticket. Legacy methods keep their original receipts.
func (s *RacingFinance) PurchaseStandard(ctx context.Context, bet FinanceBet) (FinanceBetReceipt, error) {
	return s.updateStandardTicket(ctx, bet, "purchase")
}

func (s *RacingFinance) ChangeStandard(ctx context.Context, bet FinanceBet) (FinanceBetReceipt, error) {
	return s.updateStandardTicket(ctx, bet, "change")
}

func (s *RacingFinance) CancelStandard(ctx context.Context, id, user, interaction string, expected int64) (FinanceBetReceipt, error) {
	return s.updateStandardTicket(ctx, FinanceBet{RaceID: id, User: user, Interaction: interaction, ExpectedTicketID: expected}, "cancel")
}

type FinanceCancelReceipt struct {
	Tickets []FinanceTicket
	Replay  bool
}

func (s *RacingFinance) CancelAll(ctx context.Context, id, user, interaction string, expected []int64) (FinanceCancelReceipt, error) {
	if len(expected) == 0 || int64(len(expected)) > fgb.StandardStakeLimit/fgb.StakeUnit {
		return FinanceCancelReceipt{}, ErrInvalidBet
	}
	expected = slices.Clone(expected)
	slices.Sort(expected)
	if expected[0] <= 0 || len(slices.Compact(slices.Clone(expected))) != len(expected) {
		return FinanceCancelReceipt{}, ErrInvalidBet
	}
	bet := FinanceBet{RaceID: id, User: user, Interaction: interaction}
	return s.runTicketOperation(ctx, bet, "cancel-all", "", expected, nil)
}

func (s *RacingFinance) updateStandardTicket(ctx context.Context, bet FinanceBet, action string) (FinanceBetReceipt, error) {
	if bet.HorseID != 0 || bet.ExpectedTicketID < 0 || action != "purchase" && bet.ExpectedTicketID <= 0 {
		return FinanceBetReceipt{}, ErrInvalidBet
	}
	key := ""
	if action != "cancel" {
		ids, normalized, err := racing.NormalizeStandardSelection(bet.Kind, bet.Selection)
		if err != nil || bet.ExpectedOddsTenths <= 0 || bet.ExpectedOddsVersion == "" || bet.ExpectedRuleVersion == "" {
			return FinanceBetReceipt{}, ErrInvalidBet
		}
		bet.Selection, key = ids, normalized
	}
	out, err := s.runTicketOperation(ctx, bet, action, key, nil, nil)
	return singleTicketReceipt(out, err)
}

func (s *RacingFinance) updateTicket(ctx context.Context, bet FinanceBet, action string) (FinanceBetReceipt, error) {
	if bet.Kind != "" || len(bet.Selection) != 0 || bet.ExpectedOddsVersion != "" || bet.ExpectedRuleVersion != "" {
		return FinanceBetReceipt{}, ErrInvalidBet
	}
	fingerprint := fmt.Sprintf("%s:%s:%s:%d:%d", action, bet.User, bet.RaceID, bet.HorseID, bet.Stake)
	if bet.ExpectedTicketID > 0 {
		fingerprint += fmt.Sprintf(":ticket:%d", bet.ExpectedTicketID)
	}
	if bet.ExpectedOddsTenths > 0 {
		fingerprint += fmt.Sprintf(":odds:%d", bet.ExpectedOddsTenths)
	}
	if action != "cancel" {
		bet.Kind, bet.Selection = racing.TicketWin, []int{bet.HorseID}
	}
	out, err := s.runTicketOperation(ctx, bet, action, strconv.Itoa(bet.HorseID), nil, &fingerprint)
	return singleTicketReceipt(out, err)
}

func singleTicketReceipt(out FinanceCancelReceipt, err error) (FinanceBetReceipt, error) {
	if err != nil {
		return FinanceBetReceipt{}, err
	}
	if len(out.Tickets) != 1 {
		return FinanceBetReceipt{}, ErrFinanceInvariant
	}
	return FinanceBetReceipt{Ticket: out.Tickets[0], Replay: out.Replay}, nil
}

func (s *RacingFinance) runTicketOperation(ctx context.Context, bet FinanceBet, action, selectionKey string, expected []int64, legacyFingerprint *string) (FinanceCancelReceipt, error) {
	var out FinanceCancelReceipt
	if !snowflake(bet.Interaction) || !snowflake(bet.User) {
		return out, ErrInvalidBet
	}
	if _, _, err := splitFinanceRaceID(bet.RaceID); err != nil {
		return out, ErrInvalidBet
	}
	key := "interaction:" + bet.Interaction
	legacy := legacyFingerprint != nil
	fingerprint := ""
	if legacy {
		fingerprint = *legacyFingerprint
	} else {
		body, err := json.Marshal(struct {
			Action      string
			Bet         FinanceBet
			Selection   string
			ExpectedIDs []int64
		}{action, bet, selectionKey, expected})
		if err != nil {
			return out, err
		}
		fingerprint = "standard:1:" + string(body)
	}
	err := s.store.Transact(ctx, func(tx RacingFinanceTx) error {
		var single FinanceTicket
		var response any = &out.Tickets
		if legacy {
			response = &single
		}
		replay, err := financeReplay(tx, key, fingerprint, response)
		out.Replay = replay
		if replay || err != nil {
			if legacy && replay {
				out.Tickets = []FinanceTicket{single}
			}
			return err
		}
		cancel := action == "cancel" || action == "cancel-all"
		permission, err := racingPermission(tx)
		if err != nil {
			return err
		}
		if !permission.CanCollect() || !cancel && (!s.admissions || permission.Mode != RacingActive) {
			return ErrFinanceState
		}
		r, err := tx.Race(bet.RaceID)
		if err != nil {
			return err
		}
		if r.State != BettingOpen || !tx.Now().Before(r.Scheduled.Add(-5*time.Minute)) {
			return ErrBettingClosed
		}
		if err := ValidateFinanceOdds(r); err != nil {
			return err
		}
		a, err := tx.Account(bet.User)
		if errors.Is(err, ErrFinanceMissing) {
			return ErrParticipation
		}
		if err != nil {
			return err
		}
		if !cancel && (!a.Joined || a.ConsentVersion != FGBConsentVersion) {
			return ErrParticipation
		}
		active, err := tx.CurrentTickets(r.ID, bet.User)
		if err != nil {
			return err
		}
		total, wins, err := activeTicketTotals(active, r, bet.User)
		if err != nil {
			return err
		}
		if action == "cancel-all" {
			out.Tickets, err = cancelTicketSet(tx, &a, active, expected)
		} else {
			var next FinanceTicket
			next, err = applyTicketOperation(tx, &a, r, bet, action, selectionKey, active, total, wins, legacy, permission)
			out.Tickets = []FinanceTicket{next}
			single = next
		}
		if err != nil {
			return err
		}
		if err := tx.SaveAccount(a); err != nil {
			return err
		}
		return saveFinanceReceipt(tx, key, fingerprint, response)
	})
	if err != nil {
		return FinanceCancelReceipt{}, err
	}
	return out, nil
}

func activeTicketTotals(active []FinanceTicket, r FinanceRace, user string) (total int64, wins int, err error) {
	keys := make(map[[2]string]bool, len(active))
	for _, t := range active {
		if _, err := ValidateFinanceTicket(t, r); err != nil {
			return 0, 0, err
		}
		key := [2]string{string(t.Kind), t.SelectionKey}
		if t.User != user || t.Status != TicketOpen || keys[key] || t.Payout != 0 || t.ResultID != "" || total > FinancePurchaseLimit(r)-t.Stake {
			return 0, 0, ErrFinanceInvariant
		}
		keys[key] = true
		total += t.Stake
		if t.Kind == racing.TicketWin {
			wins++
		}
	}
	if wins > 1 && (r.Odds.Standard == nil || !r.Odds.Standard.Multi) {
		return 0, 0, ErrFinanceInvariant
	}
	return total, wins, nil
}

func cancelTicketSet(tx RacingFinanceTx, a *FinanceAccount, active []FinanceTicket, expected []int64) ([]FinanceTicket, error) {
	slices.SortFunc(active, func(a, b FinanceTicket) int { return cmp.Compare(a.ID, b.ID) })
	if len(active) != len(expected) {
		return nil, ErrFinanceConflict
	}
	for i, t := range active {
		if t.ID != expected[i] {
			return nil, ErrFinanceConflict
		}
	}
	for i, t := range active {
		next, err := releaseFinanceTicket(tx, a, t, TicketCancelled, "ticket cancellation")
		if err != nil {
			return nil, err
		}
		active[i] = next
	}
	return active, nil
}

func applyTicketOperation(tx RacingFinanceTx, a *FinanceAccount, r FinanceRace, bet FinanceBet, action, key string,
	active []FinanceTicket, total int64, wins int, legacy bool, permission RacingPermission) (FinanceTicket, error) {
	var old, same FinanceTicket
	for _, t := range active {
		if t.ID == bet.ExpectedTicketID {
			old = t
		}
		if t.Kind == bet.Kind && t.SelectionKey == key {
			same = t
		}
	}
	if legacy {
		switch {
		case action == "purchase" && len(active) != 0:
			return FinanceTicket{}, ErrFinanceConflict
		case action != "purchase" && len(active) == 0 && bet.ExpectedTicketID == 0:
			return FinanceTicket{}, ErrFinanceMissing
		case action != "purchase" && bet.ExpectedTicketID == 0 && len(active) == 1:
			old = active[0]
		}
		if action != "purchase" && old.Kind != racing.TicketWin {
			return FinanceTicket{}, ErrFinanceConflict
		}
	}
	if bet.ExpectedTicketID > 0 && old.ID == 0 {
		return FinanceTicket{}, ErrFinanceConflict
	}
	if action == "cancel" {
		return releaseFinanceTicket(tx, a, old, TicketCancelled, "ticket cancellation")
	}
	limit := FinancePurchaseLimit(r)
	if !fgb.ValidStakeForLimit(bet.Stake, limit) {
		return FinanceTicket{}, ErrInvalidBet
	}
	if legacy {
		if same.ID != 0 && same.ID != old.ID {
			return FinanceTicket{}, ErrFinanceConflict
		}
	} else if same.ID != old.ID || action == "purchase" && old.ID != 0 && r.Odds.Standard == nil {
		return FinanceTicket{}, ErrFinanceConflict
	}
	rule, odds, ok := r.Odds.StandardQuote(bet.Kind, key)
	if !ok {
		return FinanceTicket{}, ErrInvalidBet
	}
	if (bet.ExpectedOddsTenths != 0 && bet.ExpectedOddsTenths != odds) || !legacy &&
		(bet.ExpectedOddsVersion != rule.ModelVersion || bet.ExpectedRuleVersion != rule.Version) {
		return FinanceTicket{}, ErrFinanceConflict
	}
	if bet.Kind == racing.TicketWin && old.Kind != racing.TicketWin && wins > 0 &&
		(r.Odds.Standard == nil || !r.Odds.Standard.Multi) {
		return FinanceTicket{}, ErrFinanceConflict
	}
	stake := bet.Stake
	if !legacy && action == "purchase" && old.ID != 0 {
		stake += old.Stake
	}
	if !fgb.ValidStakeForLimit(stake, limit) || total-old.Stake > limit-stake {
		return FinanceTicket{}, ErrInvalidBet
	}
	ticket := FinanceTicket{RaceID: r.ID, User: bet.User, Kind: bet.Kind, Selection: bet.Selection, SelectionKey: key,
		OddsVersion: rule.ModelVersion, RuleVersion: rule.Version, OddsTenths: odds, Stake: stake}
	if len(bet.Selection) == 1 {
		ticket.HorseID = bet.Selection[0]
	}
	return makeFinanceTicket(tx, a, old, ticket, permission)
}

func reactivateForTicket(tx RacingFinanceTx, a *FinanceAccount, permission RacingPermission) error {
	if !a.Active(tx.Now()) {
		now := tx.Now().In(financeJST)
		midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, financeJST)
		if permission.CanLend(midnight) {
			if err := financeLoan(tx, a, now.Format(financeDate)); err != nil {
				return err
			}
		}
	}
	return nil
}

func makeFinanceTicket(tx RacingFinanceTx, a *FinanceAccount, old, ticket FinanceTicket, permission RacingPermission) (FinanceTicket, error) {
	if err := reactivateForTicket(tx, a, permission); err != nil {
		return ticket, err
	}
	if old.ID != 0 {
		if _, err := releaseFinanceTicket(tx, a, old, TicketReplaced, "ticket change"); err != nil {
			return ticket, err
		}
	}
	if a.Balance.Available < ticket.Stake {
		return ticket, ErrInsufficientFunds
	}
	ticket.Status, ticket.Created = TicketOpen, tx.Now()
	id, err := tx.InsertTicket(ticket)
	if err != nil {
		return ticket, err
	}
	ticket.ID = id
	reason := "standard racing ticket"
	if ticket.Kind == racing.TicketWin {
		reason = "single-win ticket"
	}
	if err := writeFinanceLedger(tx, a, "reserve", strconv.FormatInt(id, 10), reason, "", fgb.Reserve(ticket.Stake)); err != nil {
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

func settleFinanceTicket(tx RacingFinanceTx, ticket FinanceTicket, resultID string, rule racing.StandardRule, finish []int, limit int64) error {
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
	case len(finish) == 0:
		status, kind, delta = TicketRefunded, "refund", fgb.Release(ticket.Stake)
	case rule.Hit(ticket.Selection, finish):
		status, kind = TicketWon, "payout"
		payout, err := fgb.PayoutForStandardContract(ticket.Stake, ticket.OddsTenths, rule.MinTenths, rule.MaxTenths, limit)
		if err != nil {
			return err
		}
		delta = fgb.Delta{Available: payout, Held: -ticket.Stake}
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
