package infrastructure

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

type RacingFinanceRepository struct {
	standardManifest []racing.StandardRelease
	db               *sql.DB
	clock            func(context.Context, *sql.Tx) (time.Time, error)
	fixtureUnmanaged bool
}

func NewRacingFinanceRepository(db *sql.DB) *RacingFinanceRepository {
	return &RacingFinanceRepository{db: db, clock: financeDatabaseTime}
}

func financeDatabaseTime(ctx context.Context, tx *sql.Tx) (time.Time, error) {
	return racingDatabaseTime(ctx, tx)
}

func racingDatabaseTime(ctx context.Context, tx interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (time.Time, error) {
	var micros int64
	err := tx.QueryRowContext(ctx, "SELECT TIMESTAMPDIFF(MICROSECOND,'1970-01-01 00:00:00',UTC_TIMESTAMP(6))").Scan(&micros)
	return financeTime(micros), err
}

func (r *RacingFinanceRepository) Transact(ctx context.Context, work func(usecase.RacingFinanceTx) error) error {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Refuse finance work while a staged ticket migration is incomplete.
	// MariaDB DDL commits independently, so table existence alone is not a
	// reliable indication that the backfill and unique-key switch finished.
	if err := ticketSchemaReady(ctx, tx); err != nil {
		return err
	}
	if err := lockRacingManagement(ctx, tx); err != nil {
		return err
	}
	// Share the master lock with weekly schedule publication. Acquire it before
	// reading the database clock so waiting requests cannot cross the cutoff
	// with a timestamp sampled before they obtained the lock.
	var id int
	if err := tx.QueryRowContext(ctx, "SELECT id FROM racing_master WHERE id=1 FOR UPDATE").Scan(&id); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	now, err := r.clock(ctx, tx)
	if err != nil {
		return err
	}
	t := &racingFinanceTx{tx: tx, ctx: ctx, now: now, fixtureUnmanaged: r.fixtureUnmanaged, standardManifest: r.standardManifest}
	if _, err := tx.ExecContext(ctx, "SAVEPOINT racing_work"); err != nil {
		return err
	}
	if err := work(t); err != nil {
		if !errors.Is(err, usecase.ErrFinanceInvariant) || r.fixtureUnmanaged {
			return err
		}
		// Save only the fault. Discard partial financial changes while keeping
		// the management lock until the stop is durable.
		if _, rollbackErr := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT racing_work"); rollbackErr != nil {
			return errors.Join(err, rollbackErr)
		}
		if latchErr := t.flagRacingFault(); latchErr != nil {
			return errors.Join(err, latchErr)
		}
		return errors.Join(err, tx.Commit())
	}
	return tx.Commit()
}

