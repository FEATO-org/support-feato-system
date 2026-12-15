package infrastructure

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/FEATO-org/support-feato-system/usecase"
)

func lockRacingManagement(ctx context.Context, tx *sql.Tx) error {
	// The upsert acquires the singleton write lock even on an empty schema.
	_, err := tx.ExecContext(ctx, "INSERT INTO racing_management_lock (id) VALUES (1) ON DUPLICATE KEY UPDATE id=VALUES(id)")
	return err
}

type racingSettingsReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func loadRacingSettings(ctx context.Context, reader racingSettingsReader) (out usecase.RacingSettings, err error) {
	var updated, notificationSince int64
	err = reader.QueryRowContext(ctx, `SELECT guild_id,channel_id,role_id,notifications,role_sync,revision,updated_us,notification_since_us
		FROM racing_settings WHERE id=1`).Scan(&out.GuildID, &out.ChannelID, &out.RoleID, &out.Notifications, &out.RoleSync, &out.Revision, &updated, &notificationSince)
	out.UpdatedAt, out.NotificationSince = financeTime(updated), financeTime(notificationSince)
	if out.NotificationSince.IsZero() {
		out.NotificationSince = out.UpdatedAt
	}
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return
}

func (r *RacingFinanceRepository) RacingSettings(ctx context.Context) (usecase.RacingSettings, error) {
	return loadRacingSettings(ctx, r.db)
}

func validManagementID(id string) bool {
	v, err := strconv.ParseUint(id, 10, 64)
	return err == nil && v > 0 && id == strconv.FormatUint(v, 10)
}

func (t *racingFinanceTx) validateAdmin(actor usecase.RacingAdminActor, operation string, canSetup bool) (usecase.RacingSettings, bool, error) {
	settings, err := loadRacingSettings(t.ctx, t.tx)
	if err != nil {
		return settings, false, err
	}
	if !validManagementID(actor.GuildID) || !validManagementID(actor.UserID) || !validManagementID(actor.InteractionID) ||
		(settings.GuildID != actor.GuildID && !(canSetup && settings.GuildID == "")) {
		return settings, false, usecase.ErrFinanceState
	}
	var savedGuild, savedActor, savedOp string
	err = t.tx.QueryRowContext(t.ctx, "SELECT guild_id,actor_id,operation FROM racing_management_audit WHERE interaction_id=?",
		actor.InteractionID).Scan(&savedGuild, &savedActor, &savedOp)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return settings, false, nil
	case err != nil:
		return settings, false, err
	case savedGuild != actor.GuildID || savedActor != actor.UserID || savedOp != operation:
		return settings, false, usecase.ErrFinanceConflict
	default:
		return settings, true, nil
	}
}

func (t *racingFinanceTx) recordManagement(actor usecase.RacingAdminActor, action string, before, after any) error {
	oldState, err := json.Marshal(before)
	if err != nil {
		return err
	}
	newState, err := json.Marshal(after)
	if err != nil {
		return err
	}
	_, err = t.tx.ExecContext(t.ctx, `INSERT INTO racing_management_audit
		(interaction_id,guild_id,actor_id,operation,before_state,after_state,created_us) VALUES (NULLIF(?,''),?,?,?,?,?,?)`,
		actor.InteractionID, actor.GuildID, actor.UserID, action, oldState, newState, financeMicros(t.now))
	return err
}

func (r *RacingFinanceRepository) SaveRacingSettings(ctx context.Context, next usecase.RacingSettings, actor usecase.RacingAdminActor) error {
	if next.GuildID != actor.GuildID || next.ChannelID != "" && !validManagementID(next.ChannelID) ||
		next.RoleID != "" && (!validManagementID(next.RoleID) || next.RoleID == next.GuildID) ||
		next.Notifications && next.ChannelID == "" || next.RoleSync && next.RoleID == "" {
		return usecase.ErrFinanceState
	}
	return r.Transact(ctx, func(generic usecase.RacingFinanceTx) error {
		t := generic.(*racingFinanceTx)
		before, replay, err := t.validateAdmin(actor, "settings", true)
		if err != nil || replay {
			return err
		}
		if before.Revision != next.Revision {
			return usecase.ErrFinanceConflict
		}
		if before.GuildID == "" {
			var history bool
			if err := t.tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM racing_finance_races)").Scan(&history); err != nil {
				return err
			}
			if _, err := t.boundary(); err == nil {
				if err := t.verifyRacingHealth(); err != nil {
					return err
				}
				// Binding a legacy guild must not start financial processing.
				// A separate, audited resume checks the adopted state again.
				if _, err := t.tx.ExecContext(ctx, "UPDATE racing_operations SET suspended_us=? WHERE id=1 AND suspended_us=0", financeMicros(t.now)); err != nil {
					return err
				}
			} else if !errors.Is(err, usecase.ErrFinanceMissing) {
				return err
			} else if history {
				return usecase.ErrFinanceConflict
			}
		}
		next.Revision++
		next.UpdatedAt, next.NotificationSince = t.now, before.NotificationSince
		if before.GuildID == "" || next.ChannelID != before.ChannelID || next.Notifications != before.Notifications {
			next.NotificationSince = t.now
		}
		_, err = t.tx.ExecContext(ctx, `INSERT INTO racing_settings
			(id,guild_id,channel_id,role_id,notifications,role_sync,revision,updated_us,notification_since_us) VALUES (1,?,?,?,?,?,?,?,?)
			ON DUPLICATE KEY UPDATE channel_id=VALUES(channel_id),role_id=VALUES(role_id),notifications=VALUES(notifications),
			role_sync=VALUES(role_sync),revision=VALUES(revision),updated_us=VALUES(updated_us),notification_since_us=VALUES(notification_since_us)`,
			next.GuildID, next.ChannelID, next.RoleID, next.Notifications, next.RoleSync, next.Revision, financeMicros(next.UpdatedAt), financeMicros(next.NotificationSince))
		if err != nil {
			return err
		}
		return t.recordManagement(actor, "settings", before, next)
	})
}

