package infrastructure

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/FEATO-org/support-feato-system/usecase"
)

// 個人別の枚数を告知した新しい確認と、旧版の収支公開の確認を区別する。
const pnlCountsApproval = "pnl_with_counts"

func (r *RacingFinanceRepository) RacingPNLEnabled(ctx context.Context) (bool, error) {
	var enabled bool
	err := r.db.QueryRowContext(ctx, `SELECT enabled FROM racing_pnl_settings WHERE id=1`).Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return enabled, err
}

// SetRacingPNLEnabled persists the opt-in epoch with the administrative audit.
// Repeating an already-enabled setting does not move its activation boundary.
func (r *RacingFinanceRepository) SetRacingPNLEnabled(ctx context.Context, enabled bool, actor usecase.RacingAdminActor) error {
	operation := "pnl_setting"
	if enabled {
		operation = pnlCountsApproval
	}
	return r.Transact(ctx, func(generic usecase.RacingFinanceTx) error {
		t := generic.(*racingFinanceTx)
		_, replay, err := t.validateAdmin(actor, operation, false)
		if err != nil {
			return err
		}
		if replay {
			var raw string
			if err := t.tx.QueryRowContext(ctx, `SELECT after_state FROM racing_management_audit WHERE interaction_id=?`, actor.InteractionID).Scan(&raw); err != nil {
				return err
			}
			var previous struct{ Enabled bool }
			if json.Unmarshal([]byte(raw), &previous) != nil || previous.Enabled != enabled {
				return usecase.ErrFinanceConflict
			}
			return nil
		}
		var before bool
		var since int64
		err = t.tx.QueryRowContext(ctx, `SELECT enabled,enabled_since_us FROM racing_pnl_settings WHERE id=1 FOR UPDATE`).Scan(&before, &since)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if enabled && !before {
			since = financeMicros(t.now)
		}
		_, err = t.tx.ExecContext(ctx, `INSERT INTO racing_pnl_settings(id,enabled,enabled_since_us,updated_us) VALUES(1,?,?,?)
			ON DUPLICATE KEY UPDATE enabled=VALUES(enabled),enabled_since_us=VALUES(enabled_since_us),updated_us=VALUES(updated_us)`, enabled, since, financeMicros(t.now))
		if err != nil {
			return err
		}
		return t.recordManagement(actor, operation, map[string]any{"enabled": before}, map[string]any{"enabled": enabled})
	})
}
