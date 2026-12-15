package infrastructure

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	"github.com/FEATO-org/support-feato-system/usecase"
)

type RacingDeliveryRepository struct{ db *sql.DB }

func NewRacingDeliveryRepository(db *sql.DB) *RacingDeliveryRepository {
	return &RacingDeliveryRepository{db: db}
}

// Reconciliation derives missing events from committed state, so a crash after
// the finance transaction cannot permanently lose an event.
func (r *RacingDeliveryRepository) Reconcile(ctx context.Context, channel, guild, role string, messages, roles bool) error {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now, err := financeDatabaseTime(ctx, tx)
	if err != nil {
		return err
	}
	if messages {
		_, err = tx.ExecContext(ctx, `INSERT IGNORE INTO racing_delivery_jobs (job_key,kind,subject,destination,status,created_us,updated_us)
            SELECT CONCAT('open:',r.id,':',?), 'open',r.id,?,'pending',?,? FROM racing_finance_races r JOIN racing_operations o ON o.id=1 AND r.week_start>=o.first_week JOIN racing_settings s ON s.id=1 AND s.notifications=1 AND s.channel_id=?
            WHERE r.state='BettingOpen' AND r.opened_us>0 AND r.opened_us>=COALESCE(NULLIF(s.notification_since_us,0),s.updated_us) AND r.scheduled_us-300000000>?
              AND NOT EXISTS (SELECT 1 FROM racing_delivery_jobs j WHERE j.kind='open' AND j.subject=r.id AND j.message_id<>'')`, channel, channel, now.UnixMicro(), now.UnixMicro(), channel, now.UnixMicro())
		if err != nil {
			return err
		}
		if err := r.reconcileClose(ctx, tx, channel, now.UnixMicro()); err != nil {
			return err
		}
		// A known first-open time is required: legacy rows with unknown timing
		// cannot safely distinguish a late opening from a delayed worker.
		_, err = tx.ExecContext(ctx, `INSERT IGNORE INTO racing_delivery_jobs (job_key,kind,subject,destination,status,due_us,created_us,updated_us)
            SELECT CONCAT('reminder:',r.id), 'reminder',r.id,?,'pending',r.scheduled_us-2100000000,?,?
            FROM racing_finance_races r JOIN racing_operations o ON o.id=1 AND r.week_start>=o.first_week
            JOIN racing_settings s ON s.id=1 AND s.notifications=1 AND s.channel_id=?
            WHERE r.state='BettingOpen' AND r.opened_us>0 AND r.opened_us<r.scheduled_us-2100000000
              AND r.opened_us>=COALESCE(NULLIF(s.notification_since_us,0),s.updated_us) AND r.scheduled_us-300000000>?
              AND NOT EXISTS (SELECT 1 FROM racing_delivery_jobs j WHERE j.kind='reminder' AND j.subject=r.id)`,
			channel, now.UnixMicro(), now.UnixMicro(), channel, now.UnixMicro())
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT IGNORE INTO racing_delivery_jobs (job_key,kind,subject,destination,status,created_us,updated_us)
            SELECT CONCAT('result:',r.id,':',?), 'result',r.id,?,'pending',?,? FROM racing_finance_races r JOIN racing_operations o ON o.id=1 AND r.week_start>=o.first_week JOIN racing_settings s ON s.id=1 AND s.notifications=1 AND s.channel_id=?
            WHERE r.state IN ('ResultConfirmed','Settled','Cancelled','Refunded') AND r.pre_activation_skip=0 AND r.result_ready_us>0 AND r.result_ready_us>=COALESCE(NULLIF(s.notification_since_us,0),s.updated_us)`, channel, channel, now.UnixMicro(), now.UnixMicro(), channel)
		if err != nil {
			return err
		}
		if err := r.reconcileRacePNL(ctx, tx, channel, now.UnixMicro()); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT IGNORE INTO racing_delivery_jobs (job_key,kind,subject,destination,status,due_us,created_us,updated_us)
			SELECT CONCAT('weekly:',SUBSTRING(f.operation_key,8),':',?), 'weekly',SUBSTRING(f.operation_key,8),?,'pending',
			  IF(n.week_start IS NULL,f.created_us+120000000,0),?,?
			FROM fgb_receipts f JOIN racing_operations o ON o.id=1 JOIN racing_settings s ON s.id=1 AND s.notifications=1 AND s.channel_id=?
			LEFT JOIN racing_schedules n ON n.week_start=DATE_ADD(STR_TO_DATE(SUBSTRING(f.operation_key,8),'%Y-%m-%d'), INTERVAL 7 DAY)
			WHERE f.operation_key LIKE 'weekly:____-__-__' AND f.created_us>=COALESCE(NULLIF(s.notification_since_us,0),s.updated_us) AND SUBSTRING(f.operation_key,8)>=DATE_FORMAT(o.first_week,'%Y-%m-%d')`, channel, channel, now.UnixMicro(), now.UnixMicro(), channel)
		if err != nil {
			return err
		}
	}
	if err := r.expireRaceNotices(ctx, tx, now.UnixMicro()); err != nil {
		return err
	}
	if messages {
		_, err = tx.ExecContext(ctx, `UPDATE racing_delivery_jobs j JOIN racing_schedules n
			ON n.week_start=DATE_ADD(STR_TO_DATE(j.subject,'%Y-%m-%d'),INTERVAL 7 DAY)
			SET j.due_us=0 WHERE j.kind='weekly' AND j.status='pending' AND j.attempts=0 AND j.due_us>? AND j.destination=?`,
			now.UnixMicro(), channel)
		if err != nil {
			return err
		}
	}
	if roles {
		_, err = tx.ExecContext(ctx, `INSERT IGNORE INTO racing_delivery_jobs (job_key,kind,subject,destination,status,created_us,updated_us)
			SELECT CONCAT('role:',discord_id,':',?,':',?), 'role',discord_id,?,'pending',?,? FROM fgb_accounts WHERE EXISTS (SELECT 1 FROM racing_operations WHERE id=1)`, guild, role, guild, now.UnixMicro(), now.UnixMicro())
		if err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if err := r.reconcileTips(ctx, channel, guild, messages); err != nil {
		return errors.Join(usecase.ErrRacingTips, err)
	}
	return nil
}