func ticketSchemaReady(ctx context.Context, tx *sql.Tx) error {
	var columns, horseNullable, newIndex, oldIndex, salesTable, profiles, bounds int
	err := tx.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='racing_tickets'
		 AND column_name IN ('ticket_kind','selection','selection_key','odds_version','rule_version') AND is_nullable='NO'),
		(SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='racing_tickets'
		 AND column_name='horse_id' AND is_nullable='YES'),
		(SELECT COUNT(*) FROM (SELECT index_name FROM information_schema.statistics WHERE table_schema=DATABASE()
		 AND table_name='racing_tickets' AND non_unique=0 GROUP BY index_name
		 HAVING GROUP_CONCAT(column_name ORDER BY seq_in_index SEPARATOR ',')='race_id,discord_id,ticket_kind,selection_key,active') ready_index),
		(SELECT COUNT(*) FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='racing_tickets'
		 AND index_name='uq_racing_ticket_active'),
		(SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='racing_standard_sales'
		 AND is_nullable='NO' AND (column_name IN ('profile_id','profile_digest')
		 OR (column_name IN ('trifecta_enabled','wide_enabled','trio_enabled') AND data_type='tinyint' AND column_default='0'))),
		(SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='racing_standard_profile_approvals'),
		(SELECT COUNT(*) FROM information_schema.check_constraints WHERE constraint_schema=DATABASE() AND table_name='racing_tickets'
		 AND ((constraint_name='ticket_kind' AND BINARY REPLACE(REPLACE(check_clause,CHAR(96),''),' ','')='ticket_kindin(''win'',''place'',''quinella'',''exacta'',''trifecta'',''wide'',''trio'')')
		 OR (constraint_name='stake' AND LOWER(REPLACE(REPLACE(check_clause,CHAR(96),''),' ',''))='stakebetween10and1000andstakemod10=0')
		 OR (constraint_name='odds_tenths' AND LOWER(REPLACE(REPLACE(check_clause,CHAR(96),''),' ',''))='odds_tenthsbetween10and10000')))`).Scan(&columns, &horseNullable, &newIndex, &oldIndex, &salesTable, &profiles, &bounds)
	if err != nil {
		return err
	}
	if columns != 5 || horseNullable != 1 || newIndex != 1 || oldIndex != 0 || salesTable != 5 || profiles != 1 || bounds != 3 {
		return fmt.Errorf("%w: racing ticket schema migration is incomplete", usecase.ErrFinanceState)
	}
	return nil
}

type racingFinanceTx struct {
	standardManifest []racing.StandardRelease
	tx               *sql.Tx
	ctx              context.Context
	now              time.Time
	fixtureUnmanaged bool
}

func (t *racingFinanceTx) Now() time.Time { return t.now }

// standardSalesRaw permits administrators to disable legacy flags after an
// upgrade even if their former profile has never been approved.
func (t *racingFinanceTx) standardSalesRaw() (racing.StandardSales, error) {
	var sales racing.StandardSales
	err := t.tx.QueryRowContext(t.ctx, `SELECT multi_win,place_enabled,quinella_enabled,exacta_enabled,trifecta_enabled,wide_enabled,trio_enabled,profile_id,profile_digest
		FROM racing_standard_sales WHERE id=1`).Scan(&sales.MultiWin, &sales.Place, &sales.Quinella, &sales.Exacta, &sales.Trifecta, &sales.Wide, &sales.Trio, &sales.Profile, &sales.ProfileDigest)
	if errors.Is(err, sql.ErrNoRows) {
		return sales, nil
	}
	return sales, err
}

// StandardSales is called while freezing a new race under the finance lock.
func (t *racingFinanceTx) StandardSales() (racing.StandardSales, error) {
	sales, err := t.standardSalesRaw()
	if err != nil {
		return racing.StandardSales{}, err
	}
	if sales.Profile == "" && sales.ProfileDigest == "" && !(sales.MultiWin || sales.Place || sales.Quinella || sales.Exacta || sales.Trifecta || sales.Wide || sales.Trio) {
		return racing.StandardSales{}, nil
	}
	if !sales.PermittedBy(t.standardRelease(sales.Profile)) {
		return racing.StandardSales{}, usecase.ErrFinanceState
	}
	var approved bool
	if err := t.tx.QueryRowContext(t.ctx, `SELECT EXISTS (
		SELECT 1 FROM racing_standard_profile_approvals p JOIN racing_settings s ON s.id=1 AND p.guild_id=s.guild_id
		WHERE p.profile_id=? AND p.profile_digest=?)`, sales.Profile, sales.ProfileDigest).Scan(&approved); err != nil {
		return racing.StandardSales{}, err
	}
	if !approved {
		return racing.StandardSales{}, usecase.ErrFinanceState
	}
	return sales, nil
}

func financeMicros(value time.Time) int64 {
	if value.IsZero() {
		return 0
	}
	return value.UnixMicro()
}

func financeTime(value int64) time.Time {
	if value == 0 {
		return time.Time{}
	}
	return time.UnixMicro(value).UTC()
}

func financeRowError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return usecase.ErrFinanceMissing
	}
	return err
}

type financeScanner interface{ Scan(...any) error }

func (t *racingFinanceTx) Master() (racing.Master, error) {
	var raw string
	err := t.tx.QueryRowContext(t.ctx, "SELECT snapshot FROM racing_master WHERE id=1").Scan(&raw)
	return decodeRacingMaster(raw, err)
}

func (t *racingFinanceTx) Schedule(week string) (racing.Schedule, error) {
	var out racing.Schedule
	var raw []byte
	err := t.tx.QueryRowContext(t.ctx, "SELECT snapshot FROM racing_schedules WHERE week_start=?", week).Scan(&raw)
	if err != nil {
		return out, financeRowError(err)
	}
	return out, json.Unmarshal(raw, &out)
}

const financeAccountColumns = "discord_id,available,held,debt,opened_us,joined_us,last_purchase_us,joined,consent_version,desired_role,consecutive_weeks,maximum_weeks,total_weeks,granted_count,escaped_count,last_settlement_week"

func scanFinanceAccount(row financeScanner) (usecase.FinanceAccount, error) {
	var a usecase.FinanceAccount
	var opened, joined, last int64
	err := row.Scan(&a.User, &a.Balance.Available, &a.Balance.Held, &a.Balance.Debt, &opened, &joined, &last, &a.Joined,
		&a.ConsentVersion, &a.Role.Desired, &a.Role.Consecutive, &a.Role.Maximum, &a.Role.Total, &a.Role.Granted,
		&a.Role.Escaped, &a.LastSettlementWeek)
	a.Opened, a.JoinedAt, a.LastPurchase = financeTime(opened), financeTime(joined), financeTime(last)
	return a, financeRowError(err)
}

func (t *racingFinanceTx) Account(user string) (usecase.FinanceAccount, error) {
	return scanFinanceAccount(t.tx.QueryRowContext(t.ctx, "SELECT "+financeAccountColumns+" FROM fgb_accounts WHERE discord_id=?", user))
}

func (t *racingFinanceTx) Accounts() ([]usecase.FinanceAccount, error) {
	rows, err := t.tx.QueryContext(t.ctx, "SELECT "+financeAccountColumns+" FROM fgb_accounts ORDER BY discord_id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []usecase.FinanceAccount
	for rows.Next() {
		a, err := scanFinanceAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (t *racingFinanceTx) JoinedAt(user string, at time.Time) (bool, error) {
	var kind string
	err := t.tx.QueryRowContext(t.ctx, `SELECT kind FROM fgb_ledger
		WHERE discord_id=? AND kind IN ('join','leave') AND created_us<=? ORDER BY id DESC LIMIT 1`, user, financeMicros(at)).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return kind == "join", err
}

func (t *racingFinanceTx) LastPurchaseAt(user string, at time.Time) (time.Time, error) {
	var micros int64
	err := t.tx.QueryRowContext(t.ctx, "SELECT COALESCE(MAX(created_us),0) FROM fgb_ledger WHERE discord_id=? AND kind='reserve' AND created_us<=?", user, financeMicros(at)).Scan(&micros)
	return financeTime(micros), err
}

func (t *racingFinanceTx) BalanceAt(user string, at time.Time) (fgb.Balances, error) {
	var b fgb.Balances
	err := t.tx.QueryRowContext(t.ctx, `SELECT available_after,held_after,debt_after FROM fgb_ledger
		WHERE discord_id=? AND created_us<=? ORDER BY id DESC LIMIT 1`, user, financeMicros(at)).Scan(&b.Available, &b.Held, &b.Debt)
	if errors.Is(err, sql.ErrNoRows) {
		return b, usecase.ErrFinanceInvariant
	}
	return b, err
}

func (t *racingFinanceTx) HasFinancialChanges(from, until time.Time) (bool, error) {
	var found bool
	err := t.tx.QueryRowContext(t.ctx, `SELECT EXISTS(SELECT 1 FROM fgb_ledger
		WHERE created_us>=? AND created_us<=? AND kind IN ('grant','join','leave','loan','correction','reserve','release'))`,
		financeMicros(from), financeMicros(until)).Scan(&found)
	return found, err
}

func (t *racingFinanceTx) SaveAccount(a usecase.FinanceAccount) error {
	_, err := t.tx.ExecContext(t.ctx, "INSERT INTO fgb_accounts ("+financeAccountColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON DUPLICATE KEY UPDATE available=VALUES(available),held=VALUES(held),debt=VALUES(debt),joined_us=VALUES(joined_us),
		last_purchase_us=VALUES(last_purchase_us),joined=VALUES(joined),consent_version=VALUES(consent_version),
		desired_role=VALUES(desired_role),consecutive_weeks=VALUES(consecutive_weeks),maximum_weeks=VALUES(maximum_weeks),
		total_weeks=VALUES(total_weeks),granted_count=VALUES(granted_count),escaped_count=VALUES(escaped_count),
		last_settlement_week=VALUES(last_settlement_week)`, a.User, a.Balance.Available, a.Balance.Held,
		a.Balance.Debt, financeMicros(a.Opened), financeMicros(a.JoinedAt), financeMicros(a.LastPurchase), a.Joined,
		a.ConsentVersion, a.Role.Desired, a.Role.Consecutive, a.Role.Maximum, a.Role.Total, a.Role.Granted,
		a.Role.Escaped, a.LastSettlementWeek)
	return err
}

