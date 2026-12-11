-- Apply only after prepare and the documented pre/post backfill verification.
-- Repeat safely while all writers are stopped and no new-contract data exists.
DELIMITER //
CREATE OR REPLACE PROCEDURE racing_standard_validate_finalization()
BEGIN
  IF EXISTS (SELECT 1 FROM racing_tickets WHERE horse_id IS NULL OR horse_id <= 0
    OR ticket_kind IS NULL OR BINARY ticket_kind <> BINARY 'win'
    OR selection IS NULL OR BINARY selection <> BINARY CONCAT('[', horse_id, ']')
    OR selection_key IS NULL OR BINARY selection_key <> BINARY CAST(horse_id AS CHAR)
    OR odds_version IS NULL OR BINARY odds_version <> BINARY '1'
    OR rule_version IS NULL OR BINARY rule_version <> BINARY '1') THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='Incomplete or inconsistent legacy racing ticket backfill';
  END IF;
  IF NOT EXISTS (SELECT index_name FROM information_schema.statistics WHERE table_schema=DATABASE()
    AND table_name='racing_tickets' AND non_unique=0 GROUP BY index_name
    HAVING GROUP_CONCAT(column_name ORDER BY seq_in_index SEPARATOR ',')='race_id,discord_id,ticket_kind,selection_key,active') THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='Missing racing ticket selection unique index';
  END IF;
END//
DELIMITER ;
CALL racing_standard_validate_finalization();
DROP PROCEDURE racing_standard_validate_finalization;

CREATE TABLE IF NOT EXISTS racing_standard_sales (
  id TINYINT PRIMARY KEY CHECK (id = 1),
  multi_win BOOLEAN NOT NULL DEFAULT FALSE,
  place_enabled BOOLEAN NOT NULL DEFAULT FALSE,
  quinella_enabled BOOLEAN NOT NULL DEFAULT FALSE,
  exacta_enabled BOOLEAN NOT NULL DEFAULT FALSE
) ENGINE=InnoDB;

ALTER TABLE racing_tickets
  MODIFY COLUMN horse_id INT NULL CHECK (horse_id IS NULL OR horse_id > 0),
  MODIFY COLUMN ticket_kind VARCHAR(12) CHARACTER SET ascii COLLATE ascii_bin NOT NULL CHECK (ticket_kind IN ('win','place','quinella','exacta')),
  MODIFY COLUMN selection LONGTEXT CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL CHECK (JSON_VALID(selection)),
  MODIFY COLUMN selection_key VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  MODIFY COLUMN odds_version VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  MODIFY COLUMN rule_version VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  MODIFY COLUMN odds_tenths SMALLINT NOT NULL CHECK (odds_tenths BETWEEN 11 AND 10000);

-- Last: preserve the previous uniqueness until the replacement is established.
ALTER TABLE racing_tickets DROP INDEX IF EXISTS uq_racing_ticket_active;
