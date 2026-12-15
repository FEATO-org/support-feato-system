-- name: Win5NewEvent :exec
INSERT INTO racing_win5_events(event_id,week_start,guild_id,contract,contract_sha,opened_us,cutoff_us,final_us,notify_dm,event_state)
VALUES (?,CAST(sqlc.arg(week_key) AS CHAR),?,?,?,?,?,?,?,'Open');

-- name: Win5NewLeg :exec
INSERT INTO racing_win5_legs(event_id,ordinal,race_id) VALUES (?,?,?);

-- name: Win5Event :one
SELECT event_id,CAST(week_start AS CHAR) AS week_key,guild_id,contract,contract_sha,opened_us,cutoff_us,
       final_us,notify_dm,event_state,result_id,settled_us
FROM racing_win5_events WHERE event_id=?;

-- name: Win5Legs :many
SELECT * FROM racing_win5_legs WHERE event_id=? ORDER BY ordinal;

-- name: Win5FinishLeg :execrows
UPDATE racing_win5_legs SET result_id=?,result_sha=?,winner_id=?
WHERE event_id=? AND ordinal=? AND race_id=? AND result_id IS NULL;

-- name: Win5Progress :execrows
UPDATE racing_win5_events SET event_state=?,result_id=?,settled_us=?
WHERE event_id=? AND result_id IS NULL AND event_state=sqlc.arg(previous_state);

-- name: Win5NewTicket :execlastid
INSERT INTO racing_win5_tickets(purchase_id,event_id,discord_id,selection,price_version,rule_version,odds_tenths,stake,ticket_state,active,created_us)
VALUES (?,?,?,?,?,?,?,?,'open',1,?);

-- name: Win5FinishTicket :execrows
UPDATE racing_win5_tickets SET ticket_state=?,active=NULL,result_id=?,payout=? WHERE id=? AND event_id=? AND active=1;

-- name: Win5Tickets :many
SELECT * FROM racing_win5_tickets
WHERE event_id=? AND (sqlc.arg(owner_id)='' OR discord_id=sqlc.arg(owner_id)) ORDER BY id;

-- name: Win5Find :many
SELECT event_id FROM racing_win5_events
WHERE final_us>=? AND final_us<? AND (sqlc.arg(include_open)=1 OR event_state IN ('Settled','Refunded'))
ORDER BY final_us;

-- name: Win5Latest :one
SELECT event_id FROM racing_win5_events WHERE guild_id=? ORDER BY final_us DESC LIMIT 1;

-- name: Win5Guild :one
SELECT guild_id FROM racing_settings WHERE id=1;

-- name: Win5Pending :one
SELECT EXISTS(SELECT 1 FROM racing_win5_events WHERE event_id=? AND result_id IS NULL) AS pending;

-- name: Win5Journal :many
SELECT t.id AS ticket_id,k.response,k.created_us AS purchased_us,l.id,l.discord_id,l.kind,l.reason,l.available_delta,l.held_delta,l.debt_delta,l.created_us
FROM racing_win5_tickets t
JOIN fgb_receipts k ON k.operation_key=CONVERT(CONCAT('interaction:',t.purchase_id) USING ascii) COLLATE ascii_bin
JOIN fgb_ledger l ON l.reference_id=CONVERT(CONCAT('win5:',t.id) USING ascii) COLLATE ascii_bin
WHERE t.event_id=? AND (sqlc.arg(owner_id)='' OR t.discord_id=sqlc.arg(owner_id))
ORDER BY t.id,l.id;

