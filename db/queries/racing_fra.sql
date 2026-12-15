-- name: FRASettledRaces :many
-- 無購入でも成立競走は1走。保存入力から区分だけを取り、戦績用の生成履歴は参照しない。
SELECT id, scheduled_us, settled_us, state,
       CASE WHEN id=CONVERT(CONCAT(week_start,'/',LPAD(slot,2,'0')) USING ascii) COLLATE ascii_bin
         AND ((state='Settled' AND result IS NOT NULL AND result_id=CONCAT('result:',id))
           OR (state='Refunded' AND result IS NULL AND result_id=CONCAT('cancel:',id)))
         THEN 1 ELSE 0 END AS proven,
       CAST(COALESCE(JSON_UNQUOTE(JSON_EXTRACT(frozen,'$.Input.Race.Division')), '0') AS SIGNED) AS division
FROM racing_finance_races
WHERE scheduled_us>=? AND scheduled_us<? AND pre_activation_skip=0 AND state IN ('Settled','Refunded')
ORDER BY scheduled_us,id;

-- name: FRAStandardTotals :many
-- 競走PKと券だけを結合。精算結果を持つ最終券を買い目単位で検査し、金額は整数文字列で渡す。
SELECT t.race_id, t.ticket_kind, COUNT(*) AS tickets,
       COUNT(DISTINCT CONCAT(t.discord_id,':',t.selection_key)) AS selections,
       CAST(SUM(t.stake) AS CHAR) AS stake_sum, CAST(SUM(t.payout) AS CHAR) AS payout_sum,
       COUNT(CASE WHEN t.result_id=r.result_id AND
          ((r.state='Settled' AND ((t.ticket_state='lost' AND t.payout=0) OR (t.ticket_state='won' AND t.payout>0)))
            OR (r.state='Refunded' AND t.ticket_state='refunded' AND t.payout=t.stake))
          THEN 1 END) AS matched
FROM racing_finance_races r JOIN racing_tickets t ON t.race_id=r.id
WHERE r.scheduled_us>=? AND r.scheduled_us<? AND r.pre_activation_skip=0 AND r.state IN ('Settled','Refunded')
 AND t.ticket_state IN ('won','lost','refunded')
GROUP BY t.race_id,t.ticket_kind;

-- name: FRAPublicWeeks :many
-- 人数確認にだけ通常券・WIN5を合わせる。購入者IDも人数も返さない。
WITH buyers AS (
 SELECT r.week_start, t.discord_id
 FROM racing_finance_races r JOIN racing_tickets t ON t.race_id=r.id
 WHERE r.scheduled_us>=? AND r.scheduled_us<? AND r.state='Settled' AND r.pre_activation_skip=0
   AND t.ticket_state IN ('won','lost')
 UNION ALL
 SELECT e.week_start, w.discord_id
 FROM racing_win5_events e JOIN racing_win5_tickets w ON w.event_id=e.event_id
 WHERE e.final_us>=? AND e.final_us<? AND e.event_state='Settled' AND w.ticket_state IN ('won','lost')
), eligible AS (
 SELECT b.week_start FROM buyers b GROUP BY b.week_start HAVING COUNT(DISTINCT b.discord_id)>=CAST(sqlc.arg(min_buyers) AS SIGNED)
)
SELECT k.operation_key,k.created_us
FROM eligible b JOIN fgb_receipts k ON k.operation_key=CONVERT(CONCAT('weekly:',b.week_start) USING ascii) COLLATE ascii_bin
JOIN racing_finance_races r ON r.week_start=b.week_start
LEFT JOIN racing_win5_events e ON e.week_start=b.week_start
WHERE k.fingerprint=? AND r.state IN ('Settled','Refunded') AND r.settled_us>0 AND r.scheduled_us<=k.created_us AND r.settled_us<=k.created_us
  AND (e.event_id IS NULL OR (e.event_state IN ('Settled','Refunded') AND e.final_us<=k.created_us AND e.settled_us<=k.created_us))
GROUP BY k.operation_key,k.created_us HAVING COUNT(*)=14;