type racingBoundary struct {
	week                 string
	slot                 int
	activated, suspended time.Time
	loansNotBefore       time.Time
	fault                string
}

func (t *racingFinanceTx) boundary() (out racingBoundary, err error) {
	var activated, suspended, loansNotBefore int64
	err = t.tx.QueryRowContext(t.ctx, `SELECT CAST(first_week AS CHAR),first_slot,activated_us,suspended_us,
		loans_not_before_us,fault_reason FROM racing_operations WHERE id=1`).Scan(
		&out.week, &out.slot, &activated, &suspended, &loansNotBefore, &out.fault)
	out.activated, out.suspended, out.loansNotBefore = financeTime(activated), financeTime(suspended), financeTime(loansNotBefore)
	return out, financeRowError(err)
}

func (t *racingFinanceTx) RacingPermission() (usecase.RacingPermission, error) {
	settings, err := loadRacingSettings(t.ctx, t.tx)
	if err != nil {
		return usecase.RacingPermission{}, err
	}
	if settings.GuildID == "" {
		if t.fixtureUnmanaged {
			return usecase.RacingPermission{Mode: usecase.RacingActive}, nil
		}
		return usecase.RacingPermission{Mode: usecase.RacingUnconfigured}, nil
	}
	b, err := t.boundary()
	if errors.Is(err, usecase.ErrFinanceMissing) {
		var ready bool
		err = t.tx.QueryRowContext(t.ctx, "SELECT EXISTS (SELECT 1 FROM racing_schedules WHERE week_start>=?)",
			usecase.RacingFirstScheduleWeek(t.now).Format(racingDate)).Scan(&ready)
		mode := usecase.RacingConfigured
		if ready {
			mode = usecase.RacingReady
		}
		return usecase.RacingPermission{Mode: mode}, err
	}
	if err != nil {
		return usecase.RacingPermission{}, err
	}
	week, err := time.ParseInLocation(racingDate, b.week, usecase.RacingFirstScheduleWeek(t.now).Location())
	if err != nil {
		return usecase.RacingPermission{}, usecase.ErrFinanceInvariant
	}
	out := usecase.RacingPermission{Mode: usecase.RacingActive, FirstWeek: b.week, ActivatedAt: b.activated,
		LoanStartAt: usecase.RacingLoanStart(b.activated, week, b.loansNotBefore)}
	switch {
	case b.fault != "":
		out.Mode = usecase.RacingFaulted
	case !b.suspended.IsZero():
		out.Mode = usecase.RacingSuspended
	}
	return out, nil
}

func (r *RacingFinanceRepository) SetRacingSuspended(ctx context.Context, suspended bool, actor usecase.RacingAdminActor) error {
	action := "resume"
	if suspended {
		action = "suspend"
	}
	return r.Transact(ctx, func(generic usecase.RacingFinanceTx) error {
		t := generic.(*racingFinanceTx)
		_, replay, err := t.validateAdmin(actor, action, false)
		if replay || err != nil {
			return err
		}
		b, err := t.boundary()
		if err != nil {
			return err
		}
		before := map[string]any{"suspended": !b.suspended.IsZero(), "fault": b.fault}
		if suspended {
			if b.suspended.IsZero() {
				_, err = t.tx.ExecContext(ctx, "UPDATE racing_operations SET suspended_us=? WHERE id=1", financeMicros(t.now))
			}
		} else if !b.suspended.IsZero() || b.fault != "" {
			if err := t.verifyRacingHealth(); err != nil {
				return err
			}
			_, err = t.tx.ExecContext(ctx, `UPDATE racing_operations
				SET suspended_us=0,fault_reason='',faulted_us=0,loans_not_before_us=? WHERE id=1`, financeMicros(t.now))
		}
		if err != nil {
			return err
		}
		fault := b.fault
		if !suspended {
			fault = ""
		}
		return t.recordManagement(actor, action, before, map[string]any{"suspended": suspended, "fault": fault})
	})
}