-- name: Win5InvalidHolds :one
-- 開催全体だけでなく、対象者の通常券を含めた現在の拘束・台帳終端を照合する。
SELECT EXISTS (
  SELECT 1 FROM fgb_accounts a
  LEFT JOIN fgb_ledger l ON l.id=(SELECT x.id FROM fgb_ledger x WHERE x.discord_id=a.discord_id ORDER BY id DESC LIMIT 1)
  WHERE (sqlc.arg(owner_id)='' OR a.discord_id=sqlc.arg(owner_id)) AND
   (l.id IS NULL OR a.available<>l.available_after OR a.held<>l.held_after OR a.debt<>l.debt_after OR
    a.held<>(SELECT COALESCE(SUM(s.stake),0) FROM racing_tickets s WHERE s.discord_id=a.discord_id AND s.active=1)
           +(SELECT COALESCE(SUM(w.stake),0) FROM racing_win5_tickets w WHERE w.discord_id=a.discord_id AND w.active=1))
) AS invalid;

-- name: Win5PublicLegs :many
-- 既存DMと同じ公開完了証明。通知対象外は「結果ジョブなし＋確定前から通知OFF」に限る。
SELECT w.ordinal FROM racing_win5_legs w JOIN racing_win5_events e ON e.event_id=w.event_id
JOIN racing_finance_races r ON r.id=w.race_id AND r.result_id=w.result_id
JOIN racing_settings s ON s.id=1 AND s.guild_id=e.guild_id
WHERE e.event_id=? AND r.result_ready_us>0 AND
(EXISTS(SELECT 1 FROM racing_delivery_jobs j WHERE j.kind='result' AND j.subject=w.race_id AND j.published_us>0)
 OR (s.notifications=0 AND s.updated_us<=r.result_ready_us AND NOT EXISTS
 (SELECT 1 FROM racing_delivery_jobs j WHERE j.kind='result' AND j.subject=w.race_id)));

-- name: Win5DMRecipients :many
-- 開催ごとの通知許可・導入先・本人の有効化・運用許可が揃った場合のみ。
-- 送信直前の再確認では既存ジョブに限定して同じ条件を読み直す。
SELECT e.event_id, t.discord_id
FROM racing_win5_events e
JOIN racing_win5_tickets t ON t.event_id=e.event_id AND t.result_id=e.result_id
JOIN racing_settings s ON s.id=1 AND s.guild_id=e.guild_id
JOIN racing_dm_settings p ON p.discord_id=t.discord_id AND p.enabled=1
JOIN fgb_accounts a ON a.discord_id=p.discord_id AND a.joined=1 AND p.enabled_since_us>=a.joined_us
JOIN racing_dm_control c ON c.id=1 AND c.enabled=1
LEFT JOIN racing_dm_delivery_jobs d ON d.race_id=e.event_id AND d.discord_id=t.discord_id
WHERE e.guild_id=? AND e.notify_dm=1 AND e.event_state IN ('Settled','Refunded')
  AND t.ticket_state IN ('won','lost','refunded')
  AND p.enabled_since_us>0 AND p.enabled_since_us<=e.settled_us AND c.updated_us<=e.settled_us
  AND ((sqlc.arg(requested_id)='' AND d.race_id IS NULL) OR (e.event_id=sqlc.arg(requested_id) AND t.discord_id=sqlc.arg(owner_id)))
  AND (SELECT COUNT(*) FROM racing_win5_legs l WHERE l.event_id=e.event_id)=5
  AND NOT EXISTS(
    SELECT 1 FROM racing_win5_legs w
    LEFT JOIN racing_finance_races r ON r.id=w.race_id AND r.result_id=w.result_id
    WHERE w.event_id=e.event_id AND w.result_id IS NOT NULL AND
     (r.id IS NULL OR r.result_ready_us<=0 OR NOT (
      EXISTS(SELECT 1 FROM racing_delivery_jobs j WHERE j.kind='result' AND j.subject=w.race_id AND j.published_us>0)
      OR (s.notifications=0 AND s.updated_us<=r.result_ready_us AND NOT EXISTS
       (SELECT 1 FROM racing_delivery_jobs j WHERE j.kind='result' AND j.subject=w.race_id)))))
ORDER BY e.event_id,t.id LIMIT 100;

-- name: Win5QueueDM :exec
INSERT IGNORE INTO racing_dm_delivery_jobs(race_id,discord_id,status,created_us,updated_us)
VALUES (?,?,'pending',?,?);
