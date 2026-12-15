package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// Only release-packaged, fixed scripts can be executed. Their exact bytes and
// the observed stage are included in the plan approval, not supplied by users.
const stagedDirectory = "/opt/migration"

type racingStage struct {
	name string
	body string
}

type racingSchemaState struct {
	tables, columns, required, salesTable, salesColumns, salesRequired, approvals, selectionIndex, legacyIndex, legacyNamed int
	stake, odds string
	kinds string
	trifecta, wide, trio int
}

func normalizeCheck(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || r == 96 { return -1 }
		return unicode.ToLower(r)
	}, s)
	return strings.ReplaceAll(s, "%", "mod")
}

func readRacingState(ctx context.Context, conn *sql.Conn) (racingSchemaState, error) {
	var s racingSchemaState
	err := conn.QueryRowContext(ctx, "SELECT "+
		"(SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='racing_tickets'), "+
		"(SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='racing_tickets' AND column_name IN ('ticket_kind','selection','selection_key','odds_version','rule_version')), "+
		"(SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='racing_tickets' AND column_name IN ('ticket_kind','selection','selection_key','odds_version','rule_version') AND is_nullable='NO'), "+
		"(SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='racing_standard_sales'), "+
		"(SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='racing_standard_sales' AND column_name IN ('profile_id','profile_digest')), "+
		"(SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='racing_standard_sales' AND column_name IN ('profile_id','profile_digest') AND is_nullable='NO'), "+
		"(SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='racing_standard_profile_approvals'), "+
		"(SELECT COUNT(*) FROM (SELECT index_name FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='racing_tickets' AND non_unique=0 GROUP BY index_name HAVING GROUP_CONCAT(column_name ORDER BY seq_in_index SEPARATOR ',')='race_id,discord_id,ticket_kind,selection_key,active') selection_index), "+
		"(SELECT COUNT(*) FROM (SELECT index_name FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='racing_tickets' AND non_unique=0 AND index_name='uq_racing_ticket_active' GROUP BY index_name HAVING GROUP_CONCAT(column_name ORDER BY seq_in_index SEPARATOR ',')='race_id,discord_id,active') legacy_index), "+
		"(SELECT COUNT(*) FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='racing_tickets' AND index_name='uq_racing_ticket_active'), "+
		"COALESCE((SELECT check_clause FROM information_schema.check_constraints WHERE constraint_schema=DATABASE() AND table_name='racing_tickets' AND constraint_name='stake'), ''), "+
		"COALESCE((SELECT check_clause FROM information_schema.check_constraints WHERE constraint_schema=DATABASE() AND table_name='racing_tickets' AND constraint_name='odds_tenths'), ''), "+
		"COALESCE((SELECT REPLACE(REPLACE(check_clause,CHAR(96),''),' ','') FROM information_schema.check_constraints WHERE constraint_schema=DATABASE() AND table_name='racing_tickets' AND constraint_name='ticket_kind'), ''), "+
		"COALESCE((SELECT IF(is_nullable='NO' AND column_default='0' AND data_type='tinyint',1,-1) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='racing_standard_sales' AND column_name='trifecta_enabled'),0), "+
		"COALESCE((SELECT IF(is_nullable='NO' AND column_default='0' AND data_type='tinyint',1,-1) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='racing_standard_sales' AND column_name='wide_enabled'),0), "+
		"COALESCE((SELECT IF(is_nullable='NO' AND column_default='0' AND data_type='tinyint',1,-1) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='racing_standard_sales' AND column_name='trio_enabled'),0)").
		Scan(&s.tables, &s.columns, &s.required, &s.salesTable, &s.salesColumns, &s.salesRequired, &s.approvals, &s.selectionIndex, &s.legacyIndex, &s.legacyNamed, &s.stake, &s.odds, &s.kinds, &s.trifecta, &s.wide, &s.trio)
	if err != nil { return s, sqlError("racing migration preflight", err) }
	s.stake, s.odds = normalizeCheck(s.stake), normalizeCheck(s.odds)
	return s, nil
}

const (
	prepareStage = "standard_tickets_prepare.sql"
	finalizeStage = "standard_tickets_finalize.sql"
	contractStage = "standard_tickets_contract_v3.sql"
	trifectaStage = "standard_tickets_trifecta.sql"
	wideStage = "standard_tickets_wide.sql"
	trioStage = "standard_tickets_trio.sql"
	v3Kinds = "ticket_kindin('win','place','quinella','exacta')"
	trifectaKinds = "ticket_kindin('win','place','quinella','exacta','trifecta')"
	wideKinds = "ticket_kindin('win','place','quinella','exacta','trifecta','wide')"
	trioKinds = "ticket_kindin('win','place','quinella','exacta','trifecta','wide','trio')"
	oldStake = "stakebetween10and300andstakemod10=0"
	newStake = "stakebetween10and1000andstakemod10=0"
	oldOdds = "odds_tenthsbetween11and1000"
	newOdds = "odds_tenthsbetween10and10000"
)

