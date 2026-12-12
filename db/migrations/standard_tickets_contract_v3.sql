-- Apply after the legacy prepare/finalize scripts or to a stopped PR #118
-- intermediate schema. Never run with any writer, worker or old binary active.
-- The MariaDB ALTER statements commit independently and can be rerun.
DELIMITER //
CREATE OR REPLACE PROCEDURE racing_validate_v3_prerequisites()
BEGIN
  IF (SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE()
    AND table_name='racing_tickets'
    AND column_name IN ('ticket_kind','selection','selection_key','odds_version','rule_version')
    AND is_nullable='NO') <> 5 THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='Complete legacy ticket backfill and finalization first';
  END IF;
  IF EXISTS (SELECT 1 FROM information_schema.statistics WHERE table_schema=DATABASE()
    AND table_name='racing_tickets' AND index_name='uq_racing_ticket_active') OR
    NOT EXISTS (SELECT index_name FROM information_schema.statistics WHERE table_schema=DATABASE()
    AND table_name='racing_tickets' AND non_unique=0 GROUP BY index_name
    HAVING GROUP_CONCAT(column_name ORDER BY seq_in_index SEPARATOR ',')='race_id,discord_id,ticket_kind,selection_key,active') THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='Complete racing ticket index replacement first';
  END IF;
  IF EXISTS (SELECT 1 FROM racing_tickets WHERE ticket_kind IS NULL OR selection IS NULL OR selection_key IS NULL
    OR odds_version IS NULL OR rule_version IS NULL OR NOT JSON_VALID(selection)) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='Invalid racing ticket backfill';
  END IF;
END//
DELIMITER ;
CALL racing_validate_v3_prerequisites();
DROP PROCEDURE racing_validate_v3_prerequisites;

-- MODIFY replaces the column-level CHECK in MariaDB. Existing records retain
-- their frozen contract; usecase and audit enforce the old per-race limits.
ALTER TABLE racing_tickets
  MODIFY COLUMN ticket_kind VARCHAR(12) CHARACTER SET ascii COLLATE ascii_bin NOT NULL CHECK (ticket_kind IN ('win','place','quinella','exacta')) AFTER horse_id,
  MODIFY COLUMN selection LONGTEXT CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL CHECK (JSON_VALID(selection)) AFTER ticket_kind,
  MODIFY COLUMN selection_key VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL AFTER selection,
  MODIFY COLUMN odds_version VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL AFTER selection_key,
  MODIFY COLUMN rule_version VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL AFTER odds_version,
  MODIFY COLUMN odds_tenths SMALLINT NOT NULL CHECK (odds_tenths BETWEEN 10 AND 10000),
  MODIFY COLUMN stake BIGINT NOT NULL CHECK (stake BETWEEN 10 AND 1000 AND stake % 10 = 0);

ALTER TABLE racing_standard_sales
  ADD COLUMN IF NOT EXISTS profile_id VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS profile_digest CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS racing_standard_profile_approvals (
  profile_id VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  profile_digest CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  guild_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  actor_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  interaction_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  approved_us BIGINT NOT NULL,
  PRIMARY KEY (profile_id, profile_digest),
  UNIQUE KEY uq_racing_profile_approval_interaction (interaction_id)
) ENGINE=InnoDB;
