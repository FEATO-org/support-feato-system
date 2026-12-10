package infrastructure

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/FEATO-org/support-feato-system/usecase"
)

type racingDMRetryAudit struct {
	Race, User, Message string
	Absent              bool
}

func (r *RacingDeliveryRepository) RetryDMAs(ctx context.Context, race, user, message string, absent bool, actor usecase.RacingAdminActor) error {
	if race == "" || !validManagementID(user) || message != "" && !validManagementID(message) || message != "" && absent {
		return usecase.ErrFinanceState
	}
	request := racingDMRetryAudit{Race: race, User: user, Message: message, Absent: absent}
	return NewRacingFinanceRepository(r.db).Transact(ctx, func(generic usecase.RacingFinanceTx) error {
		t := generic.(*racingFinanceTx)
		_, replay, err := t.validateAdmin(actor, "dm_retry", false)
		if err != nil {
			return err
		}
		if replay {
			var raw string
			if err := t.tx.QueryRowContext(ctx, `SELECT after_state FROM racing_management_audit WHERE interaction_id=?`, actor.InteractionID).Scan(&raw); err != nil {
				return err
			}
			var previous racingDMRetryAudit
			if json.Unmarshal([]byte(raw), &previous) != nil || previous != request {
				return usecase.ErrFinanceConflict
			}
			return nil
		}
		var uncertain bool
		var channel, existing string
		err = t.tx.QueryRowContext(ctx, `SELECT send_uncertain,channel_id,message_id FROM racing_dm_delivery_jobs WHERE race_id=? AND discord_id=? AND status='failed' AND lease_until_us<=? FOR UPDATE`, race, user, financeMicros(t.now)).Scan(&uncertain, &channel, &existing)
		if errors.Is(err, sql.ErrNoRows) {
			return usecase.ErrFinanceMissing
		}
		if err != nil {
			return err
		}
		if uncertain && existing == "" && message == "" && !absent {
			return usecase.ErrFinanceState
		}
		if existing != "" && message != "" && existing != message {
			return usecase.ErrFinanceConflict
		}
		if message != "" && channel == "" {
			return usecase.ErrFinanceState
		}
		if message == "" {
			message = existing
		}
		_, err = t.tx.ExecContext(ctx, `UPDATE racing_dm_delivery_jobs SET status='pending',attempts=0,due_us=0,send_uncertain=0,message_id=?,last_error='manual_retry',updated_us=? WHERE race_id=? AND discord_id=?`, message, financeMicros(t.now), race, user)
		if err != nil {
			return err
		}
		return t.recordManagement(actor, "dm_retry", map[string]any{"uncertain": uncertain}, request)
	})
}
