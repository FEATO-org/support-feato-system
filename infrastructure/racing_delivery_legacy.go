package infrastructure

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/FEATO-org/support-feato-system/usecase"
)

// 候補は期限内の通知が実際に依存する直前競走に限定する。旧版の
// stage は最終編集経路で進まない場合があり、公開の証拠には使えない。
const legacyResultCandidateSQL = `SELECT j.job_key,n.job_key,p.id,j.message_id,
	j.created_us,j.updated_us,p.state,p.scheduled_us,p.opened_us,p.actual_start_us,
	p.settled_us,p.result_ready_us,p.schedule_version,p.frozen,p.result,p.result_id,
	p.cancellation_reason,sc.snapshot,m.snapshot,
	c.id,c.scheduled_us,c.opened_us,n.created_us,
	COALESCE(NULLIF(s.notification_since_us,0),s.updated_us),s.revision,
	CAST(o.first_week AS CHAR),o.first_slot
 FROM racing_delivery_jobs n
 JOIN racing_finance_races c ON c.id=n.subject
 JOIN racing_operations o ON o.id=1 AND o.suspended_us=0 AND o.fault_reason=''
 JOIN racing_settings s ON s.id=1 AND s.notifications=1 AND s.guild_id=? AND s.channel_id=?
 JOIN racing_finance_races p ON p.id=(
	SELECT prev.id FROM racing_finance_races prev
	WHERE (prev.week_start<c.week_start OR (prev.week_start=c.week_start AND prev.slot<c.slot))
	 AND (prev.week_start>o.first_week OR (prev.week_start=o.first_week AND prev.slot>=o.first_slot))
	 AND prev.pre_activation_skip=0 ORDER BY prev.week_start DESC,prev.slot DESC LIMIT 1)
 JOIN racing_delivery_jobs j ON j.job_key=CONCAT('result:',p.id,':',s.channel_id)
 JOIN racing_schedules sc ON sc.week_start=p.week_start
 JOIN racing_master m ON m.id=1
 WHERE n.kind IN ('open','reminder') AND n.status='pending' AND n.destination=s.channel_id
 AND n.send_uncertain=0 AND n.published_us=0 AND n.lease_token='' AND n.lease_until_us=0
 AND (n.kind<>'open' OR n.job_key=CONCAT('open:',c.id,':',s.channel_id))
 AND (n.kind<>'reminder' OR (n.job_key=CONCAT('reminder:',c.id) AND c.opened_us<c.scheduled_us-2100000000))
 AND c.state='BettingOpen' AND c.pre_activation_skip=0 AND c.opened_us>0
 AND c.opened_us<=TIMESTAMPDIFF(MICROSECOND,'1970-01-01',UTC_TIMESTAMP(6))
 AND n.created_us<=TIMESTAMPDIFF(MICROSECOND,'1970-01-01',UTC_TIMESTAMP(6))
 AND c.opened_us>=COALESCE(NULLIF(s.notification_since_us,0),s.updated_us)
 AND n.created_us>=COALESCE(NULLIF(s.notification_since_us,0),s.updated_us)
 AND c.scheduled_us-300000000>TIMESTAMPDIFF(MICROSECOND,'1970-01-01',UTC_TIMESTAMP(6))
 AND (c.week_start>o.first_week OR (c.week_start=o.first_week AND c.slot>=o.first_slot))
 AND p.state IN ('Settled','Refunded') AND p.settled_us>0 AND p.result_ready_us>0
 AND j.kind='result' AND j.subject=p.id AND j.destination=s.channel_id
 AND j.status='done' AND j.last_error='' AND j.published_us=0 AND j.message_id<>''
 AND j.send_uncertain=0 AND j.lease_token='' AND j.lease_until_us=0
 AND p.result_ready_us>=COALESCE(NULLIF(s.notification_since_us,0),s.updated_us)
 AND j.created_us>=COALESCE(NULLIF(s.notification_since_us,0),s.updated_us)
 AND j.updated_us>=j.created_us AND j.updated_us>=p.result_ready_us
 AND j.updated_us<=TIMESTAMPDIFF(MICROSECOND,'1970-01-01',UTC_TIMESTAMP(6))
 AND p.settled_us<=TIMESTAMPDIFF(MICROSECOND,'1970-01-01',UTC_TIMESTAMP(6))
 AND (?='' OR j.job_key=?) AND (?='' OR n.job_key=?)
 ORDER BY c.scheduled_us,n.job_key LIMIT 1`