func (s racingSchemaState) stages() ([]string, error) {
	if s.tables == 0 && s.salesTable == 0 && s.approvals == 0 { return nil, nil }
	if s.tables == 1 && (s.stake == oldStake || s.stake == newStake) && (s.odds == oldOdds || s.odds == newOdds) {
		// Legacy index remains through prepare and is removed last by finalize.
		// The legacy validation scripts reject non-legacy rows before replacement.
		if s.legacyIndex == 1 && s.legacyNamed == 3 && s.selectionIndex <= 1 &&
			s.salesColumns == 0 && s.approvals == 0 && s.stake == oldStake && s.trifecta == 0 && s.wide == 0 && s.trio == 0 {
			return []string{prepareStage, finalizeStage, contractStage, trifectaStage, wideStage, trioStage}, nil
		}
		if s.legacyNamed == 0 && s.columns == 5 && s.required == 5 && s.selectionIndex == 1 &&
			s.salesTable == 1 && s.salesColumns == s.salesRequired {
			if s.salesRequired == 2 && s.approvals == 1 && s.stake == newStake && s.odds == newOdds {
				// 2つのALTER間で停止した場合だけ、同じCHECKを再適用して続行する。
				if s.trifecta == 1 && s.wide == 1 && s.trio == 1 && s.kinds == trioKinds { return nil, nil }
				if s.trifecta == 1 && s.wide == 1 && s.trio == 0 && (s.kinds == wideKinds || s.kinds == trioKinds) {
					return []string{trioStage}, nil
				}
				if s.trifecta == 1 && s.wide == 0 && s.trio == 0 && (s.kinds == trifectaKinds || s.kinds == wideKinds) {
					return []string{wideStage, trioStage}, nil
				}
				if s.trifecta == 0 && s.wide == 0 && s.trio == 0 && (s.kinds == v3Kinds || s.kinds == trifectaKinds) {
					return []string{trifectaStage, wideStage, trioStage}, nil
				}
				return nil, errors.New("unknown racing ticket kind check or sales column")
			}
			if s.trifecta == 0 && s.wide == 0 && s.trio == 0 && s.kinds == v3Kinds { return []string{contractStage, trifectaStage, wideStage, trioStage}, nil }
		}
	}
	return nil, fmt.Errorf("unknown racing migration state: tables=%d columns=%d not_null=%d sales=%d profile_columns=%d profile_not_null=%d approvals=%d selection_index=%d legacy_index=%d legacy_index_columns=%d stake=%q odds=%q",
		s.tables,s.columns,s.required,s.salesTable,s.salesColumns,s.salesRequired,s.approvals,s.selectionIndex,s.legacyIndex,s.legacyNamed,s.stake,s.odds)
}

func loadRacingStages(s racingSchemaState, directory string) ([]racingStage, error) {
	names, err := s.stages()
	if err != nil { return nil, err }
	var stages []racingStage
	for _, name := range names {
		b, err := os.ReadFile(filepath.Join(directory, name))
		if err != nil || len(b) == 0 { return nil, fmt.Errorf("cannot read packaged migration %s", name) }
		if _, err := splitStageSQL(string(b)); err != nil { return nil, fmt.Errorf("invalid packaged migration %s: %w", name, err) }
		stages = append(stages, racingStage{name, string(b)})
	}
	return stages, nil
}

// The three reviewed scripts use mysql-client DELIMITER directives only on
// their own lines. Preserve stored procedure bodies as one server statement.
func splitStageSQL(body string) ([]string, error) {
	delimiter := ";"
	var pending []string
	var statements []string
	for _, line := range strings.Split(body, "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "--") { continue }
		if strings.HasPrefix(trim, "DELIMITER ") {
			if len(pending) != 0 { return nil, errors.New("delimiter inside statement") }
			delimiter = strings.TrimSpace(strings.TrimPrefix(trim, "DELIMITER "))
			if delimiter != ";" && delimiter != "//" { return nil, errors.New("unsupported delimiter") }
			continue
		}
		pending = append(pending, line)
		if strings.HasSuffix(trim, delimiter) {
			statement := strings.TrimSpace(strings.Join(pending, "\n"))
			statements = append(statements, strings.TrimSpace(strings.TrimSuffix(statement, delimiter)))
			pending = nil
		}
	}
	if len(pending) != 0 || delimiter != ";" || len(statements) == 0 { return nil, errors.New("incomplete staged SQL") }
	return statements, nil
}

func stagedPlanText(s racingSchemaState, stages []racingStage, preview string) string {
	if len(stages) == 0 { return preview }
	var b strings.Builder
	fmt.Fprintf(&b, "-- staged racing migration --\nstate=%+v\n", s)
	for _, stage := range stages {
		fmt.Fprintf(&b, "stage=%s sha256=%s\n", stage.name, digest([]byte(stage.body)))
	}
	b.WriteString("-- pre-stage declarative preview (only unchanged residual statements may be applied) --\n")
	// Never emit the infrastructure's exact empty-plan marker while stages remain.
	if preview == "-- Nothing is modified --" { b.WriteString("pre_stage_schema_diff=empty") } else { b.WriteString(preview) }
	return b.String()
}

