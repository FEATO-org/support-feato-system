-- name: CreateGuild :execresult
INSERT INTO guilds (name, discord_id, sheet_id)
VALUES (?, ?, ?);
-- name: FindRegistrationGuild :one
SELECT id, name, discord_id, sheet_id
FROM guilds
WHERE discord_id = ?
LIMIT 1;
-- name: CreateSystemUser :execresult
INSERT INTO system_users (discord_id)
VALUES (?);
-- name: FindByIDSystemUser :one
SELECT *
FROM system_users
WHERE id = ?
LIMIT 1;
-- name: DeleteSystemUser :exec
DELETE FROM system_users
WHERE id = ?;
-- name: CreateSystemUserGuild :execresult
INSERT INTO system_user_guilds (system_user_id, guild_id)
VALUES (?, ?);
-- name: FindByIDSystemUserGuild :one
SELECT *
FROM system_user_guilds
WHERE guild_id = ?
  AND system_user_id = ?;
-- name: FindByGuildIDSystemUserGuild :many
SELECT *
FROM system_user_guilds
WHERE guild_id = ?;
-- name: FindBySystemUserIDSystemUserGuild :many
SELECT *
FROM system_user_guilds
WHERE system_user_id = ?;
-- name: DeleteSystemUserGuild :exec
DELETE FROM system_user_guilds
WHERE system_user_id = ?
  AND guild_id = ?;
