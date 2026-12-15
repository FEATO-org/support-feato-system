-- 三連単の段階移行後、全writer停止・計画承認下で実施する。
-- 旧券と発売時の価格は変更しない。ワイドは既定OFF・採用承認待ち。
ALTER TABLE racing_tickets
  MODIFY COLUMN ticket_kind VARCHAR(12) CHARACTER SET ascii COLLATE ascii_bin NOT NULL CHECK (ticket_kind IN ('win','place','quinella','exacta','trifecta','wide'));

ALTER TABLE racing_standard_sales
  ADD COLUMN IF NOT EXISTS wide_enabled BOOLEAN NOT NULL DEFAULT FALSE AFTER trifecta_enabled;
