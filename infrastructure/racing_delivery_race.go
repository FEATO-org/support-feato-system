package infrastructure

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/FEATO-org/support-feato-system/usecase"
)

const racingMicrosPerMinute = int64(time.Minute / time.Microsecond)

type racingDeliveryQuery interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func racingTimedNotice(kind string) bool {
	return kind == "open" || kind == "reminder" || kind == "close"
}

// 最終チェックポイントとリース完了の両方が必要。保存直後に停止した場合は
// 次の Claim で再送せずに Finish する。旧結果の照合では updated_us を
// 当時のまま残すので、published_us の上限には使わない。
const completedResultSQL = `result.status='done' AND result.last_error='' AND result.message_id<>''
	AND result.send_uncertain=0 AND result.lease_token='' AND result.lease_until_us=0
	AND result.created_us>0 AND result.published_us>=result.created_us`

func racingResultPublication(ctx context.Context, q racingDeliveryQuery, race, channel string, epoch, ready int64) (published int64, required bool, err error) {
	key := "result:" + race + ":" + channel
	var created int64
	err = q.QueryRowContext(ctx, `SELECT CASE WHEN `+completedResultSQL+` THEN published_us ELSE 0 END,created_us
		FROM racing_delivery_jobs result
		WHERE job_key=? AND kind='result' AND subject=? AND destination=?`, key, race, channel).Scan(&published, &created)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	if ready > 0 && ready < epoch && created < epoch {
		return 0, false, nil
	}
	if ready <= 0 || ready < epoch || created < epoch || published < ready {
		published = 0
	}
	return published, true, nil
}

// raceNoticeGate returns the earliest known due time, or a bounded delivery
// disposition. SQL times are UTC microseconds, including the caller's clock.
func (r *RacingDeliveryRepository) raceNoticeGate(ctx context.Context, q racingDeliveryQuery, j usecase.RacingDeliveryJob, guild string, now int64) (int64, error) {
	return r.raceNoticeGateDetail(ctx, q, j, guild, now, nil)
}

type racingNoticeDetail struct {
	previous, reason, recovery   string
	earliest, deadline, pnlUntil int64
}

