package infrastructure

import (
	"strings"

	"github.com/FEATO-org/support-feato-system/usecase"
)

// SettlementTickets retrieves every history row in one query, including its
// terminal journal entry. Keeping the historical rows lets the projection
// reject a terminal ledger entry attached to a cancelled or replaced ticket.
func (t *racingFinanceTx) SettlementTickets(raceID string) ([]usecase.RacingSettlementTicket, error) {
	ticketColumns := "t." + strings.ReplaceAll(financeTicketColumns, ",", ",t.")
	rows, err := t.tx.QueryContext(t.ctx, `SELECT `+ticketColumns+`,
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
		ledger := &row.Ledger
		var err error
		row.Ticket, err = scanFinanceTicket(rows, &ledger.Count, &ledger.User, &ledger.Kind, &ledger.ResultID,
			&ledger.Delta.Available, &ledger.Delta.Held, &ledger.Delta.Debt)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}