type financeFrozen struct {
	MasterVersion string
	Input         *racing.EngineInput
	Conditions    []usecase.FinanceCondition
	Odds          *racing.OddsSnapshot
}

const financeRaceColumns = "id,CAST(week_start AS CHAR),slot,scheduled_us,opened_us,pre_activation_skip,actual_start_us,settled_us,state,schedule_version,frozen,result,result_id,cancellation_reason"

func scanFinanceRace(row financeScanner) (usecase.FinanceRace, error) {
	var r usecase.FinanceRace
	var scheduled, opened, actual, settled int64
	var frozen, result []byte
	var resultID sql.NullString
	err := row.Scan(&r.ID, &r.Week, &r.Slot, &scheduled, &opened, &r.PreActivationSkip, &actual, &settled, &r.State,
		&r.ScheduleVersion, &frozen, &result, &resultID, &r.CancellationReason)
	if err != nil {
		return r, financeRowError(err)
	}
	r.Scheduled, r.ActualStart, r.SettledAt = financeTime(scheduled), financeTime(actual), financeTime(settled)
	r.ResultID, r.OpenedAt = resultID.String, financeTime(opened)
	if len(frozen) != 0 {
		var snapshot financeFrozen
		if err := json.Unmarshal(frozen, &snapshot); err != nil {
			return r, err
		}
		r.MasterVersion, r.Input, r.Conditions, r.Odds = snapshot.MasterVersion, snapshot.Input, snapshot.Conditions, snapshot.Odds
	}
	if len(result) != 0 {
		err = json.Unmarshal(result, &r.Result)
	}
	return r, err
}