// Verify the immutable start boundary, ledger, continuity, and any pending
// settlement whose historical balance would be unsafe to reconstruct.
func (t *racingFinanceTx) verifyRacingHealth() error {
	b, err := t.boundary()
	if err != nil {
		return err
	}
	if _, err := t.Master(); err != nil {
		return err
	}
	if _, err := t.Schedule(b.week); err != nil {
		return err
	}
	audit, err := t.Audit()
	if err != nil {
		return err
	}
	if audit.BalanceMismatches != 0 || audit.HeldMismatches != 0 || audit.SettlementMismatches != 0 {
		return usecase.ErrFinanceInvariant
	}
	var count, malformed int64
	if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*), COALESCE(SUM(
		pre_activation_skip <> (week_start=? AND slot<?)
		OR (pre_activation_skip AND (state<>'Refunded' OR opened_us<>0 OR actual_start_us<>0 OR settled_us=0
			OR frozen IS NOT NULL OR result IS NOT NULL OR result_id IS NOT NULL))),0) FROM racing_finance_races`,
		b.week, b.slot).Scan(&count, &malformed); err != nil {
		return err
	}
	latest, err := t.LatestRace()
	if errors.Is(err, usecase.ErrFinanceMissing) && b.slot == 1 {
		return nil
	}
	if err != nil {
		return err
	}
	firstWeek, err := time.Parse(racingDate, b.week)
	if err != nil {
		return usecase.ErrFinanceInvariant
	}
	lastWeek, err := time.Parse(racingDate, latest.Week)
	if err != nil || lastWeek.Before(firstWeek) || malformed != 0 ||
		count != int64(lastWeek.Sub(firstWeek)/(7*24*time.Hour))*14+int64(latest.Slot) {
		return usecase.ErrFinanceInvariant
	}
	var outside int
	// 監査後の再開判定でも、週次キーを receipt と同じ ascii_bin で照合する。
	if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM racing_finance_races r
		LEFT JOIN fgb_receipts w ON w.operation_key=CAST(CONCAT('weekly:',r.week_start) AS CHAR CHARACTER SET ascii) COLLATE ascii_bin
		WHERE r.week_start<? OR ((r.week_start<? OR (r.week_start=? AND r.slot<?)) AND r.state NOT IN ('Settled','Refunded'))
		  OR (r.week_start<? AND r.slot=14 AND w.operation_key IS NULL)`,
		b.week, latest.Week, latest.Week, latest.Slot, latest.Week).Scan(&outside); err != nil {
		return err
	}
	if outside != 0 {
		return usecase.ErrFinanceInvariant
	}
	if latest.Slot == 14 && (latest.State == usecase.Settled || latest.State == usecase.Refunded) {
		_, err := t.Receipt("weekly:" + latest.Week)
		if errors.Is(err, usecase.ErrFinanceMissing) {
			loc := usecase.RacingFirstScheduleWeek(t.now).Location()
			next, err := time.ParseInLocation(racingDate, latest.Week, loc)
			if err != nil {
				return err
			}
			next = next.AddDate(0, 0, 7)
			basis := latest.Scheduled
			if latest.SettledAt.After(basis) {
				basis = latest.SettledAt
			}
			if basis.After(next) {
				changed, err := t.HasFinancialChanges(next, basis)
				if err != nil {
					return err
				}
				if changed {
					return usecase.ErrFinanceInvariant
				}
			}
		} else if err != nil {
			return err
		}
	}
	return nil
}

func (r *RacingFinanceRepository) LatchRacingFault(ctx context.Context) error {
	return r.Transact(ctx, func(generic usecase.RacingFinanceTx) error {
		return generic.(*racingFinanceTx).flagRacingFault()
	})
}

func (t *racingFinanceTx) flagRacingFault() error {
	settings, err := loadRacingSettings(t.ctx, t.tx)
	if err != nil || settings.GuildID == "" {
		return err
	}
	const reason = "finance_invariant"
	result, err := t.tx.ExecContext(t.ctx, "UPDATE racing_operations SET fault_reason=?,faulted_us=? WHERE id=1 AND fault_reason=''", reason, financeMicros(t.now))
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil || rows == 0 {
		return err
	}
	return t.recordManagement(usecase.RacingAdminActor{GuildID: settings.GuildID}, "fault", nil, reason)
}

func (r *RacingFinanceRepository) RacingMode(ctx context.Context) (usecase.RacingMode, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	now, err := r.clock(ctx, tx)
	if err != nil {
		return "", err
	}
	p, err := (&racingFinanceTx{ctx: ctx, tx: tx, now: now}).RacingPermission()
	return p.Mode, err
}

func (t *racingFinanceTx) AuthorizeRacingAdmin(actor usecase.RacingAdminActor, operation string) (bool, error) {
	_, replay, err := t.validateAdmin(actor, operation, false)
	return replay, err
}

func (t *racingFinanceTx) AuditRacingAdmin(actor usecase.RacingAdminActor, operation string, before, after any) error {
	return t.recordManagement(actor, operation, before, after)
}
