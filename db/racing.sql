-- name: CreateRacingMaster :exec
INSERT INTO racing_master (id, generation_version, generation_seed, snapshot)
VALUES (1, ?, ?, ?);

-- name: ReadRacingMaster :one
SELECT snapshot FROM racing_master WHERE id = 1;

-- name: LockRacingMaster :one
SELECT snapshot FROM racing_master WHERE id = 1 FOR UPDATE;

-- name: RecentRacingSchedules :many
SELECT snapshot FROM racing_schedules ORDER BY week_start DESC LIMIT 8;

-- name: ReadRacingWeek :one
SELECT week_start IS NOT NULL AS present FROM racing_schedules WHERE week_start = CAST(sqlc.arg(week_key) AS CHAR);

-- name: CreateRacingSchedule :exec
INSERT INTO racing_schedules (week_start, master_id, generation_version, generation_seed, snapshot)
VALUES (CAST(sqlc.arg(week_key) AS CHAR), 1, ?, ?, ?);