// This lexer is only for comparing the reviewed mysqldef output, not for
// executing arbitrary SQL. Refuse comments/ambiguous output after a staged
// migration; the operator can then obtain a fresh ordinary plan.
func ddlStatements(batch string) ([]string, error) {
	var statements []string
	var quote byte
	start := 0
	for i := 0; i < len(batch); i++ {
		c := batch[i]
		if quote != 0 {
			if c == '\\' && quote != 96 { i++; continue }
			if c == quote {
				if i+1 < len(batch) && batch[i+1] == quote { i++; continue }
				quote = 0
			}
			continue
		}
		switch {
		case c == '\'' || c == '"' || c == 96: quote = c
		case c == '#' || (i+1 < len(batch) && (batch[i:i+2] == "--" || batch[i:i+2] == "/*")):
			return nil, errors.New("comments in residual comparison")
		case c == ';':
			statements = append(statements, strings.TrimSpace(batch[start:i+1]))
			start = i+1
		}
	}
	if quote != 0 || strings.TrimSpace(batch[start:]) != "" { return nil, errors.New("incomplete residual comparison") }
	return statements, nil
}

func residualApproved(before, after string) bool {
	if after == "" || before == after { return true }
	a, err := ddlStatements(before)
	if err != nil { return false }
	b, err := ddlStatements(after)
	if err != nil { return false }
	// Require exact statements in their approved order, never a newly generated
	// ALTER or an unapproved combined/split ALTER.
	pos := 0
	for _, statement := range b {
		for pos < len(a) && a[pos] != statement { pos++ }
		if pos == len(a) { return false }
		pos++
	}
	return true
}

// Stream a deterministic digest of old ticket fields and related financial
// rows. JSON framing distinguishes NULL, empty strings and field boundaries.
// For intermediate schemas also preserve the already frozen new ticket fields.
func racingFingerprint(ctx context.Context, conn *sql.Conn, preserveNew bool) (string, error) {
	ticketFields := "id,race_id,discord_id,horse_id,odds_tenths,stake,ticket_state,active,payout,result_id,created_us"
	if preserveNew { ticketFields += ",ticket_kind,selection,selection_key,odds_version,rule_version" }
	queries := []string{
		"SELECT "+ticketFields+" FROM racing_tickets ORDER BY id",
		"SELECT * FROM fgb_accounts ORDER BY discord_id",
		"SELECT * FROM fgb_receipts ORDER BY operation_key",
		"SELECT * FROM fgb_ledger ORDER BY id",
		"SELECT * FROM racing_finance_races ORDER BY id",
	}
	h := sha256.New()
	encoder := json.NewEncoder(h)
	for _, query := range queries {
		if err := encoder.Encode(query); err != nil { return "", err }
		rows, err := conn.QueryContext(ctx, query)
		if err != nil { return "", sqlError("racing migration fingerprint", err) }
		cols, err := rows.Columns()
		if err != nil { rows.Close(); return "", err }
		values := make([]sql.RawBytes, len(cols))
		dest := make([]any, len(cols))
		for i := range dest { dest[i] = &values[i] }
		for rows.Next() {
			if err := rows.Scan(dest...); err != nil { rows.Close(); return "", sqlError("racing migration fingerprint scan", err) }
			if err := encoder.Encode(values); err != nil { rows.Close(); return "", err }
		}
		err = rows.Err()
		rows.Close()
		if err != nil { return "", sqlError("racing migration fingerprint rows", err) }
	}
	var next sql.NullInt64
	if err := conn.QueryRowContext(ctx, "SELECT auto_increment FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='racing_tickets'").Scan(&next); err != nil { return "", sqlError("racing migration ticket sequence",err) }
	if err := encoder.Encode(next); err != nil { return "", err }
	return hex.EncodeToString(h.Sum(nil)), nil
}

func applyRacingStages(ctx context.Context, conn *sql.Conn, state racingSchemaState, stages []racingStage) error {
	if len(stages) == 0 { return nil }
	preserveNew := state.legacyNamed == 0
	before, err := racingFingerprint(ctx, conn, preserveNew)
	if err != nil { return err }
	for _, stage := range stages {
		statements, err := splitStageSQL(stage.body)
		if err != nil { return err }
		for i, statement := range statements {
			if _, err := conn.ExecContext(ctx, statement); err != nil {
				return sqlError(fmt.Sprintf("racing stage %s statement %d failed; keep writers stopped",stage.name,i+1),err)
			}
		}
		after, err := racingFingerprint(ctx, conn, preserveNew)
		if err != nil { return err }
		if before != after { return fmt.Errorf("racing stage %s changed preserved financial data or ticket sequence; keep writers stopped and investigate backup", stage.name) }
		fmt.Printf("racing_stage=%s status=verified\n",stage.name)
	}
	current, err := readRacingState(ctx, conn)
	if err != nil { return err }
	remaining, err := current.stages()
	if err != nil { return err }
	if len(remaining) != 0 { return errors.New("racing staged migration still incomplete; keep writers stopped") }
	return nil
}
