-- name: ReadRacingTipsSettings :one
SELECT * FROM racing_tips_settings WHERE id=1;

-- name: LockRacingTipsSettings :one
SELECT * FROM racing_tips_settings WHERE id=1 FOR UPDATE;

-- name: SaveRacingTipsSettings :exec
INSERT INTO racing_tips_settings (id, post_mode, previous_mode, enabled_since_us, changed_us, cycle_id)
VALUES (1, ?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE post_mode=VALUES(post_mode), previous_mode=VALUES(previous_mode),
    enabled_since_us=VALUES(enabled_since_us), changed_us=VALUES(changed_us), cycle_id=VALUES(cycle_id);

-- name: ReadRacingTipsAudit :one
SELECT after_state FROM racing_management_audit WHERE interaction_id=?;

-- name: RacingTipsGate :one
SELECT s.guild_id, s.channel_id, s.notification_since_us, s.updated_us, o.activated_us, o.loans_not_before_us
FROM racing_settings s JOIN racing_operations o ON o.id=1
WHERE s.id=1 AND s.notifications=1 AND o.suspended_us=0 AND o.fault_reason='' AND o.faulted_us=0
    AND o.first_week<=CAST(sqlc.arg(week_key) AS CHAR);

-- name: RacingTipsSchedule :one
SELECT m.generation_version AS master_version, s.generation_version AS schedule_version
FROM racing_schedules s JOIN racing_master m ON m.id=s.master_id
WHERE s.week_start=CAST(sqlc.arg(week_key) AS CHAR)
    AND JSON_UNQUOTE(JSON_EXTRACT(m.snapshot,'$.Version'))=m.generation_version
    AND JSON_UNQUOTE(JSON_EXTRACT(s.snapshot,'$.Version'))=s.generation_version;

-- name: RacingTipsApplied :one
SELECT CAST(JSON_OBJECT(
    'Engine',JSON_UNQUOTE(JSON_EXTRACT(frozen,'$.Input.EngineVersion')),
    'Config',JSON_UNQUOTE(JSON_EXTRACT(frozen,'$.Input.ConfigVersion')),
    'Conditions',JSON_EXTRACT(frozen,'$.Conditions[*].Snapshot.Version'),
    'Entries',JSON_LENGTH(frozen,'$.Input.Entries'),
    'Odds',JSON_UNQUOTE(JSON_EXTRACT(frozen,'$.Odds.Version')),
    'WinModel',JSON_UNQUOTE(JSON_EXTRACT(frozen,'$.Odds.Standard.Rules[0].ModelVersion'))
    ) AS CHAR) AS versions
FROM racing_finance_races
WHERE scheduled_us >= sqlc.arg(start_us) AND scheduled_us < sqlc.arg(end_us)
    AND state='BettingOpen' AND opened_us>0 AND pre_activation_skip=0
    AND schedule_version=? AND JSON_UNQUOTE(JSON_EXTRACT(frozen,'$.MasterVersion'))=sqlc.arg(master_version)
ORDER BY scheduled_us LIMIT 1;

-- name: RacingTipsProgress :many
SELECT t.tip_number,t.cycle_id,j.send_uncertain,j.published_us
FROM racing_tips_snapshots t JOIN racing_delivery_jobs j ON j.job_key=t.job_key
WHERE t.cycle_id=? OR j.send_uncertain=1;

-- name: RacingTipsLast :one
SELECT t.tip_number,j.published_us
FROM racing_tips_snapshots t JOIN racing_delivery_jobs j ON j.job_key=t.job_key
WHERE j.published_us>0 ORDER BY t.scheduled_us DESC LIMIT 1;

-- name: RacingTipsToday :one
SELECT j.status,j.last_error,t.tip_number
FROM racing_delivery_jobs j JOIN racing_tips_snapshots t ON t.job_key=j.job_key WHERE j.job_key=?;

-- name: InsertRacingTipJob :exec
INSERT INTO racing_delivery_jobs (job_key,kind,subject,destination,status,due_us,created_us,updated_us)
VALUES (?,'tips',?,?,'pending',?,?,?);

-- name: FreezeRacingTip :exec
INSERT INTO racing_tips_snapshots (job_key,guild_id,scheduled_us,cycle_id,tip_number,body_version,payload)
VALUES (?,?,?,?,?,?,?);

-- name: RacingTipsUnfinished :many
SELECT j.job_key, j.destination, j.send_uncertain, j.message_id, j.published_us, t.guild_id, t.scheduled_us
FROM racing_delivery_jobs j JOIN racing_tips_snapshots t ON t.job_key=j.job_key
WHERE j.kind='tips' AND (j.status='pending' OR (j.status='working' AND j.lease_until_us<=?)
    OR (j.status='failed' AND j.send_uncertain=0))
ORDER BY j.job_key FOR UPDATE;

-- name: ResolveRacingTip :exec
UPDATE racing_delivery_jobs
SET status=?, last_error=?, lease_token='', lease_until_us=0, updated_us=?
WHERE job_key=? AND kind='tips';

-- name: LockRacingTip :one
SELECT t.guild_id, t.scheduled_us, t.tip_number, t.payload, j.destination, j.status, j.send_uncertain,
       j.message_id, j.published_us, j.lease_token, j.lease_until_us
FROM racing_tips_snapshots t JOIN racing_delivery_jobs j ON j.job_key=t.job_key
WHERE t.job_key=? AND j.kind='tips' FOR UPDATE;

-- name: ArmRacingTip :execrows
UPDATE racing_delivery_jobs
SET send_uncertain=1, updated_us=?
WHERE job_key=? AND kind='tips' AND status='working' AND lease_token=? AND send_uncertain=0 AND published_us=0
    AND lease_until_us>sqlc.arg(now_us)
    AND sqlc.arg(now_us) < sqlc.arg(deadline_us);

-- name: CheckpointRacingTip :execrows
UPDATE racing_delivery_jobs
SET message_id=?, send_uncertain=0, published_us=?, updated_us=?
WHERE job_key=? AND kind='tips' AND status='working' AND lease_token=? AND send_uncertain=1 AND published_us=0
    AND lease_until_us>sqlc.arg(now_us);

-- name: RetryRacingTip :execrows
UPDATE racing_delivery_jobs
SET status=?, attempts=0, due_us=0, send_uncertain=?, message_id=?, last_error=?, updated_us=?
WHERE job_key=? AND kind='tips' AND status='failed' AND published_us=0;
