package infrastructure

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

type RacingReadRepository struct {
	db    *sql.DB
	clock func(context.Context, *sql.Tx) (time.Time, error)
}

func NewRacingReadRepository(db *sql.DB) *RacingReadRepository {
	return &RacingReadRepository{db: db, clock: financeDatabaseTime}
}

func (r *RacingReadRepository) View(ctx context.Context, work func(usecase.RacingReadSnapshot) error) error {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now, err := r.clock(ctx, tx)
	if err != nil {
		return err
	}
	if err := work(&racingFinanceTx{tx: tx, ctx: ctx, now: now, readOnly: true}); err != nil {
		return err
	}
	return tx.Commit()
}

func (t *racingFinanceTx) SaveRankingConsent(user, alias string) error {
	// Delete only this owner's consent. A competing alias is a conflict, and a
	// failed insert rolls the original consent back with the transaction.
	if _, err := t.tx.ExecContext(t.ctx, "DELETE FROM fgb_ranking_consents WHERE discord_id=?", user); err != nil {
		return err
	}
	if alias == "" {
		return nil
	}
	_, err := t.tx.ExecContext(t.ctx, "INSERT INTO fgb_ranking_consents (discord_id,alias,granted_us) VALUES (?,?,?)",
		user, alias, financeMicros(t.now))
	if duplicateKey(err) {
		return usecase.ErrFinanceConflict
	}
	return err
}