func (t *racingFinanceTx) Race(id string) (usecase.FinanceRace, error) {
	return scanFinanceRace(t.tx.QueryRowContext(t.ctx, "SELECT "+financeRaceColumns+" FROM racing_finance_races WHERE id=?", id))
}

func (t *racingFinanceTx) LatestRace() (usecase.FinanceRace, error) {
	return scanFinanceRace(t.tx.QueryRowContext(t.ctx, "SELECT "+financeRaceColumns+" FROM racing_finance_races ORDER BY week_start DESC,slot DESC LIMIT 1"))
}

func (t *racingFinanceTx) PreviousStarts(horseIDs []int) (map[int]time.Time, error) {
	out := make(map[int]time.Time, len(horseIDs))
	remaining := make(map[int]bool, len(horseIDs))
	for _, id := range horseIDs {
		remaining[id] = true
	}
	rows, err := t.tx.QueryContext(t.ctx, "SELECT actual_start_us,frozen FROM racing_finance_races WHERE actual_start_us>0 AND state IN ('ResultConfirmed','Settled') ORDER BY actual_start_us DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for len(remaining) != 0 && rows.Next() {
		var actual int64
		var raw []byte
		if err := rows.Scan(&actual, &raw); err != nil {
			return nil, err
		}
		var snapshot financeFrozen
		if err := json.Unmarshal(raw, &snapshot); err != nil {
			return nil, err
		}
		if snapshot.Input == nil {
			return nil, usecase.ErrFinanceInvariant
		}
		for _, e := range snapshot.Input.Entries {
			if remaining[e.Horse.ID] {
				out[e.Horse.ID] = financeTime(actual)
				delete(remaining, e.Horse.ID)
			}
		}
	}
	return out, rows.Err()
}

