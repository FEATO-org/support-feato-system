-- name: WeeklyBonusLines :many
-- 14枠を親にして無投票・短縮初週も検査。settled_us や購入日は帰属に用いない。
SELECT r.id AS race_id, r.slot, r.state, r.pre_activation_skip, r.result_id AS outcome,
       t.id AS ticket_id, t.discord_id, t.ticket_state, t.result_id, t.stake, t.odds_tenths, t.payout,
       l.kind, l.discord_id AS account, l.reason, l.available_delta, l.held_delta, l.debt_delta
FROM racing_finance_races r
LEFT JOIN racing_tickets t ON t.race_id = r.id AND t.ticket_state NOT IN ('cancelled','replaced')
LEFT JOIN fgb_ledger l ON l.reference_id = CAST(t.id AS CHAR CHARACTER SET ascii) COLLATE ascii_bin
    AND l.kind IN ('payout','loss','refund')
WHERE r.week_start = CAST(sqlc.arg(week_key) AS CHAR)
ORDER BY r.slot, t.id;

-- name: WeeklyBonusReceipts :many
SELECT operation_key, fingerprint, response, created_us FROM fgb_receipts
WHERE operation_key LIKE 'weekly:%' ORDER BY operation_key;

-- name: WeeklyBonusJournal :many
SELECT id, discord_id, kind, reference_id, reason, actor, available_delta, held_delta, debt_delta, created_us
FROM fgb_ledger WHERE kind IN ('weekly_bonus','repayment') ORDER BY id;

-- name: WeeklyBonusAuthorizations :many
SELECT a.interaction_id, a.guild_id, a.actor_id, a.after_state, a.created_us
FROM racing_management_audit a WHERE a.operation = 'weekly_bonus' LIMIT 2;
