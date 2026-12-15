package infrastructure

import (
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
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
		ON t.discord_id=a.discord_id LEFT JOIN
		(SELECT discord_id,SUM(stake) held FROM racing_win5_tickets WHERE active=1 GROUP BY discord_id) w
		ON w.discord_id=a.discord_id WHERE a.held<>COALESCE(t.held,0)+COALESCE(w.held,0)`).Scan(&report.HeldMismatches)
	if err != nil {
		return report, err
	}
	if err := t.tx.QueryRowContext(t.ctx, "SELECT (SELECT COUNT(*) FROM racing_tickets WHERE active=1)+(SELECT COUNT(*) FROM racing_win5_tickets WHERE active=1)").Scan(&report.OpenTickets); err != nil {
		return report, err
	}
	// 券IDは台帳の reference_id と同じ ascii_bin の十進文字列で照合する。
	// 接続既定の照合順序に依存せず、先頭ゼロ付きの別参照を数値として同一視しない。
	err = t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM racing_tickets t JOIN racing_finance_races r ON r.id=t.race_id
		LEFT JOIN (SELECT reference_id,COUNT(*) count_entries,MAX(kind) kind,MAX(reason) result_id,
		MAX(discord_id) account,MAX(available_delta) available,MAX(held_delta) held,MAX(debt_delta) debt
		FROM fgb_ledger WHERE kind IN ('payout','loss','refund') GROUP BY reference_id) l
		ON l.reference_id=CAST(t.id AS CHAR CHARACTER SET ascii) COLLATE ascii_bin
		WHERE (t.ticket_state IN ('open','replaced','cancelled') AND (l.count_entries IS NOT NULL OR t.result_id IS NOT NULL OR t.payout<>0))
		OR (t.ticket_state='open' AND r.state IN ('Settled','Refunded'))
		OR (t.ticket_state IN ('won','lost','refunded') AND (COALESCE(l.count_entries,0)<>1 OR t.result_id IS NULL OR r.result_id IS NULL
		OR t.result_id<>r.result_id OR t.result_id<>l.result_id OR t.discord_id<>l.account
		OR l.available<>t.payout OR l.held<>-t.stake OR l.debt<>0
		OR (t.ticket_state='won' AND (l.kind<>'payout' OR r.state<>'Settled' OR r.result IS NULL OR t.payout<>((t.stake*t.odds_tenths) DIV 10)))
		OR (t.ticket_state='lost' AND (l.kind<>'loss' OR r.state<>'Settled' OR r.result IS NULL OR t.payout<>0))
		OR (t.ticket_state='refunded' AND (l.kind<>'refund' OR r.state<>'Refunded' OR t.payout<>t.stake))))`).Scan(&report.SettlementMismatches)
	if err != nil {
		return report, err
	}
	// Validate every persisted selection and its saved price against the frozen
	// contract. The same rule determines the outcome at settlement and audit.
	columns := "t." + strings.ReplaceAll(financeTicketColumns, ",", ",t.")
	rows, err := t.tx.QueryContext(t.ctx, "SELECT "+columns+`,r.frozen,r.result,r.result_id,r.state
		FROM racing_tickets t JOIN racing_finance_races r ON r.id=t.race_id ORDER BY t.race_id,t.id`)
	if err != nil {
		return report, err
	}
	var previous string
	var race usecase.FinanceRace
	var validRace bool
	var finish []int
	var singleWins map[string]bool
	type ownerTotal struct {
		stake int64
		count int
	}
	var totalsByOwner map[string]ownerTotal
	for rows.Next() {
		var frozen, result []byte
		var resultID sql.NullString
		var state usecase.FinanceRaceState
		ticket, scanErr := scanFinanceTicket(rows, &frozen, &result, &resultID, &state)
		if scanErr != nil {
			rows.Close()
			return report, scanErr
		}
		if ticket.RaceID != previous {
			previous = ticket.RaceID
			race = usecase.FinanceRace{ID: previous, State: state, ResultID: resultID.String}
			var snapshot financeFrozen
			if err := json.Unmarshal(frozen, &snapshot); err != nil {
				rows.Close()
				return report, err
			}
			race.Input, race.Odds = snapshot.Input, snapshot.Odds
			if len(result) > 0 {
				if err := json.Unmarshal(result, &race.Result); err != nil {
					rows.Close()
					return report, err
				}
			}
			validRace = usecase.ValidateFinanceOdds(race) == nil
			finish, singleWins = nil, nil
			totalsByOwner = make(map[string]ownerTotal)
			if validRace && (race.Odds.Standard == nil || !race.Odds.Standard.Multi) {
				singleWins = make(map[string]bool)
			}
			if race.State == usecase.Cancelled || race.State == usecase.Refunded {
				validRace = validRace && race.Result == nil && race.ResultID == "cancel:"+race.ID
			}
			if race.State == usecase.Settled {
				finish, err = usecase.FinanceFinishOrder(race)
				validRace = validRace && err == nil
			}
		}
		rule, ruleErr := usecase.ValidateFinanceTicket(ticket, race)
		if !validRace || ruleErr != nil {
			report.SettlementMismatches++
			continue
		}
		if ticket.Status == usecase.TicketOpen || ticket.Status == usecase.TicketWon ||
			ticket.Status == usecase.TicketLost || ticket.Status == usecase.TicketRefunded {
			limit := usecase.FinancePurchaseLimit(race)
			total := totalsByOwner[ticket.User]
			if limit < 10 || ticket.Stake > limit || total.stake > limit-ticket.Stake || total.count >= int(limit/10) {
				report.SettlementMismatches++
			} else {
				total.stake += ticket.Stake
				total.count++
				totalsByOwner[ticket.User] = total
			}
		}
		if singleWins != nil && ticket.Kind == racing.TicketWin &&
			ticket.Status != usecase.TicketCancelled && ticket.Status != usecase.TicketReplaced {
			if singleWins[ticket.User] {
				report.SettlementMismatches++
			}
			singleWins[ticket.User] = true
		}
		if ticket.Status == usecase.TicketWon || ticket.Status == usecase.TicketLost {
			if len(finish) == 0 || rule.Hit(ticket.Selection, finish) != (ticket.Status == usecase.TicketWon) {
				report.SettlementMismatches++
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return report, err
	}
	if err := rows.Close(); err != nil {
		return report, err
	}
	var reservationMismatches int64
	err = t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM racing_tickets t
		LEFT JOIN fgb_ledger reserve_entry ON reserve_entry.kind='reserve'
			AND reserve_entry.reference_id=CAST(t.id AS CHAR CHARACTER SET ascii) COLLATE ascii_bin
		LEFT JOIN fgb_ledger release_entry ON release_entry.kind='release'
			AND release_entry.reference_id=CAST(t.id AS CHAR CHARACTER SET ascii) COLLATE ascii_bin
		WHERE reserve_entry.id IS NULL OR reserve_entry.discord_id<>t.discord_id OR reserve_entry.available_delta<>-t.stake
		OR reserve_entry.held_delta<>t.stake OR reserve_entry.debt_delta<>0
		OR (t.ticket_state IN ('cancelled','replaced') AND (release_entry.id IS NULL OR release_entry.discord_id<>t.discord_id
		OR release_entry.available_delta<>t.stake OR release_entry.held_delta<>-t.stake OR release_entry.debt_delta<>0))
		OR (t.ticket_state NOT IN ('cancelled','replaced') AND release_entry.id IS NOT NULL)`).Scan(&reservationMismatches)
	if err != nil {
		return report, err
	}
	report.SettlementMismatches += reservationMismatches
	var orphaned int64
	err = t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM fgb_ledger l LEFT JOIN racing_tickets t
		ON l.reference_id=CAST(t.id AS CHAR CHARACTER SET ascii) COLLATE ascii_bin
		LEFT JOIN racing_win5_tickets w ON l.reference_id=CONVERT(CONCAT('win5:',w.id) USING ascii) COLLATE ascii_bin
		WHERE l.kind IN ('reserve','release','payout','loss','refund') AND t.id IS NULL AND w.id IS NULL`).Scan(&orphaned)
	report.SettlementMismatches += orphaned
	if err != nil {
		return report, err
	}
	if err := t.win5Walk(usecase.RacingPeriod{}, true, func(week string) error { return usecase.AuditWin5(t, week) }); err != nil {
		if err != usecase.ErrFinanceInvariant {
			return report, err
		}
		report.SettlementMismatches++
	}
	if err := t.auditWeeklyBonuses(); err != nil {
		if err != usecase.ErrFinanceInvariant {
			return report, err
		}
		report.SettlementMismatches++
	}
	return report, nil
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

// ValidateSettlementLedger checks current balances, reserved stakes and
// ticket-linked entries for this race in the settlement transaction. Audit
// separately checks complete account histories and global orphan references.
func (t *racingFinanceTx) ValidateSettlementLedger(raceID string) error {
	var inconsistent bool
	err := t.tx.QueryRowContext(t.ctx, `SELECT EXISTS (
		SELECT 1 FROM (SELECT DISTINCT discord_id FROM racing_tickets WHERE race_id=?) owners
		JOIN fgb_accounts a ON a.discord_id=owners.discord_id
		LEFT JOIN fgb_ledger l ON l.id=(SELECT last_entry.id FROM fgb_ledger last_entry
			WHERE last_entry.discord_id=owners.discord_id ORDER BY last_entry.id DESC LIMIT 1)
		WHERE l.id IS NULL OR l.available_after<>a.available OR l.held_after<>a.held OR l.debt_after<>a.debt
			OR a.held<>(SELECT COALESCE(SUM(b.stake),0) FROM racing_tickets b WHERE b.discord_id=owners.discord_id AND b.active=1)
				+(SELECT COALESCE(SUM(w.stake),0) FROM racing_win5_tickets w WHERE w.discord_id=owners.discord_id AND w.active=1)
	) OR EXISTS (
		SELECT 1 FROM racing_tickets t
		LEFT JOIN fgb_ledger l ON l.kind='reserve' AND l.reference_id=CAST(t.id AS CHAR CHARACTER SET ascii) COLLATE ascii_bin
		LEFT JOIN fgb_ledger rel ON rel.kind='release' AND rel.reference_id=CAST(t.id AS CHAR CHARACTER SET ascii) COLLATE ascii_bin
		WHERE t.race_id=? AND (
			t.ticket_state NOT IN ('open','cancelled','replaced') OR t.result_id IS NOT NULL OR t.payout<>0
			OR l.id IS NULL OR l.discord_id<>t.discord_id OR l.available_delta<>-t.stake OR l.held_delta<>t.stake OR l.debt_delta<>0
			OR (t.ticket_state='open' AND rel.id IS NOT NULL)
			OR (t.ticket_state IN ('cancelled','replaced') AND (rel.id IS NULL OR rel.discord_id<>t.discord_id
				OR rel.available_delta<>t.stake OR rel.held_delta<>-t.stake OR rel.debt_delta<>0))
			OR EXISTS (SELECT 1 FROM fgb_ledger other
				WHERE other.reference_id=CAST(t.id AS CHAR CHARACTER SET ascii) COLLATE ascii_bin
				AND other.kind IN ('payout','loss','refund')))
	)`, raceID, raceID).Scan(&inconsistent)
	if err != nil {
		return err
	}
	if inconsistent {
		return usecase.ErrFinanceInvariant
	}
	return nil
}
