-- name: RacingHistoryMaster :one
SELECT generation_version, generation_seed, snapshot FROM racing_master WHERE id=1;

-- name: RacingHistoryManagement :one
SELECT CONCAT('', first_week) AS first_week, first_slot FROM racing_operations WHERE id=1;

-- name: RacingHistoryFirstSchedule :one
SELECT CONCAT('', week_start) AS first_week FROM racing_schedules ORDER BY week_start LIMIT 1;

-- name: RacingHistoryFirstRace :one
SELECT CONCAT('', week_start) AS first_week, scheduled_us FROM racing_finance_races ORDER BY scheduled_us LIMIT 1;

-- name: RacingHistoryFirstStart :one
SELECT actual_start_us FROM racing_finance_races WHERE actual_start_us<>0 ORDER BY actual_start_us LIMIT 1;

-- name: RacingHistoryLatestOpening :one
SELECT opened_us FROM racing_finance_races ORDER BY opened_us DESC LIMIT 1;

-- name: RacingHistoryBlocksFirstWeek :one
SELECT COUNT(*) FROM racing_backfill_batches WHERE before_week > CAST(sqlc.arg(week_key) AS CHAR);

-- name: RacingHistoryBatches :many
SELECT id, CONCAT('', first_week) AS first_week_key, CONCAT('', before_week) AS before_week_key,
       generation_seed, manifest, generated_us, imported_us
FROM racing_backfill_batches ORDER BY first_week;

-- name: LockHistoryManagement :one
SELECT id FROM racing_management_lock WHERE id=1 FOR UPDATE;

-- name: RacingHistoryPriorWeeks :many
SELECT CONCAT('', week_start) AS week_key, snapshot FROM racing_backfill_weeks
WHERE week_start < CAST(sqlc.arg(first_week_key) AS CHAR)
ORDER BY week_start;

-- name: CreateRacingHistoryBatch :exec
INSERT INTO racing_backfill_batches (id, first_week, before_week, generation_seed, master_snapshot, manifest, generated_us)
VALUES (?, CAST(sqlc.arg(first_week_key) AS CHAR), CAST(sqlc.arg(before_week_key) AS CHAR), ?, ?, ?, ?);

-- name: CreateRacingHistoryWeek :exec
INSERT INTO racing_backfill_weeks (week_start, batch_id, snapshot)
VALUES (CAST(sqlc.arg(week_key) AS CHAR), ?, ?);

-- name: CreateRacingHistoryRace :exec
INSERT INTO racing_backfill_races (id, week_start, slot, started_us, frozen, result, input_digest, result_digest)
VALUES (?, CAST(sqlc.arg(week_key) AS CHAR), ?, ?, ?, ?, ?, ?);

-- name: PublishRacingHistoryBatch :execrows
UPDATE racing_backfill_batches SET imported_us=? WHERE id=? AND imported_us=0;

-- name: ListRacingHistory :many
SELECT r.id, r.started_us, r.frozen, r.result, r.input_digest, r.result_digest, b.imported_us
FROM racing_backfill_races r
JOIN racing_backfill_weeks w ON w.week_start=r.week_start
JOIN racing_backfill_batches b ON b.id=w.batch_id
WHERE b.imported_us>0 AND b.imported_us<=sqlc.arg(as_of_us)
ORDER BY r.started_us;

-- name: ReadRacingHistoryRace :one
SELECT r.id, r.started_us, r.frozen, r.result, r.input_digest, r.result_digest, b.imported_us
FROM racing_backfill_races r
JOIN racing_backfill_weeks w ON w.week_start=r.week_start
JOIN racing_backfill_batches b ON b.id=w.batch_id
WHERE r.id=? AND b.imported_us>0 AND b.imported_us<=sqlc.arg(as_of_us);
