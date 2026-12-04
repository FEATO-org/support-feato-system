package infrastructure

import (
	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/usecase"
)

func (t *racingFinanceTx) Audit() (usecase.FinanceAudit, error) {
	var report usecase.FinanceAudit
	accounts, err := t.Accounts()
	if err != nil {
		return report, err
	}
	report.Accounts = int64(len(accounts))
	totals, invalid, count, err := t.financeJournal()
	if err != nil {
		return report, err
	}
	report.Entries = count
	for _, a := range accounts {
		if invalid[a.User] || totals[a.User] != a.Balance {
			report.BalanceMismatches++
		}
	}
	err = t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM fgb_accounts a LEFT JOIN
		(SELECT discord_id,SUM(stake) held FROM racing_tickets WHERE active=1 GROUP BY discord_id) t
		ON t.discord_id=a.discord_id WHERE a.held<>COALESCE(t.held,0)`).Scan(&report.HeldMismatches)
	if err != nil {
		return report, err
	}
	if err := t.tx.QueryRowContext(t.ctx, "SELECT COUNT(*) FROM racing_tickets WHERE active=1").Scan(&report.OpenTickets); err != nil {
		return report, err
	}
	err = t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM racing_tickets t JOIN racing_finance_races r ON r.id=t.race_id
		LEFT JOIN (SELECT reference_id,COUNT(*) count_entries,MAX(kind) kind,MAX(reason) result_id,
		MAX(discord_id) account,MAX(available_delta) available,MAX(held_delta) held,MAX(debt_delta) debt
		FROM fgb_ledger WHERE kind IN ('payout','loss','refund') GROUP BY reference_id) l ON l.reference_id=CAST(t.id AS CHAR)
		WHERE (t.ticket_state IN ('open','replaced','cancelled') AND (l.count_entries IS NOT NULL OR t.result_id IS NOT NULL OR t.payout<>0))
		OR (t.ticket_state='open' AND r.state IN ('Settled','Refunded'))
		OR (t.ticket_state IN ('won','lost','refunded') AND (COALESCE(l.count_entries,0)<>1 OR t.result_id IS NULL OR r.result_id IS NULL
		OR t.result_id<>r.result_id OR t.result_id<>l.result_id OR t.discord_id<>l.account
		OR l.available<>t.payout OR l.held<>-t.stake OR l.debt<>0
		OR (t.ticket_state='won' AND (l.kind<>'payout' OR r.state<>'Settled' OR r.result IS NULL OR t.horse_id<>CAST(JSON_EXTRACT(r.result,'$.Finish[0].HorseID') AS UNSIGNED) OR t.payout<>((t.stake*t.odds_tenths) DIV 10)))
		OR (t.ticket_state='lost' AND (l.kind<>'loss' OR r.state<>'Settled' OR r.result IS NULL OR t.horse_id=CAST(JSON_EXTRACT(r.result,'$.Finish[0].HorseID') AS UNSIGNED) OR t.payout<>0))
		OR (t.ticket_state='refunded' AND (l.kind<>'refund' OR r.state<>'Refunded' OR t.payout<>t.stake))))`).Scan(&report.SettlementMismatches)
	if err != nil {
		return report, err
	}
	var orphaned int64
	err = t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM fgb_ledger l LEFT JOIN racing_tickets t
		ON l.reference_id=CAST(t.id AS CHAR) WHERE l.kind IN ('payout','loss','refund') AND t.id IS NULL`).Scan(&orphaned)
	report.SettlementMismatches += orphaned
	return report, err
}

func (t *racingFinanceTx) financeJournal() (map[string]fgb.Balances, map[string]bool, int64, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT discord_id,available_delta,held_delta,debt_delta,
		available_before,held_before,debt_before,available_after,held_after,debt_after FROM fgb_ledger ORDER BY discord_id,id`)
	if err != nil {
		return nil, nil, 0, err
	}
	defer rows.Close()
	totals := make(map[string]fgb.Balances)
	invalid := make(map[string]bool)
	var count int64
	for rows.Next() {
		var user string
		var d fgb.Delta
		var before, after fgb.Balances
		if err := rows.Scan(&user, &d.Available, &d.Held, &d.Debt, &before.Available, &before.Held, &before.Debt,
			&after.Available, &after.Held, &after.Debt); err != nil {
			return nil, nil, 0, err
		}
		saved := totals[user]
		next, err := fgb.Apply(saved, d)
		if err != nil || saved != before || next != after {
			invalid[user] = true
		}
		totals[user] = next
		count++
	}
	return totals, invalid, count, rows.Err()
}
