-- Run only with every old writer stopped. DDL commits independently in MariaDB.
-- Re-running leaves a complete backfill intact and rejects partial/inconsistent rows.
ALTER TABLE racing_tickets
  ADD COLUMN IF NOT EXISTS ticket_kind VARCHAR(12) CHARACTER SET ascii COLLATE ascii_bin NULL,
  ADD COLUMN IF NOT EXISTS selection LONGTEXT CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NULL,
  ADD COLUMN IF NOT EXISTS selection_key VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NULL,
  ADD COLUMN IF NOT EXISTS odds_version VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NULL,
  ADD COLUMN IF NOT EXISTS rule_version VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NULL;

UPDATE racing_tickets SET ticket_kind='win', selection=CONCAT('[', horse_id, ']'),
  selection_key=CAST(horse_id AS CHAR), odds_version='1', rule_version='1'
WHERE ticket_kind IS NULL AND selection IS NULL AND selection_key IS NULL
  AND odds_version IS NULL AND rule_version IS NULL;

DELIMITER //
CREATE OR REPLACE PROCEDURE racing_standard_validate_legacy()
BEGIN
  IF EXISTS (SELECT 1 FROM racing_tickets WHERE horse_id IS NULL OR horse_id <= 0
    OR ticket_kind IS NULL OR BINARY ticket_kind <> BINARY 'win'
    OR selection IS NULL OR BINARY selection <> BINARY CONCAT('[', horse_id, ']')
    OR selection_key IS NULL OR BINARY selection_key <> BINARY CAST(horse_id AS CHAR)
    OR odds_version IS NULL OR BINARY odds_version <> BINARY '1'
    OR rule_version IS NULL OR BINARY rule_version <> BINARY '1') THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='Incomplete or inconsistent legacy racing ticket backfill';
  END IF;
  IF EXISTS (SELECT 1 FROM racing_tickets WHERE active=1
    GROUP BY race_id,discord_id,ticket_kind,selection_key HAVING COUNT(*) > 1) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='Duplicate active racing ticket selection';
  END IF;
END//
DELIMITER ;
CALL racing_standard_validate_legacy();
DROP PROCEDURE racing_standard_validate_legacy;

-- This index is installed before the old race/user unique index is removed.
ALTER TABLE racing_tickets ADD UNIQUE INDEX IF NOT EXISTS uq_racing_ticket_selection_active
  (race_id,discord_id,ticket_kind,selection_key,active);