func (r *RacingDeliveryRepository) Claim(ctx context.Context, lease time.Duration, channel, guild, role string) (job usecase.RacingDeliveryJob, ok bool, err error) {
	token := make([]byte, 16)
	if _, err = rand.Read(token); err != nil {
		return
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return job, false, err
	}
	defer tx.Rollback()
	now, err := financeDatabaseTime(ctx, tx)
	if err != nil {
		return job, false, err
	}
	for inspected := 0; ; inspected++ {
		if inspected >= 32 {
			return usecase.RacingDeliveryJob{}, false, tx.Commit()
		}
		var created, published int64
		job = usecase.RacingDeliveryJob{}
		err = tx.QueryRowContext(ctx, `SELECT job_key,kind,subject,destination,attempts,message_id,stage,send_uncertain,created_us,published_us,last_error='manual_retry' FROM racing_delivery_jobs
			WHERE ((status='pending' AND due_us<=?) OR (status='working' AND lease_until_us<=?))
			AND ((kind='role' AND destination=? AND job_key=CONCAT('role:',subject,':',?,':',?))
				OR (kind<>'role' AND destination<>'' AND destination=?)
				OR (kind='tips' AND send_uncertain=1 AND message_id<>''))
			AND (kind<>'race_pnl_page' OR send_uncertain=1 OR published_us>0 OR EXISTS (
				SELECT 1 FROM racing_pnl_delivery_pages page
				JOIN racing_pnl_delivery_pages previous ON previous.root_key=page.root_key AND previous.page_no=page.page_no-1
				JOIN racing_delivery_jobs proof ON proof.job_key=previous.job_key AND proof.published_us>0
				WHERE page.job_key=racing_delivery_jobs.job_key))
			ORDER BY CASE WHEN kind='close' THEN 0 ELSE 1 END,
				IF(last_error='dependency_wait',due_us,created_us),job_key LIMIT 1 FOR UPDATE`,
			now.UnixMicro(), now.UnixMicro(), guild, guild, role, channel).
			Scan(&job.Key, &job.Kind, &job.Subject, &job.Destination, &job.Attempts, &job.MessageID, &job.Stage, &job.SendUncertain, &created, &published, &job.ManualRetry)
		if errors.Is(err, sql.ErrNoRows) {
			return job, false, tx.Commit()
		}
		if err != nil {
			return job, false, err
		}
		job.Created, job.PublishedAt = financeTime(created), financeTime(published)
		job.ResultPublished = job.Kind == "result" && published > 0
		if job.SendUncertain || !job.PublishedAt.IsZero() {
			break
		}
		if !racingTimedNotice(job.Kind) {
			break
		}
		due, gateErr := r.raceNoticeGate(ctx, tx, job, "", now.UnixMicro())
		if gateErr == nil {
			break
		}
		reason := racingNoticeDisposition(gateErr)
		if reason == "" {
			return job, false, gateErr
		}
		status := "done"
		if reason == "dependency_wait" {
			status = "pending"
			due = max(due, now.Add(time.Second).UnixMicro())
		}
		if _, err = tx.ExecContext(ctx, `UPDATE racing_delivery_jobs
			SET status=?,due_us=?,lease_token='',lease_until_us=0,last_error=?,updated_us=? WHERE job_key=?`,
			status, due, reason, now.UnixMicro(), job.Key); err != nil {
			return job, false, err
		}
	}
	job.Token = hex.EncodeToString(token)
	job.Attempts++
	_, err = tx.ExecContext(ctx, `UPDATE racing_delivery_jobs SET status='working',attempts=?,lease_token=?,lease_until_us=?,updated_us=? WHERE job_key=?`, job.Attempts, job.Token, now.Add(lease).UnixMicro(), now.UnixMicro(), job.Key)
	if err != nil {
		return job, false, err
	}
	if err = tx.Commit(); err != nil {
		return job, false, err
	}
	return job, true, nil
}

