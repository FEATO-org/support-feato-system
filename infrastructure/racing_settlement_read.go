package infrastructure

import (
	"database/sql"

	"github.com/FEATO-org/support-feato-system/usecase"
)

// SettlementTickets retrieves every history row in one query, including its
// terminal journal entry. Keeping the historical rows lets the projection
// reject a terminal ledger entry attached to a cancelled or replaced ticket.
func (t *racingFinanceTx) SettlementTickets(raceID string) ([]usecase.RacingSettlementTicket, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT t.id,t.race_id,t.discord_id,t.horse_id,t.odds_tenths,t.stake,t.payout,t.ticket_state,t.result_id,t.created_us,
		COALESCE(l.entries,0),COALESCE(l.account,''),COALESCE(l.kind,''),COALESCE(l.result_id,''),COALESCE(l.available,0),COALESCE(l.held,0),COALESCE(l.debt,0)
		FROM racing_tickets t LEFT JOIN (
			SELECT l.reference_id,COUNT(*) entries,MAX(l.discord_id) account,MAX(l.kind) kind,MAX(l.reason) result_id,
			MAX(l.available_delta) available,MAX(l.held_delta) held,MAX(l.debt_delta) debt
			FROM fgb_ledger l JOIN racing_tickets rt ON l.reference_id=CAST(rt.id AS CHAR CHARACTER SET ascii) COLLATE ascii_bin
			WHERE rt.race_id=? AND l.kind IN ('payout','loss','refund') GROUP BY l.reference_id
		) l ON l.reference_id=CAST(t.id AS CHAR CHARACTER SET ascii) COLLATE ascii_bin WHERE t.race_id=? ORDER BY t.id`, raceID, raceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []usecase.RacingSettlementTicket
	for rows.Next() {
		var row usecase.RacingSettlementTicket
		var resultID sql.NullString
		var created int64
		ticket, ledger := &row.Ticket, &row.Ledger
		if err := rows.Scan(&ticket.ID, &ticket.RaceID, &ticket.User, &ticket.HorseID, &ticket.OddsTenths,
			&ticket.Stake, &ticket.Payout, &ticket.Status, &resultID, &created,
			&ledger.Count, &ledger.User, &ledger.Kind, &ledger.ResultID, &ledger.Delta.Available, &ledger.Delta.Held, &ledger.Delta.Debt); err != nil {
			return nil, err
		}
		ticket.ResultID, ticket.Created = resultID.String, financeTime(created)
		out = append(out, row)
	}
	return out, rows.Err()
}