func (t *racingFinanceTx) RankingConsents() (map[string]string, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT c.discord_id,c.alias FROM fgb_ranking_consents c
		JOIN fgb_accounts a ON a.discord_id=c.discord_id WHERE a.joined=1 AND c.granted_us>=a.joined_us`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var id, alias string
		if err := rows.Scan(&id, &alias); err != nil {
			return nil, err
		}
		out[id] = alias
	}
	return out, rows.Err()
}

func financeRange(column string, p usecase.RacingPeriod) (string, []any) {
	var conditions []string
	var args []any
	if !p.From.IsZero() {
		conditions = append(conditions, column+">=?")
		args = append(args, financeMicros(p.From))
	}
	if !p.To.IsZero() {
		conditions = append(conditions, column+"<?")
		args = append(args, financeMicros(p.To))
	}
	if len(conditions) == 0 {
		return "", nil
	}
	return " AND " + strings.Join(conditions, " AND "), args
}

// decodeRacingReadEvidence distinguishes omitted legacy fields from valid
// zeroes (debut, front runner). This projection is never saved or replayed.
// The write/settlement path keeps its original decoder.
func decodeRacingReadEvidence(r *usecase.FinanceRace, frozen, result []byte) error {
	if len(frozen) != 0 {
		var saved struct {
			financeFrozen
			Conditions []struct {
				usecase.FinanceCondition
				PreviousStart *time.Time
			}
		}
		if err := json.Unmarshal(frozen, &saved); err != nil {
			return err
		}
		r.MasterVersion, r.Input, r.Odds = saved.MasterVersion, saved.Input, saved.Odds
		for _, c := range saved.Conditions {
			row := c.FinanceCondition
			row.PreviousStartUnknown = c.PreviousStart == nil
			if c.PreviousStart != nil {
				row.PreviousStart = *c.PreviousStart
			}
			r.Conditions = append(r.Conditions, row)
		}
	}
	if len(result) == 0 {
		return nil
	}
	var saved *struct {
		racing.EngineResult
		Phases []struct {
			Name   string
			Horses []struct {
				racing.EngineHorseState
				Style *int
			}
		}
	}
	if err := json.Unmarshal(result, &saved); err != nil || saved == nil {
		return err
	}
	r.Result = &saved.EngineResult
	for _, phase := range saved.Phases {
		p := racing.EnginePhase{Name: phase.Name, Horses: make([]racing.EngineHorseState, len(phase.Horses))}
		for i, h := range phase.Horses {
			p.Horses[i] = h.EngineHorseState
			p.Horses[i].Style = -1
			if h.Style != nil {
				p.Horses[i].Style = *h.Style
			}
		}
		r.Result.Phases = append(r.Result.Phases, p)
	}
	return nil
}

func (t *racingFinanceTx) WalkRaces(p usecase.RacingPeriod, visit func(usecase.FinanceRace) error) error {
	where, args := financeRange("scheduled_us", p)
	rows, err := t.tx.QueryContext(t.ctx, "SELECT "+financeRaceColumns+
		" FROM racing_finance_races WHERE 1=1"+where+" ORDER BY scheduled_us,id", args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		race, err := t.scanFinanceRace(rows)
		if err != nil {
			return err
		}
		if err := visit(race); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (t *racingFinanceTx) TicketPage(user string, before int64, limit int) ([]usecase.FinanceTicket, error) {
	query := "SELECT " + financeTicketColumns + " FROM racing_tickets WHERE discord_id=?"
	args := []any{user}
	if before != 0 {
		query += " AND id<?"
		args = append(args, before)
	}
	rows, err := t.tx.QueryContext(t.ctx, query+" ORDER BY id DESC LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []usecase.FinanceTicket
	for rows.Next() {
		row, err := scanFinanceTicket(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (t *racingFinanceTx) WalkSettledTickets(p usecase.RacingPeriod, user string, visit func(usecase.FinanceTicket) error) error {
	where, args := financeRange("scheduled_us", p)
	query := "SELECT " + financeTicketColumns + ` FROM racing_tickets
		WHERE ticket_state IN ('won','lost') AND race_id IN
		(SELECT id FROM racing_finance_races WHERE state='Settled'` + where + ")"
	if user != "" {
		query += " AND discord_id=?"
		args = append(args, user)
	}
	rows, err := t.tx.QueryContext(t.ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		row, err := scanFinanceTicket(rows)
		if err != nil {
			return err
		}
		if err := visit(row); err != nil {
			return err
		}
	}
	return rows.Err()
}

const racingLedgerReadColumns = "id,discord_id,kind,reference_id,available_delta,held_delta,debt_delta,available_after,held_after,debt_after,created_us"

func scanRacingLedger(rows financeScanner) (usecase.RacingLedgerRow, error) {
	var out usecase.RacingLedgerRow
	var at int64
	err := rows.Scan(&out.ID, &out.User, &out.Kind, &out.Reference, &out.Delta.Available, &out.Delta.Held, &out.Delta.Debt,
		&out.After.Available, &out.After.Held, &out.After.Debt, &at)
	out.At = financeTime(at)
	return out, err
}

func (t *racingFinanceTx) LedgerPage(user string, before int64, limit int) ([]usecase.RacingLedgerRow, error) {
	query := "SELECT " + racingLedgerReadColumns + " FROM fgb_ledger WHERE discord_id=?"
	args := []any{user}
	if before != 0 {
		query += " AND id<?"
		args = append(args, before)
	}
	rows, err := t.tx.QueryContext(t.ctx, query+" ORDER BY id DESC LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []usecase.RacingLedgerRow
	for rows.Next() {
		row, err := scanRacingLedger(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (t *racingFinanceTx) WalkLedger(p usecase.RacingPeriod, user string, visit func(usecase.RacingLedgerRow) error) error {
	where, args := financeRange("created_us", p)
	if user != "" {
		where += " AND discord_id=?"
		args = append(args, user)
	}
	rows, err := t.tx.QueryContext(t.ctx, "SELECT "+racingLedgerReadColumns+" FROM fgb_ledger WHERE 1=1"+where+" ORDER BY created_us,id", args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		row, err := scanRacingLedger(rows)
		if err != nil {
			return err
		}
		if err := visit(row); err != nil {
			return err
		}
	}
	return rows.Err()
}

// MasterForWeek resolves the master associated with the saved schedule.
func (t *racingFinanceTx) MasterForWeek(week string) (racing.Master, error) {
	var raw string
	err := t.tx.QueryRowContext(t.ctx, `SELECT m.snapshot FROM racing_schedules s JOIN racing_master m ON m.id=s.master_id WHERE s.week_start=?`, week).Scan(&raw)
	return decodeRacingMaster(raw, err)
}