func (t *racingFinanceTx) SaveRace(r usecase.FinanceRace) error {
	var frozen, result []byte
	var err error
	if r.Input != nil {
		frozen, err = json.Marshal(financeFrozen{r.MasterVersion, r.Input, r.Conditions, r.Odds})
		if err != nil {
			return err
		}
	}
	if r.Result != nil {
		result, err = json.Marshal(r.Result)
		if err != nil {
			return err
		}
	}
	var resultReady int64
	if r.State == usecase.ResultConfirmed || r.State == usecase.Cancelled {
		resultReady = financeMicros(t.now)
	}
	_, err = t.tx.ExecContext(t.ctx, `INSERT INTO racing_finance_races
		(id,week_start,slot,scheduled_us,opened_us,result_ready_us,pre_activation_skip,actual_start_us,settled_us,state,schedule_version,frozen,result,result_id,cancellation_reason)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,NULLIF(?,''),?)
		ON DUPLICATE KEY UPDATE actual_start_us=IF(actual_start_us=0,VALUES(actual_start_us),actual_start_us),
		settled_us=IF(settled_us=0,VALUES(settled_us),settled_us),
		result_ready_us=IF(result_ready_us=0,VALUES(result_ready_us),result_ready_us),state=VALUES(state),
		result=COALESCE(result,VALUES(result)),result_id=COALESCE(result_id,VALUES(result_id)),
		cancellation_reason=IF(cancellation_reason='',VALUES(cancellation_reason),cancellation_reason)`,
		r.ID, r.Week, r.Slot, financeMicros(r.Scheduled), financeMicros(r.OpenedAt), resultReady, r.PreActivationSkip, financeMicros(r.ActualStart), financeMicros(r.SettledAt),
		r.State, r.ScheduleVersion, frozen, result, r.ResultID, r.CancellationReason)
	return err
}

const financeTicketColumns = "id,race_id,discord_id,horse_id,ticket_kind,selection,selection_key,odds_version,rule_version,odds_tenths,stake,payout,ticket_state,result_id,created_us"

func scanFinanceTicket(row financeScanner, extra ...any) (usecase.FinanceTicket, error) {
	var ticket usecase.FinanceTicket
	var created int64
	var resultID sql.NullString
	var horseID sql.NullInt64
	var selection []byte
	columns := []any{&ticket.ID, &ticket.RaceID, &ticket.User, &horseID, &ticket.Kind, &selection, &ticket.SelectionKey,
		&ticket.OddsVersion, &ticket.RuleVersion, &ticket.OddsTenths, &ticket.Stake, &ticket.Payout, &ticket.Status, &resultID, &created}
	if err := row.Scan(append(columns, extra...)...); err != nil {
		return ticket, financeRowError(err)
	}
	if err := json.Unmarshal(selection, &ticket.Selection); err != nil {
		return ticket, fmt.Errorf("%w: invalid ticket selection", usecase.ErrFinanceInvariant)
	}
	ticket.HorseID = int(horseID.Int64)
	ticket.Created, ticket.ResultID = financeTime(created), resultID.String
	return ticket, nil
}

func (t *racingFinanceTx) CurrentTicket(raceID, user string) (usecase.FinanceTicket, error) {
	tickets, err := t.CurrentTickets(raceID, user)
	if err != nil {
		return usecase.FinanceTicket{}, err
	}
	if len(tickets) == 0 {
		return usecase.FinanceTicket{}, usecase.ErrFinanceMissing
	}
	if len(tickets) != 1 {
		return usecase.FinanceTicket{}, usecase.ErrFinanceConflict
	}
	return tickets[0], nil
}

