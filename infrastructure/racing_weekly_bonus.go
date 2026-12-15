package infrastructure

import (
	"encoding/json"
	"time"

	"github.com/FEATO-org/support-feato-system/db/sqlc"
	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/usecase"
)

// RaceTickets は精算前の有効券だけを返す。報奨は精算後なので、同一取引内で
// 週の全枠と確定仕訳を照合し、競走中・仕訳欠落・複数の終端仕訳は拒否する。
func (t *racingFinanceTx) WeeklyBonusTickets(week string) ([]usecase.FinanceTicket, error) {
	rows, err := sqlc.New(t.tx).WeeklyBonusLines(t.ctx, week)
	if err != nil {
		return nil, err
	}
	var tickets []usecase.FinanceTicket
	var slot int
	var last int64
	for _, r := range rows {
		if int(r.Slot) != slot {
			slot++
			last = 0
		}
		state := usecase.FinanceRaceState(r.State)
		if int(r.Slot) != slot || slot < 1 || slot > 14 || r.RaceID != usecase.FinanceRaceID(week, slot) ||
			(state != usecase.Settled && state != usecase.Refunded) || r.PreActivationSkip && state != usecase.Refunded {
			return nil, usecase.ErrFinanceInvariant
		}
		if !r.TicketID.Valid {
			continue
		}
		stake, payout := r.Stake.Int64, r.Payout.Int64
		if r.PreActivationSkip || r.TicketID.Int64 <= last || !r.Outcome.Valid || r.ResultID != r.Outcome ||
			!r.Kind.Valid || r.Reason != r.Outcome || r.Account != r.DiscordID || !r.AvailableDelta.Valid ||
			r.AvailableDelta.Int64 != payout || r.HeldDelta.Int64 != -stake || r.DebtDelta.Int64 != 0 ||
			!fgb.ValidStakeForLimit(stake, fgb.StandardStakeLimit) {
			return nil, usecase.ErrFinanceInvariant
		}
		last = r.TicketID.Int64
		switch r.TicketState.String {
		case usecase.TicketWon:
			if state != usecase.Settled || r.Kind.String != "payout" || payout != stake*int64(r.OddsTenths.Int16)/10 {
				return nil, usecase.ErrFinanceInvariant
			}
		case usecase.TicketLost:
			if state != usecase.Settled || r.Kind.String != "loss" || payout != 0 {
				return nil, usecase.ErrFinanceInvariant
			}
		case usecase.TicketRefunded:
			if state != usecase.Refunded || r.Kind.String != "refund" || payout != stake {
				return nil, usecase.ErrFinanceInvariant
			}
			continue
		default:
			return nil, usecase.ErrFinanceInvariant
		}
		tickets = append(tickets, usecase.FinanceTicket{ID: last, User: r.DiscordID.String, RaceID: r.RaceID, Status: r.TicketState.String, Stake: stake, Payout: payout})
	}
	if slot != 14 {
		return nil, usecase.ErrFinanceInvariant
	}
	return tickets, nil
}

func (t *racingFinanceTx) WeeklyBonusAuthorization() (usecase.WeeklyBonusPolicy, time.Time, error) {
	var policy usecase.WeeklyBonusPolicy
	rows, err := sqlc.New(t.tx).WeeklyBonusAuthorizations(t.ctx)
	if err != nil || len(rows) == 0 {
		return policy, time.Time{}, err
	}
	r := rows[0]
	if len(rows) != 1 || r.CreatedUs <= 0 || json.Unmarshal([]byte(r.AfterState), &policy) != nil ||
		policy.Actor.GuildID != r.GuildID || policy.Actor.UserID != r.ActorID || policy.Actor.InteractionID != r.InteractionID.String {
		return policy, time.Time{}, usecase.ErrFinanceInvariant
	}
	return policy, financeTime(r.CreatedUs), nil
}

func (t *racingFinanceTx) auditWeeklyBonuses() error {
	q := sqlc.New(t.tx)
	saved, err := q.WeeklyBonusReceipts(t.ctx)
	if err != nil {
		return err
	}
	entries, err := q.WeeklyBonusJournal(t.ctx)
	if err != nil {
		return err
	}
	receipts := make([]usecase.FinanceReceipt, len(saved))
	for i, r := range saved {
		receipts[i] = usecase.FinanceReceipt{Key: r.OperationKey, Fingerprint: r.Fingerprint, Response: json.RawMessage(r.Response), At: financeTime(r.CreatedUs)}
	}
	journal := make([]usecase.RacingLedgerRow, len(entries))
	for i, e := range entries {
		journal[i] = usecase.RacingLedgerRow{ID: e.ID, FinanceLedgerEntry: usecase.FinanceLedgerEntry{
			User: e.DiscordID, Kind: e.Kind, Reference: e.ReferenceID, Reason: e.Reason, Actor: e.Actor, At: financeTime(e.CreatedUs),
			Delta: fgb.Delta{Available: e.AvailableDelta, Held: e.HeldDelta, Debt: e.DebtDelta},
		}}
	}
	return usecase.AuditWeeklyBonuses(t, receipts, journal)
}
