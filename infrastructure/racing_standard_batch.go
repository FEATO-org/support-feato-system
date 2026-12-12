package infrastructure

import (
	"context"
	"encoding/json"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

func (r *RacingFinanceRepository) PreviewStandardAdmin(ctx context.Context, guild, action string) (plan usecase.StandardAdminPlan, err error) {
	err = r.Transact(ctx, func(generic usecase.RacingFinanceTx) error {
		t := generic.(*racingFinanceTx)
		var err error
		plan, err = t.standardAdminPlan(guild, action)
		return err
	})
	return
}

func (t *racingFinanceTx) standardAdminPlan(guild, action string) (out usecase.StandardAdminPlan, err error) {
	if action != "status" && action != "enable" && action != "disable" {
		return out, usecase.ErrInvalidBet
	}
	settings, err := loadRacingSettings(t.ctx, t.tx)
	if err != nil {
		return out, err
	}
	if guild == "" || settings.GuildID != guild {
		return out, usecase.ErrFinanceState
	}
	out.Action, out.Guild, out.SettingsRevision = action, guild, settings.Revision
	out.Before, err = t.standardSalesRaw()
	if err != nil {
		return out, err
	}
	if err := t.tx.QueryRowContext(t.ctx, `SELECT COALESCE(MAX(id),0) FROM racing_management_audit
		WHERE operation IN ('standard_sales','standard_profile_approve','standard_batch')`).Scan(&out.SalesRevision); err != nil {
		return out, err
	}
	for _, release := range t.standardReleases() {
		if release.Default && release.CanLaunch() {
			if out.Release.Profile != "" {
				return out, usecase.ErrFinanceState
			}
			out.Release = release
		}
	}
	if action == "enable" && out.Release.Profile == "" {
		return out, usecase.ErrNoApprovedStandardProfile
	}
	if out.Release.Profile != "" {
		err := t.tx.QueryRowContext(t.ctx, `SELECT EXISTS(SELECT 1 FROM racing_standard_profile_approvals
			WHERE profile_id=? AND profile_digest=? AND guild_id=?)`, out.Release.Profile, out.Release.Digest, guild).Scan(&out.ApprovedForGuild)
		if err != nil {
			return out, err
		}
	}
	switch action {
	case "status":
		out.After = out.Before
	case "enable":
		release := out.Release
		out.After = racing.StandardSales{Profile: release.Profile, ProfileDigest: release.Digest, MultiWin: true,
			Place: release.CanSell(racing.TicketPlace), Quinella: release.CanSell(racing.TicketQuinella), Exacta: release.CanSell(racing.TicketExacta)}
	}
	return out, nil
}

func (r *RacingFinanceRepository) ApplyStandardAdmin(ctx context.Context, expected usecase.StandardAdminPlan, actor usecase.RacingAdminActor) (result usecase.StandardAdminPlan, err error) {
	if expected.Guild != actor.GuildID || (expected.Action != "enable" && expected.Action != "disable") {
		return result, usecase.ErrInvalidBet
	}
	err = r.Transact(ctx, func(generic usecase.RacingFinanceTx) error {
		t := generic.(*racingFinanceTx)
		const operation = "standard_batch"
		_, replay, err := t.validateAdmin(actor, operation, false)
		if err != nil {
			return err
		}
		if replay {
			var data []byte
			if err := t.tx.QueryRowContext(ctx, "SELECT after_state FROM racing_management_audit WHERE interaction_id=?", actor.InteractionID).Scan(&data); err != nil {
				return err
			}
			if err := json.Unmarshal(data, &result); err != nil || result != expected {
				return usecase.ErrFinanceConflict
			}
			return nil
		}
		plan, err := t.standardAdminPlan(actor.GuildID, expected.Action)
		if err != nil {
			return err
		}
		if plan != expected {
			return usecase.ErrFinanceConflict
		}
		if plan.Action == "enable" && !plan.ApprovedForGuild {
			if _, err := t.tx.ExecContext(ctx, `INSERT INTO racing_standard_profile_approvals
				(profile_id,profile_digest,guild_id,actor_id,interaction_id,approved_us) VALUES (?,?,?,?,?,?)`,
				plan.Release.Profile, plan.Release.Digest, actor.GuildID, actor.UserID, actor.InteractionID, financeMicros(t.now)); err != nil {
				return err
			}
		}
		if plan.After != plan.Before {
			if err := t.saveStandardSales(plan.After); err != nil {
				return err
			}
		}
		result = plan
		return t.recordManagement(actor, operation, plan.Before, plan)
	})
	return
}