func (t *racingFinanceTx) ticketList(query string, args ...any) ([]usecase.FinanceTicket, error) {
	rows, err := t.tx.QueryContext(t.ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []usecase.FinanceTicket
	for rows.Next() {
		ticket, err := scanFinanceTicket(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ticket)
	}
	return out, rows.Err()
}

func (t *racingFinanceTx) CurrentTickets(raceID, user string) ([]usecase.FinanceTicket, error) {
	return t.ticketList("SELECT "+financeTicketColumns+" FROM racing_tickets WHERE race_id=? AND discord_id=? AND active=1 ORDER BY id", raceID, user)
}

func (t *racingFinanceTx) TicketsForRace(user, raceID string) ([]usecase.FinanceTicket, error) {
	return t.ticketList("SELECT "+financeTicketColumns+" FROM racing_tickets WHERE race_id=? AND discord_id=? AND ticket_state IN ('open','won','lost','refunded') ORDER BY id", raceID, user)
}

func (t *racingFinanceTx) RaceTickets(raceID string) ([]usecase.FinanceTicket, error) {
	return t.ticketList("SELECT "+financeTicketColumns+" FROM racing_tickets WHERE race_id=? AND active=1 ORDER BY id", raceID)
}

func (t *racingFinanceTx) InsertTicket(ticket usecase.FinanceTicket) (int64, error) {
	// Legacy callers continue to write the v1 single-win contract.
	if ticket.Kind == "" && ticket.HorseID > 0 {
		ticket.Kind, ticket.Selection = "win", []int{ticket.HorseID}
		ticket.SelectionKey = strconv.Itoa(ticket.HorseID)
		ticket.OddsVersion, ticket.RuleVersion = "1", "1"
	}
	selection, err := json.Marshal(ticket.Selection)
	if err != nil {
		return 0, err
	}
	var horseID any
	if ticket.HorseID > 0 {
		horseID = ticket.HorseID
	}
	result, err := t.tx.ExecContext(t.ctx, `INSERT INTO racing_tickets
		(race_id,discord_id,horse_id,ticket_kind,selection,selection_key,odds_version,rule_version,odds_tenths,stake,ticket_state,active,payout,created_us)
		VALUES (?,?,?,?,?,?,?,?,?,?,'open',1,0,?)`, ticket.RaceID, ticket.User, horseID, ticket.Kind, selection,
		ticket.SelectionKey, ticket.OddsVersion, ticket.RuleVersion, ticket.OddsTenths, ticket.Stake, financeMicros(ticket.Created))
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

func (t *racingFinanceTx) FinishTicket(id int64, status string, payout int64, resultID string) error {
	result, err := t.tx.ExecContext(t.ctx, "UPDATE racing_tickets SET ticket_state=?,active=NULL,payout=?,result_id=NULLIF(?,'') WHERE id=? AND active=1",
		status, payout, resultID, id)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count != 1 {
		return usecase.ErrFinanceConflict
	}
	return err
}

func (t *racingFinanceTx) Receipt(key string) (usecase.FinanceReceipt, error) {
	r := usecase.FinanceReceipt{Key: key}
	var micros int64
	err := t.tx.QueryRowContext(t.ctx, "SELECT fingerprint,response,created_us FROM fgb_receipts WHERE operation_key=?", key).Scan(&r.Fingerprint, &r.Response, &micros)
	r.At = financeTime(micros)
	return r, financeRowError(err)
}

func (t *racingFinanceTx) InsertReceipt(r usecase.FinanceReceipt) error {
	_, err := t.tx.ExecContext(t.ctx, "INSERT INTO fgb_receipts (operation_key,fingerprint,response,created_us) VALUES (?,?,?,?)",
		r.Key, r.Fingerprint, []byte(r.Response), financeMicros(r.At))
	return err
}

func (t *racingFinanceTx) AppendLedger(l usecase.FinanceLedgerEntry) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO fgb_ledger
		(discord_id,kind,reference_id,reason,actor,available_delta,held_delta,debt_delta,available_before,held_before,debt_before,
		available_after,held_after,debt_after,created_us) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, l.User, l.Kind, l.Reference,
		l.Reason, l.Actor, l.Delta.Available, l.Delta.Held, l.Delta.Debt, l.Before.Available, l.Before.Held,
		l.Before.Debt, l.After.Available, l.After.Held, l.After.Debt, financeMicros(l.At))
	return err
}
