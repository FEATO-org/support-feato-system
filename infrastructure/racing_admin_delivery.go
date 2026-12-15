package infrastructure

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/FEATO-org/support-feato-system/usecase"
)

type racingDeliveryRetryAudit struct {
	Key, MessageID  string
	ConfirmedAbsent bool
}

// RetryAs records the actor and retry decision in the same transaction as the
// queue transition, while keeping each job bound to its original destination.
func (r *RacingDeliveryRepository) RetryAs(ctx context.Context, key, messageID string, confirmedAbsent bool, actor usecase.RacingAdminActor) error {
	if key == "" || len(key) > 128 || len(messageID) > 20 || (messageID != "" && confirmedAbsent) {
		return usecase.ErrFinanceState
	}
	for _, c := range messageID {
		if c < '0' || c > '9' {
			return usecase.ErrFinanceState
		}
	}
	request := racingDeliveryRetryAudit{Key: key, MessageID: messageID, ConfirmedAbsent: confirmedAbsent}
	return NewRacingFinanceRepository(r.db).Transact(ctx, func(generic usecase.RacingFinanceTx) error {
		t := generic.(*racingFinanceTx)
		settings, replay, err := t.validateAdmin(actor, "delivery_retry", false)
		if err != nil {
			return err
		}
		if replay {
			var raw string
			if err := t.tx.QueryRowContext(ctx, `SELECT after_state FROM racing_management_audit WHERE interaction_id=?`, actor.InteractionID).Scan(&raw); err != nil {
				return err
			}
			var previous racingDeliveryRetryAudit
			if json.Unmarshal([]byte(raw), &previous) != nil || previous != request {
				return usecase.ErrFinanceConflict
			}
			return nil
		}
		var uncertain bool
		var existing, kind, destination, subject string
		var created int64
		err = t.tx.QueryRowContext(ctx, `SELECT send_uncertain,message_id,kind,destination,subject,created_us FROM racing_delivery_jobs WHERE job_key=? AND status='failed' AND lease_until_us<=? FOR UPDATE`, key, financeMicros(t.now)).Scan(&uncertain, &existing, &kind, &destination, &subject, &created)
		if errors.Is(err, sql.ErrNoRows) {
			return usecase.ErrFinanceMissing
		}
		if err != nil {
			return err
		}
		if kind == "tips" {
			if err := retryTip(ctx, t.tx, key, settings.GuildID, messageID, confirmedAbsent); err != nil {
				return err
			}
			return t.recordManagement(actor, "delivery_retry", map[string]any{"key": key, "uncertain": uncertain, "message_id": existing}, request)
		}
		if kind == "role" {
			if !settings.RoleSync || destination != settings.GuildID || key != "role:"+subject+":"+settings.GuildID+":"+settings.RoleID {
				return usecase.ErrFinanceState
			}
		} else if !settings.Notifications || destination != settings.ChannelID || created < financeMicros(settings.NotificationSince) {
			return usecase.ErrFinanceState
		}
		j := usecase.RacingDeliveryJob{Key: key, Kind: kind, Subject: subject, Destination: destination, Created: financeTime(created)}
		if err := r.guardTimedNoticeRetry(ctx, t.tx, j, settings.GuildID, financeMicros(t.now)); err != nil {
			return err
		}
		if uncertain && existing == "" && messageID == "" && !confirmedAbsent {
			return usecase.ErrFinanceState
		}
		if existing != "" && messageID != "" && existing != messageID {
			return usecase.ErrFinanceConflict
		}
		target := messageID
		if target == "" {
			target = existing
		}
		_, err = t.tx.ExecContext(ctx, `UPDATE racing_delivery_jobs SET status='pending',attempts=0,due_us=0,send_uncertain=0,message_id=?,last_error='manual_retry',updated_us=? WHERE job_key=?`, target, financeMicros(t.now), key)
		if err != nil {
			return err
		}
		return t.recordManagement(actor, "delivery_retry", map[string]any{"key": key, "uncertain": uncertain, "message_id": existing}, request)
	})
}