func (r *RacingDeliveryRepository) Checkpoint(ctx context.Context, j usecase.RacingDeliveryJob) error {
	if j.Kind == "tips" {
		return r.checkpointTip(ctx, j)
	}
	if j.ResultPublished && j.Kind != "result" ||
		(j.ResultPublished || j.NoticePublished) && (j.SendUncertain || j.MessageID == "") {
		return usecase.ErrFinanceState
	}
	result, err := r.db.ExecContext(ctx, `UPDATE racing_delivery_jobs
		SET message_id=?,stage=?,send_uncertain=?,
			published_us=IF(published_us=0 AND ((kind='result' AND ?) OR (kind IN ('open','close','race_pnl','race_pnl_page') AND ?)),
				TIMESTAMPDIFF(MICROSECOND,'1970-01-01 00:00:00',UTC_TIMESTAMP(6)),published_us),
			updated_us=TIMESTAMPDIFF(MICROSECOND,'1970-01-01 00:00:00',UTC_TIMESTAMP(6))
		WHERE job_key=? AND status='working' AND lease_token=? AND lease_until_us>TIMESTAMPDIFF(MICROSECOND,'1970-01-01 00:00:00',UTC_TIMESTAMP(6))`,
		j.MessageID, j.Stage, j.SendUncertain, j.ResultPublished, j.NoticePublished, j.Key, j.Token)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return usecase.ErrDeliveryLease
	}
	return nil
}

// Finish records only a bounded classification. Discord errors can contain IDs.
func (r *RacingDeliveryRepository) Finish(ctx context.Context, j usecase.RacingDeliveryJob, status string, retry time.Duration) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now, err := financeDatabaseTime(ctx, tx)
	if err != nil {
		return err
	}
	next := "done"
	if status != "" && status != "deadline" && status != "out_of_scope" {
		next = "pending"
	}
	if status == "dependency_wait" {
		retry = time.Second
	}
	if status == "permanent" || status == "uncertain" || status == "message_missing" || status == "permission" || status == "role_unsafe" || status == "member_missing" {
		next = "failed"
	}
	if j.Kind == "role" && status == "" {
		next = "pending"
		retry = 5 * time.Minute
	}
	result, err := tx.ExecContext(ctx, `UPDATE racing_delivery_jobs SET status=?,due_us=?,attempts=CASE WHEN kind='role' AND ?='' THEN 0 WHEN ?='dependency_wait' THEN GREATEST(attempts-1,0) ELSE attempts END,lease_token='',lease_until_us=0,last_error=?,updated_us=? WHERE job_key=? AND status='working' AND lease_token=? AND lease_until_us>?`, next, now.Add(retry).UnixMicro(), status, status, status, now.UnixMicro(), j.Key, j.Token, now.UnixMicro())
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return usecase.ErrDeliveryLease
	}
	return tx.Commit()
}