func (r *RacingDeliveryRepository) raceNoticeGateDetail(ctx context.Context, q racingDeliveryQuery, j usecase.RacingDeliveryJob, guild string, now int64, detail *racingNoticeDetail) (int64, error) {
	var state, week, firstWeek string
	var scheduled, opened, started, epoch int64
	var slot, firstSlot int
	err := q.QueryRowContext(ctx, `SELECT r.state,DATE_FORMAT(r.week_start,'%Y-%m-%d'),r.slot,r.scheduled_us,r.opened_us,
			r.actual_start_us,COALESCE(NULLIF(s.notification_since_us,0),s.updated_us),DATE_FORMAT(o.first_week,'%Y-%m-%d'),o.first_slot
		FROM racing_finance_races r JOIN racing_operations o ON o.id=1
		JOIN racing_settings s ON s.id=1
		WHERE r.id=? AND r.pre_activation_skip=0 AND (?='close' OR (o.suspended_us=0 AND o.fault_reason=''))
			AND s.notifications=1 AND s.channel_id=? AND (?='' OR s.guild_id=?)
			AND (r.week_start>o.first_week OR (r.week_start=o.first_week AND r.slot>=o.first_slot))`,
		j.Subject, j.Kind, j.Destination, guild, guild,
	).Scan(&state, &week, &slot, &scheduled, &opened, &started, &epoch, &firstWeek, &firstSlot)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, usecase.ErrDeliveryOutOfScope
	}
	if err != nil {
		return 0, err
	}
	deadline := scheduled - 5*racingMicrosPerMinute
	if detail != nil {
		detail.deadline = deadline
	}
	if j.Kind == "close" {
		if now >= scheduled {
			return 0, usecase.ErrDeliveryDeadline
		}
		if now < deadline || state != string(usecase.BettingClosed) || started != 0 ||
			opened <= 0 || opened >= deadline || opened < epoch || j.Created.UnixMicro() < epoch {
			return 0, usecase.ErrDeliveryOutOfScope
		}
		return 0, nil
	}
	if now >= deadline {
		return 0, usecase.ErrDeliveryDeadline
	}
	if state != string(usecase.BettingOpen) || opened <= 0 || opened < epoch || j.Created.UnixMicro() < epoch {
		return 0, usecase.ErrDeliveryOutOfScope
	}

	var predecessor, previousState string
	var settled, ready int64
	err = q.QueryRowContext(ctx, `SELECT p.id,p.state,p.settled_us,p.result_ready_us
		FROM racing_finance_races p JOIN racing_operations o ON o.id=1
		WHERE (p.week_start<? OR (p.week_start=? AND p.slot<?))
			AND (p.week_start>o.first_week OR (p.week_start=o.first_week AND p.slot>=o.first_slot))
			AND p.pre_activation_skip=0 ORDER BY p.week_start DESC,p.slot DESC LIMIT 1`,
		week, week, slot,
	).Scan(&predecessor, &previousState, &settled, &ready)
	var due int64
	if err == nil {
		if detail != nil {
			detail.previous = predecessor
		}
		if (previousState != string(usecase.Settled) && previousState != string(usecase.Refunded)) || settled <= 0 {
			if detail != nil {
				detail.reason = "previous_settlement_pending"
			}
			return 0, usecase.ErrDeliveryWaiting
		}
		due = settled + 5*racingMicrosPerMinute
		published, required, err := racingResultPublication(ctx, q, predecessor, j.Destination, epoch, ready)
		if err != nil {
			return 0, err
		}
		if required && published <= 0 {
			if detail != nil {
				if err := racingUnprovenResultDetail(ctx, q, predecessor, j.Destination, epoch, ready, settled, now, detail); err != nil {
					return 0, err
				}
			}
			return due, usecase.ErrDeliveryWaiting
		}
		due = max(due, published)
		// The baseline uses immutable finance and final-publication timestamps.
		// Checking report completion never moves the deadline forward.
		if published > 0 && now >= due && now < due+racingMicrosPerMinute {
			pending, err := r.racePNLPending(ctx, q, predecessor, j.Destination, now)
			if err != nil {
				return 0, err
			}
			if pending {
				if detail != nil {
					detail.reason = "pnl_wait"
					detail.earliest = now
					detail.pnlUntil = due + racingMicrosPerMinute
				}
				return due, usecase.ErrDeliveryWaiting
			}
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	} else if week != firstWeek || slot != firstSlot {
		if detail != nil {
			detail.reason = "previous_race_missing"
		}
		return 0, usecase.ErrDeliveryWaiting
	}

	if j.Kind == "reminder" {
		nominal := deadline - 30*racingMicrosPerMinute
		if opened >= nominal {
			return 0, usecase.ErrDeliveryOutOfScope
		}
		due = max(due, nominal)
		var openPublished int64
		// 旧 open だけは published_us 導入前の正常送信記録も使える。
		// 公開結果の証明を updated_us で代替することはない。
		err := q.QueryRowContext(ctx, `SELECT CASE WHEN published_us>=created_us THEN published_us
				WHEN published_us=0 AND updated_us>=created_us THEN updated_us
				ELSE 0 END
			FROM racing_delivery_jobs WHERE job_key=? AND created_us>=? AND kind='open' AND subject=? AND destination=?
				AND status='done' AND last_error='' AND message_id<>'' AND send_uncertain=0 AND lease_token='' AND lease_until_us=0`,
			"open:"+j.Subject+":"+j.Destination, epoch, j.Subject, j.Destination).Scan(&openPublished)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
		if openPublished <= 0 {
			if detail != nil {
				detail.reason = "current_open_unpublished"
			}
			return due, usecase.ErrDeliveryWaiting
		}
		// An open post within five minutes of the usual reminder time, or
		// within five minutes of this worker catching up, serves as the reminder.
		if openPublished > nominal-5*racingMicrosPerMinute || openPublished > now-5*racingMicrosPerMinute {
			return 0, usecase.ErrDeliveryOutOfScope
		}
	}
	if now < due {
		if detail != nil {
			detail.reason = "settlement_delay"
			if j.Kind == "reminder" && due == deadline-30*racingMicrosPerMinute {
				detail.reason = "before_due"
			}
			detail.earliest = due
		}
		return due, usecase.ErrDeliveryWaiting
	}
	return due, nil
}

