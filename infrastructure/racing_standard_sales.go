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
	PredictionReady bool // Deprecated: retained for old CLI requests and audit replay.
}

type StandardProfileApproval struct {
	Profile racing.StandardProfile
	Digest  string
}

// ApproveStandardProfile records an explicit administrative decision for one
// exact compiled candidate. No profile has an approval row by default.
func (r *RacingFinanceRepository) ApproveStandardProfile(ctx context.Context, approval StandardProfileApproval, actor usecase.RacingAdminActor) error {
	return r.Transact(ctx, func(generic usecase.RacingFinanceTx) error {
		t := generic.(*racingFinanceTx)
		if profile := t.standardRelease(approval.Profile); !profile.CanLaunch() || profile.Digest != approval.Digest {
			return usecase.ErrFinanceState
		}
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
	case StandardContractOnly, racing.TicketWin, racing.TicketPlace, racing.TicketQuinella, racing.TicketExacta, racing.TicketTrifecta, racing.TicketWide, racing.TicketTrio:
	default:
		return usecase.ErrInvalidBet
	}
	return r.Transact(ctx, func(generic usecase.RacingFinanceTx) error {
		t := generic.(*racingFinanceTx)
		if change.Enabled {
			profile := t.standardRelease(change.Profile)
			if !profile.CanLaunch() || profile.Digest != change.ProfileDigest ||
				change.Market != StandardContractOnly && !profile.CanSell(change.Market) {
				return usecase.ErrFinanceState
			}
		}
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
			if (before.Profile != "" || before.MultiWin || before.Place || before.Quinella || before.Exacta || before.Trifecta || before.Wide || before.Trio) &&
				(before.Profile != change.Profile || before.ProfileDigest != change.ProfileDigest) {
				return usecase.ErrFinanceConflict
			}
			next.Profile, next.ProfileDigest = change.Profile, change.ProfileDigest
		}
		switch change.Market {
		case StandardContractOnly:
			if !change.Enabled {
				if before.MultiWin || before.Place || before.Quinella || before.Exacta || before.Trifecta || before.Wide || before.Trio {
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
		case racing.TicketTrifecta:
			next.Trifecta = change.Enabled
		case racing.TicketWide:
			next.Wide = change.Enabled
		case racing.TicketTrio:
			next.Trio = change.Enabled
		}
		if err := t.saveStandardSales(next); err != nil {
			return err
		}

		return t.recordManagement(actor, operation, before, struct {
			Change StandardSaleChange
			Flags  racing.StandardSales
		}{change, next})
	})
}

func (t *racingFinanceTx) standardReleases() []racing.StandardRelease {
	if t.standardManifest != nil {
		return t.standardManifest
	}
	return racing.StandardReleaseManifest()
}

func (t *racingFinanceTx) standardRelease(id racing.StandardProfile) racing.StandardRelease {
	for _, release := range t.standardReleases() {
		if release.Profile == id {
			return release
		}
	}
	return racing.StandardRelease{Profile: id, State: racing.StandardCandidate}
}

func (t *racingFinanceTx) saveStandardSales(s racing.StandardSales) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO racing_standard_sales
		(id,multi_win,place_enabled,quinella_enabled,exacta_enabled,trifecta_enabled,wide_enabled,trio_enabled,profile_id,profile_digest) VALUES (1,?,?,?,?,?,?,?,?,?)
		ON DUPLICATE KEY UPDATE multi_win=VALUES(multi_win),place_enabled=VALUES(place_enabled),
			quinella_enabled=VALUES(quinella_enabled),exacta_enabled=VALUES(exacta_enabled),
			trifecta_enabled=VALUES(trifecta_enabled),wide_enabled=VALUES(wide_enabled),trio_enabled=VALUES(trio_enabled),
			profile_id=VALUES(profile_id),profile_digest=VALUES(profile_digest)`,
		s.MultiWin, s.Place, s.Quinella, s.Exacta, s.Trifecta, s.Wide, s.Trio, s.Profile, s.ProfileDigest)
	return err
}
