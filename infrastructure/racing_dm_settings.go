package infrastructure

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/FEATO-org/support-feato-system/usecase"
)

func (r *RacingFinanceRepository) RacingDMSetting(ctx context.Context, user string) (bool, error) {
	if !validManagementID(user) {
		return false, usecase.ErrParticipation
	}
	var enabled bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM racing_dm_settings d JOIN fgb_accounts a ON a.discord_id=d.discord_id
		WHERE d.discord_id=? AND d.enabled=1 AND a.joined=1 AND d.enabled_since_us>=a.joined_us)`, user).Scan(&enabled)
	return enabled, err
}

func (r *RacingFinanceRepository) SetRacingDMSetting(ctx context.Context, user, request string, enabled bool) error {
	if !validManagementID(user) || !validManagementID(request) {
		return usecase.ErrParticipation
	}
	return r.Transact(ctx, func(generic usecase.RacingFinanceTx) error {
		t := generic.(*racingFinanceTx)
		key := "interaction:" + request
		digest := sha256.Sum256([]byte(fmt.Sprintf("racing-dm:%s:%t", user, enabled)))
		fingerprint := fmt.Sprintf("%x", digest)
		receipt, err := t.Receipt(key)
		if err == nil {
			if receipt.Fingerprint != fingerprint {
				return usecase.ErrFinanceConflict
			}
			return nil
		}
		if !errors.Is(err, usecase.ErrFinanceMissing) {
			return err
		}
		account, err := t.Account(user)
		if err != nil {
			return err
		}
		if enabled && !account.Joined {
			return usecase.ErrParticipation
		}
		var before bool
		var since int64
		err = t.tx.QueryRowContext(ctx, `SELECT enabled,enabled_since_us FROM racing_dm_settings WHERE discord_id=? FOR UPDATE`, user).Scan(&before, &since)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if enabled && (!before || since < financeMicros(account.JoinedAt)) {
			since = financeMicros(t.now)
		}
		_, err = t.tx.ExecContext(ctx, `INSERT INTO racing_dm_settings(discord_id,enabled,enabled_since_us,updated_us) VALUES(?,?,?,?)
			ON DUPLICATE KEY UPDATE enabled=VALUES(enabled),enabled_since_us=VALUES(enabled_since_us),updated_us=VALUES(updated_us)`, user, enabled, since, financeMicros(t.now))
		if err != nil {
			return err
		}
		return t.InsertReceipt(usecase.FinanceReceipt{Key: key, Fingerprint: fingerprint, Response: json.RawMessage("null"), At: t.Now()})
	})
}

func (r *RacingFinanceRepository) SetRacingDMEnabled(ctx context.Context, enabled bool, actor usecase.RacingAdminActor) error {
	return r.Transact(ctx, func(generic usecase.RacingFinanceTx) error {
		t := generic.(*racingFinanceTx)
		_, replay, err := t.validateAdmin(actor, "dm_setting", false)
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
		err = t.tx.QueryRowContext(ctx, `SELECT enabled FROM racing_dm_control WHERE id=1 FOR UPDATE`).Scan(&before)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		_, err = t.tx.ExecContext(ctx, `INSERT INTO racing_dm_control(id,enabled,updated_us) VALUES(1,?,?) ON DUPLICATE KEY UPDATE updated_us=IF(enabled<>VALUES(enabled),VALUES(updated_us),updated_us),enabled=VALUES(enabled)`, enabled, financeMicros(t.now))
		if err != nil {
			return err
		}
		return t.recordManagement(actor, "dm_setting", map[string]any{"enabled": before}, map[string]any{"enabled": enabled})
	})
}
