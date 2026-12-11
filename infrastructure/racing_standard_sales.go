package infrastructure

import (
	"context"
	"encoding/json"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

const StandardContractOnly racing.StandardKind = "contract"

type StandardSaleChange struct {
	Market          racing.StandardKind
	Enabled         bool
	Profile         racing.StandardProfile
	ProfileDigest   string
	PredictionReady bool
}

type StandardProfileApproval struct {
	Profile racing.StandardProfile
	Digest  string
}

// ApproveStandardProfile records an explicit administrative decision for one
// exact compiled candidate. No profile has an approval row by default.
func (r *RacingFinanceRepository) ApproveStandardProfile(ctx context.Context, approval StandardProfileApproval, actor usecase.RacingAdminActor) error {
	if approval.Profile != racing.StandardProfileR2C || approval.Digest == "" ||
		approval.Digest != racing.StandardProfileDigest(approval.Profile) {
		return usecase.ErrFinanceState
	}
	return r.Transact(ctx, func(generic usecase.RacingFinanceTx) error {
		t := generic.(*racingFinanceTx)
		const operation = "standard_profile_approve"
		_, replay, err := t.validateAdmin(actor, operation, false)
		if err != nil {
			return err
		}
		if replay {
			var raw []byte
			if err := t.tx.QueryRowContext(ctx, "SELECT after_state FROM racing_management_audit WHERE interaction_id=?", actor.InteractionID).Scan(&raw); err != nil {
				return err
			}
			var saved StandardProfileApproval
			if err := json.Unmarshal(raw, &saved); err != nil || saved != approval {
				return usecase.ErrFinanceConflict
			}
			return nil
		}
		var existing bool
		if err := t.tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM racing_standard_profile_approvals
			WHERE profile_id=? AND profile_digest=?)`, approval.Profile, approval.Digest).Scan(&existing); err != nil {
			return err
		}
		if existing {
			return usecase.ErrFinanceConflict
		}
		if _, err := t.tx.ExecContext(ctx, `INSERT INTO racing_standard_profile_approvals
			(profile_id,profile_digest,guild_id,actor_id,interaction_id,approved_us) VALUES (?,?,?,?,?,?)`,
			approval.Profile, approval.Digest, actor.GuildID, actor.UserID, actor.InteractionID, financeMicros(t.now)); err != nil {
			return err
		}
		return t.recordManagement(actor, operation, nil, approval)
	})
}

func (r *RacingFinanceRepository) ChangeStandardSale(ctx context.Context, change StandardSaleChange, actor usecase.RacingAdminActor) error {
	switch change.Market {
	case StandardContractOnly, racing.TicketWin, racing.TicketPlace, racing.TicketQuinella, racing.TicketExacta:
	default:
		return usecase.ErrInvalidBet
	}
	if change.Enabled && (change.Profile != racing.StandardProfileR2C || change.ProfileDigest == "" ||
		change.ProfileDigest != racing.StandardProfileDigest(change.Profile) ||
		(change.Market == racing.TicketQuinella || change.Market == racing.TicketExacta) && !change.PredictionReady) {
		return usecase.ErrFinanceState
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
		before, err := t.standardSalesRaw()
		if err != nil {
			return err
		}
		next := before
		if change.Enabled {
			var approved bool
			if err := t.tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM racing_standard_profile_approvals
				WHERE profile_id=? AND profile_digest=? AND guild_id=?)`,
				change.Profile, change.ProfileDigest, actor.GuildID).Scan(&approved); err != nil {
				return err
			}
			if !approved {
				return usecase.ErrFinanceState
			}
			if (before.Profile != "" || before.MultiWin || before.Place || before.Quinella || before.Exacta) &&
				(before.Profile != change.Profile || before.ProfileDigest != change.ProfileDigest) {
				return usecase.ErrFinanceConflict
			}
			next.Profile, next.ProfileDigest = change.Profile, change.ProfileDigest
		}
		switch change.Market {
		case StandardContractOnly:
			if !change.Enabled {
				if before.MultiWin || before.Place || before.Quinella || before.Exacta {
					return usecase.ErrFinanceConflict
				}
				next.Profile, next.ProfileDigest = "", ""
			}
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
			(id,multi_win,place_enabled,quinella_enabled,exacta_enabled,profile_id,profile_digest) VALUES (1,?,?,?,?,?,?)
			ON DUPLICATE KEY UPDATE multi_win=VALUES(multi_win),place_enabled=VALUES(place_enabled),
			quinella_enabled=VALUES(quinella_enabled),exacta_enabled=VALUES(exacta_enabled),
			profile_id=VALUES(profile_id),profile_digest=VALUES(profile_digest)`,
			next.MultiWin, next.Place, next.Quinella, next.Exacta, next.Profile, next.ProfileDigest); err != nil {
			return err
		}
		return t.recordManagement(actor, operation, before, struct {
			Change StandardSaleChange
			Flags  racing.StandardSales
		}{change, next})
	})
}