// Retry releases one failed job after an operator has reconciled any unknown send.
// For an uncertain send supply its verified Discord message ID, or explicitly
// confirm that no message was sent. It never updates a currently leased job.
func (r *RacingDeliveryRepository) Retry(ctx context.Context, key, messageID string, confirmedAbsent bool) error {
	if key == "" || len(key) > 128 || (messageID != "" && confirmedAbsent) || len(messageID) > 20 {
		return usecase.ErrFinanceState
	}
	for _, c := range messageID {
		if c < '0' || c > '9' {
			return usecase.ErrFinanceState
		}
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var uncertain bool
	var existing string
	var j usecase.RacingDeliveryJob
	var created int64
	err = tx.QueryRowContext(ctx, `SELECT send_uncertain,message_id,kind,subject,destination,created_us FROM racing_delivery_jobs WHERE job_key=? AND status='failed' FOR UPDATE`, key).Scan(&uncertain, &existing, &j.Kind, &j.Subject, &j.Destination, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return usecase.ErrFinanceMissing
	}
	if err != nil {
		return err
	}
	j.Key, j.Created = key, financeTime(created)
	now, err := financeDatabaseTime(ctx, tx)
	if err != nil {
		return err
	}
	if j.Kind == "tips" {
		if err := retryTip(ctx, tx, key, "", messageID, confirmedAbsent); err != nil {
			return err
		}
		return tx.Commit()
	}
	if err := r.guardTimedNoticeRetry(ctx, tx, j, "", now.UnixMicro()); err != nil {
		return err
	}
	if uncertain && existing == "" && messageID == "" && !confirmedAbsent {
		return usecase.ErrFinanceState
	}
	if existing != "" && messageID != "" && existing != messageID {
		return usecase.ErrFinanceConflict
	}
	if messageID == "" {
		messageID = existing
	}
	_, err = tx.ExecContext(ctx, `UPDATE racing_delivery_jobs SET status='pending',attempts=0,due_us=0,send_uncertain=0,message_id=?,last_error='manual_retry',updated_us=TIMESTAMPDIFF(MICROSECOND,'1970-01-01 00:00:00',UTC_TIMESTAMP(6)) WHERE job_key=?`, messageID, key)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// ReminderEligible rechecks the authoritative state and database clock just
// before sending; a late, suspended, or reconfigured job is terminally skipped.
func (r *RacingDeliveryRepository) ReminderEligible(ctx context.Context, j usecase.RacingDeliveryJob) (bool, error) {
	var eligible bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM racing_finance_races r JOIN racing_operations o ON o.id=1
		JOIN racing_settings s ON s.id=1
		WHERE r.id=? AND r.state='BettingOpen' AND o.suspended_us=0 AND o.fault_reason=''
		AND s.notifications=1 AND s.channel_id=? AND COALESCE(NULLIF(s.notification_since_us,0),s.updated_us)<=?
		AND r.opened_us>0 AND r.opened_us<r.scheduled_us-2100000000
		AND TIMESTAMPDIFF(MICROSECOND,'1970-01-01 00:00:00',UTC_TIMESTAMP(6))>=r.scheduled_us-2100000000
		AND TIMESTAMPDIFF(MICROSECOND,'1970-01-01 00:00:00',UTC_TIMESTAMP(6))<r.scheduled_us-300000000)`, j.Subject, j.Destination, j.Created.UnixMicro()).Scan(&eligible)
	return eligible, err
}

// MessageEligible prevents a leased job from following a changed destination or
// disabled notification configuration. Already queued jobs remain bound to the
// configuration under which they were created.
func (r *RacingDeliveryRepository) MessageEligible(ctx context.Context, j usecase.RacingDeliveryJob, guild string) (bool, error) {
	var eligible bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM racing_settings
		WHERE id=1 AND notifications=1 AND guild_id=? AND channel_id=? AND COALESCE(NULLIF(notification_since_us,0),updated_us)<=?)`, guild, j.Destination, j.Created.UnixMicro()).Scan(&eligible)
	if err != nil || !eligible || !racingTimedNotice(j.Kind) {
		return eligible, err
	}
	err = r.RaceNoticeEligibility(ctx, j, guild)
	if racingNoticeDisposition(err) != "" {
		return false, nil
	}
	return err == nil, err
}

// RoleEligible is checked immediately before modifying a Discord role.
func (r *RacingDeliveryRepository) RoleEligible(ctx context.Context, guild, role string) (bool, error) {
	var eligible bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM racing_settings WHERE id=1 AND role_sync=1 AND guild_id=? AND role_id=?)`, guild, role).Scan(&eligible)
	return eligible, err
}

func (r *RacingDeliveryRepository) CheckDeliveryLease(ctx context.Context, j usecase.RacingDeliveryJob) error {
	var leased bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM racing_delivery_jobs
		WHERE job_key=? AND status='working' AND lease_token=?
		AND lease_until_us>TIMESTAMPDIFF(MICROSECOND,'1970-01-01 00:00:00',UTC_TIMESTAMP(6)))`,
		j.Key, j.Token).Scan(&leased)
	if err != nil {
		return err
	}
	if !leased {
		return usecase.ErrDeliveryLease
	}
	return nil
}
