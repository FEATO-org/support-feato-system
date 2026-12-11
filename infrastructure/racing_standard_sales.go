package infrastructure

import (
	"context"
	"encoding/json"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

type StandardSaleChange struct {
	Market            racing.StandardKind
	Enabled           bool
	CandidateApproved bool
	PredictionReady   bool
}

func (r *RacingFinanceRepository) ChangeStandardSale(ctx context.Context, change StandardSaleChange, actor usecase.RacingAdminActor) error {
	switch change.Market {
	case racing.TicketWin:
	case racing.TicketPlace:
		if change.Enabled && !change.CandidateApproved {
			return usecase.ErrFinanceState
		}
	case racing.TicketQuinella, racing.TicketExacta:
		if change.Enabled && (!change.CandidateApproved || !change.PredictionReady) {
			return usecase.ErrFinanceState
		}
	default:
		return usecase.ErrInvalidBet
	}
	return r.Transact(ctx, func(generic usecase.RacingFinanceTx) error {
		t := generic.(*racingFinanceTx)
		const operation = "standard_sales"
		_, replay, err := t.validateAdmin(actor, operation, false)
		if err != nil {
			return err
		}
		if replay {
			var raw []byte
			if err := t.tx.QueryRowContext(ctx, "SELECT after_state FROM racing_management_audit WHERE interaction_id=?", actor.InteractionID).Scan(&raw); err != nil {
				return err
			}
			var saved struct{ Change StandardSaleChange }
			if err := json.Unmarshal(raw, &saved); err != nil || saved.Change != change {
				return usecase.ErrFinanceConflict
			}
			return nil
		}
		before, err := t.StandardSales()
		if err != nil {
			return err
		}
		next := before
		switch change.Market {
		case racing.TicketWin:
			next.MultiWin = change.Enabled
		case racing.TicketPlace:
			next.Place = change.Enabled
		case racing.TicketQuinella:
			next.Quinella = change.Enabled
		case racing.TicketExacta:
			next.Exacta = change.Enabled
		}
		if _, err := t.tx.ExecContext(ctx, `INSERT INTO racing_standard_sales
			(id,multi_win,place_enabled,quinella_enabled,exacta_enabled) VALUES (1,?,?,?,?)
			ON DUPLICATE KEY UPDATE multi_win=VALUES(multi_win),place_enabled=VALUES(place_enabled),
			quinella_enabled=VALUES(quinella_enabled),exacta_enabled=VALUES(exacta_enabled)`,
			next.MultiWin, next.Place, next.Quinella, next.Exacta); err != nil {
			return err
		}
		return t.recordManagement(actor, operation, before, struct {
			Change StandardSaleChange
			Flags  racing.StandardSales
		}{change, next})
	})
}