// この照会は管理者の詳細診断でのみ実行し、配送ゲートの判断を変更しない。
func racingUnprovenResultDetail(ctx context.Context, q racingDeliveryQuery, race, channel string, epoch, ready, settled, now int64, detail *racingNoticeDetail) error {
	var status, lastError, message, lease string
	var uncertain bool
	var created, updated, leaseUntil, published int64
	err := q.QueryRowContext(ctx, `SELECT status,last_error,message_id,send_uncertain,created_us,updated_us,lease_token,lease_until_us,published_us
		FROM racing_delivery_jobs WHERE job_key=? AND kind='result' AND subject=? AND destination=?`,
		"result:"+race+":"+channel, race, channel).Scan(&status, &lastError, &message, &uncertain, &created, &updated, &lease, &leaseUntil, &published)
	if errors.Is(err, sql.ErrNoRows) {
		detail.reason, detail.recovery = "previous_result_missing", "no_result_job"
		return nil
	}
	if err != nil {
		return err
	}
	detail.reason = "previous_result_unproven"
	switch {
	case uncertain || lastError == "uncertain":
		detail.reason, detail.recovery = "previous_result_uncertain", "uncertain"
	case status == "working" && published > 0:
		detail.recovery = "awaiting_finish"
	case status != "done":
		detail.recovery = "result_not_done"
	case lastError != "":
		detail.recovery = "result_error"
	case message == "":
		detail.recovery = "message_id_missing"
	case lease != "" || leaseUntil != 0:
		detail.recovery = "lease_present"
	case created < epoch || ready < epoch || ready <= 0:
		detail.recovery = "outside_epoch"
	case created > updated || ready > updated || updated > now || settled > now ||
		(published != 0 && (published < created || published < ready)):
		detail.recovery = "timestamp_invalid"
	default:
		// 候補の可能性を示すだけであり、内容照合の成功を意味しない。
		detail.recovery = "message_verification_needed"
	}
	return nil
}

func racingNoticeDisposition(err error) string {
	switch {
	case errors.Is(err, usecase.ErrDeliveryWaiting):
		return "dependency_wait"
	case errors.Is(err, usecase.ErrDeliveryDeadline):
		return "deadline"
	case errors.Is(err, usecase.ErrDeliveryOutOfScope):
		return "out_of_scope"
	}
	return ""
}

func (r *RacingDeliveryRepository) RaceNoticeEligibility(ctx context.Context, j usecase.RacingDeliveryJob, guild string) error {
	now, err := racingDatabaseTime(ctx, r.db)
	if err != nil {
		return err
	}
	_, err = r.raceNoticeGate(ctx, r.db, j, guild, now.UnixMicro())
	return err
}

func (r *RacingDeliveryRepository) reconcileClose(ctx context.Context, tx *sql.Tx, channel string, now int64) error {
	// The key does not contain a destination. Changes to the notification
	// epoch cannot revive a race opened under an earlier configuration.
	_, err := tx.ExecContext(ctx, `INSERT IGNORE INTO racing_delivery_jobs
		(job_key,kind,subject,destination,status,due_us,created_us,updated_us)
		SELECT CONCAT('close:',r.id),'close',r.id,?,'pending',r.scheduled_us-300000000,?,?
		FROM racing_finance_races r JOIN racing_operations o ON o.id=1
		JOIN racing_settings s ON s.id=1 AND s.notifications=1 AND s.channel_id=?
		WHERE (r.week_start>o.first_week OR (r.week_start=o.first_week AND r.slot>=o.first_slot))
			AND r.pre_activation_skip=0
			AND r.state='BettingClosed' AND r.actual_start_us=0 AND r.opened_us>0
			AND r.opened_us>=COALESCE(NULLIF(s.notification_since_us,0),s.updated_us)
			AND r.opened_us<r.scheduled_us-300000000 AND r.scheduled_us-300000000<=? AND r.scheduled_us>?`,
		channel, now, now, channel, now, now)
	return err
}

func (r *RacingDeliveryRepository) expireRaceNotices(ctx context.Context, tx *sql.Tx, now int64) error {
	// Recovery keeps uncertain jobs available for operator reconciliation even
	// after the posting window closes.
	_, err := tx.ExecContext(ctx, `UPDATE racing_delivery_jobs j JOIN racing_finance_races race ON race.id=j.subject
		LEFT JOIN racing_settings s ON s.id=1
		SET j.status='done',j.last_error=IF(race.scheduled_us-IF(j.kind='close',0,300000000)<=?,'deadline','out_of_scope'),
			j.updated_us=?,j.lease_token='',j.lease_until_us=0
		WHERE j.kind IN ('open','reminder','close') AND (j.status='pending' OR (j.status='working' AND j.lease_until_us<=?))
			AND j.send_uncertain=0 AND j.published_us=0
			AND (race.scheduled_us-IF(j.kind='close',0,300000000)<=? OR s.id IS NULL OR s.notifications=0
				OR s.channel_id<>j.destination OR j.created_us<COALESCE(NULLIF(s.notification_since_us,0),s.updated_us))`, now, now, now, now)
	return err
}

func (r *RacingDeliveryRepository) guardTimedNoticeRetry(ctx context.Context, q racingDeliveryQuery, j usecase.RacingDeliveryJob, guild string, now int64) error {
	if !racingTimedNotice(j.Kind) {
		return nil
	}
	_, err := r.raceNoticeGate(ctx, q, j, guild, now)
	if errors.Is(err, usecase.ErrDeliveryWaiting) {
		return nil
	}
	return err
}
