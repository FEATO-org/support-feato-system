-- ワイドの段階移行まで完了後、全writer停止・計画承認下で実施する。
-- 旧券・既存の発売設定を引き継ぎ、三連複だけを既定OFFで追加する。
ALTER TABLE racing_tickets
  MODIFY COLUMN ticket_kind VARCHAR(12) CHARACTER SET ascii COLLATE ascii_bin NOT NULL CHECK (ticket_kind IN ('win','place','quinella','exacta','trifecta','wide','trio'));

ALTER TABLE racing_standard_sales
  ADD COLUMN IF NOT EXISTS trio_enabled BOOLEAN NOT NULL DEFAULT FALSE AFTER wide_enabled;
