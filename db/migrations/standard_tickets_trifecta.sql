-- 形式3への移行完了後に全writer停止・計画承認下でのみ実行する。
-- 旧券・凍結済み契約を維持し、三連単の発売設定は必ず初期OFF。
ALTER TABLE racing_tickets
  MODIFY COLUMN ticket_kind VARCHAR(12) CHARACTER SET ascii COLLATE ascii_bin NOT NULL CHECK (ticket_kind IN ('win','place','quinella','exacta','trifecta'));

ALTER TABLE racing_standard_sales
  ADD COLUMN IF NOT EXISTS trifecta_enabled BOOLEAN NOT NULL DEFAULT FALSE AFTER exacta_enabled;