type legacyCandidateQuery interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readLegacyResultCandidate(ctx context.Context, q legacyCandidateQuery, guild, channel, jobKey, noticeKey string, lock bool) (usecase.RacingLegacyResult, bool, error) {
	query := legacyResultCandidateSQL
	if lock {
		query += " FOR UPDATE"
	}
	var candidate usecase.RacingLegacyResult
	candidate.Guild, candidate.Channel = guild, channel
	var jobCreated, jobUpdated, scheduled, opened, actual, settled, ready int64
	var currentScheduled, currentOpened, noticeCreated, epoch, revision int64
	var state, version, reason, schedule, master, current, firstWeek string
	var firstSlot int
	var frozen, result, resultID sql.NullString
	err := q.QueryRowContext(ctx, query, guild, channel, jobKey, jobKey, noticeKey, noticeKey).Scan(
		&candidate.JobKey, &candidate.NoticeKey, &candidate.RaceID, &candidate.MessageID,
		&jobCreated, &jobUpdated, &state, &scheduled, &opened, &actual, &settled, &ready,
		&version, &frozen, &result, &resultID, &reason, &schedule, &master, &current,
		&currentScheduled, &currentOpened, &noticeCreated, &epoch, &revision, &firstWeek, &firstSlot)
	if errors.Is(err, sql.ErrNoRows) {
		return usecase.RacingLegacyResult{}, false, nil
	}
	if err != nil {
		return usecase.RacingLegacyResult{}, false, err
	}
	// 検証中に結果、番組、設定または依存関係が変化した場合は証明を保存しない。
	snapshot, err := json.Marshal([]any{candidate, jobCreated, jobUpdated, state, scheduled,
		opened, actual, settled, ready, version, frozen, result, resultID, reason, schedule,
		master, current, currentScheduled, currentOpened, noticeCreated, epoch, revision, firstWeek, firstSlot})
	if err != nil {
		return usecase.RacingLegacyResult{}, false, err
	}
	candidate.Snapshot = sha256.Sum256(snapshot)
	return candidate, true, nil
}

func (r *RacingDeliveryRepository) LegacyResultCandidate(ctx context.Context, guild, channel string) (usecase.RacingLegacyResult, bool, error) {
	return readLegacyResultCandidate(ctx, r.db, guild, channel, "", "", false)
}

func (r *RacingDeliveryRepository) ConfirmLegacyResult(ctx context.Context, candidate usecase.RacingLegacyResult) (bool, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	current, found, err := readLegacyResultCandidate(ctx, tx, candidate.Guild, candidate.Channel, candidate.JobKey, candidate.NoticeKey, true)
	if err != nil || !found || current != candidate {
		return false, err
	}
	// 旧完了行の来歴を識別できないため、投稿時刻でなくDB上の照合時刻を記録する。
	result, err := tx.ExecContext(ctx, `UPDATE racing_delivery_jobs
		SET published_us=TIMESTAMPDIFF(MICROSECOND,'1970-01-01',UTC_TIMESTAMP(6))
		WHERE job_key=? AND status='done' AND published_us=0 AND last_error=''
		AND message_id=? AND send_uncertain=0 AND lease_token='' AND lease_until_us=0`, candidate.JobKey, candidate.MessageID)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err != nil || count != 1 {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}
