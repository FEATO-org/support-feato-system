package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
)

const (
	toolPath = "/opt/migration/mysqldef"
	toolVersion = "v0.17.11"
	schemaPath = "/opt/migration/schema.sql"
	revisionPath = "/opt/migration/revision"
	lockName = "sfs-schema-migration"
)

type target struct {
	Address string
	User string
	Server string
	ServerID uint64
	Port int
	Database string
	Account string
	Version string
	Revision string
	SchemaHash string
	ToolVersion string
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func planHash(t target, plan string) string {
	b, _ := json.Marshal(t)
	return digest(append(append(b, '\n'), []byte(plan)...))
}

var (
	revisionPattern = regexp.MustCompile("^[0-9a-f]{40}$")
	hostPattern = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]*$")
	userPattern = regexp.MustCompile("^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$")
	hashPattern = regexp.MustCompile("^[0-9a-f]{64}$")
	backupPattern = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,127}$")
	mysqlErrorPattern = regexp.MustCompile(`(?i)\bError ([0-9]{4})\b`)
)

// The SQL is generated only by the pinned mysqldef binary using the packaged
// schema. Execute the exact approved batch rather than splitting SQL literals
// or imposing a DDL-type allowlist. No external SQL input is accepted.
func parsePlan(raw string) (string, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "-- Nothing is modified --" {
		return raw, "", nil
	}
	if !strings.HasPrefix(raw, "-- dry run --\n") {
		return "", "", errors.New("unrecognized dry-run output")
	}
	body := strings.TrimSpace(strings.TrimPrefix(raw, "-- dry run --\n"))
	if body == "" || !strings.HasSuffix(body, ";") || strings.ContainsRune(body, 0) {
		return "", "", errors.New("incomplete dry-run output")
	}
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "-- Skipped:") {
			return "", "", errors.New("mysqldef skipped a statement")
		}
	}
	return raw, body, nil
}

func sqlError(stage string, err error) error {
	var e *mysql.MySQLError
	if errors.As(err, &e) {
		return fmt.Errorf("%s: mysql_errno=%d", stage, e.Number)
	}
	return fmt.Errorf("%s failed (%T)", stage, err)
}

func dryRun(ctx context.Context, host, port, user, password string, schema []byte) (string, string, error) {
	// --enable-drop-table is only used in dry-run to expose otherwise skipped
	// drops. The actual execution path never invokes mysqldef in apply mode.
	cmd := exec.CommandContext(ctx, toolPath, "--dry-run", "--enable-drop-table", "--host="+host, "--port="+port, "--user="+user, "sfs")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "MYSQL_PWD="+password, "HOME=/nonexistent"}
	cmd.Stdin = bytes.NewReader(schema)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		if m := mysqlErrorPattern.FindStringSubmatch(stderr.String()); m != nil {
			return "", "", fmt.Errorf("mysqldef dry-run failed: mysql_errno=%s", m[1])
		}
		return "", "", fmt.Errorf("mysqldef dry-run failed (%T); raw diagnostics suppressed", err)
	}
	if stderr.Len() != 0 {
		return "", "", errors.New("mysqldef produced unexpected diagnostics")
	}
	return parsePlan(out.String())
}

func run() error {
	if len(os.Args) != 2 { return errors.New("usage: migration preflight|plan|apply|verify") }
	mode := os.Args[1]
	switch mode { case "preflight", "plan", "apply", "verify": default: return errors.New("unknown mode") }
	host, user := os.Getenv("MIGRATION_DB_HOST"), os.Getenv("MIGRATION_DB_USER")
	port := os.Getenv("MIGRATION_DB_PORT")
	if port == "" { port = "3306" }
	n, err := strconv.Atoi(port)
	if !hostPattern.MatchString(host) || !userPattern.MatchString(user) || err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
		return errors.New("invalid or missing migration database host, port or user")
	}
	if os.Getenv("MIGRATION_DB_PASSWORD_FILE") == "" { return errors.New("MIGRATION_DB_PASSWORD_FILE is required") }
	secret, err := os.ReadFile(os.Getenv("MIGRATION_DB_PASSWORD_FILE"))
	if err != nil { return errors.New("cannot read password file") }
	password := strings.TrimRight(string(secret), "\r\n")
	if password == "" || strings.ContainsAny(password, "\r\n\x00") { return errors.New("invalid password file") }
	schema, err := os.ReadFile(schemaPath)
	if err != nil || len(schema) == 0 { return errors.New("cannot read packaged schema") }
	rev, err := os.ReadFile(revisionPath)
	revision := strings.TrimSpace(string(rev))
	if err != nil || !revisionPattern.MatchString(revision) { return errors.New("invalid packaged source revision") }
	info, err := buildinfo.ReadFile(toolPath)
	if err != nil || info.Main.Path != "github.com/sqldef/sqldef" || info.Main.Version != toolVersion || info.Main.Sum == "" {
		return errors.New("unexpected mysqldef build metadata")
	}

	if mode == "apply" {
		if !hashPattern.MatchString(os.Getenv("MIGRATION_APPROVED_PLAN")) ||
			!backupPattern.MatchString(os.Getenv("MIGRATION_BACKUP_ID")) ||
			os.Getenv("MIGRATION_WRITERS_STOPPED") != "yes" ||
			os.Getenv("MIGRATION_EXPECTED_REVISION") != revision {
			return errors.New("apply requires approved plan hash, backup ID, writers-stopped confirmation and expected revision")
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd, cfg.Net, cfg.Addr, cfg.DBName = user, password, "tcp", net.JoinHostPort(host, port), "sfs"
	cfg.Timeout = 10*time.Second
	// Only the trusted, hash-approved mysqldef batch uses multi-statement SQL.
	cfg.MultiStatements = mode == "apply"
	cfg.TLSConfig = "preferred"
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil { return sqlError("open", err) }
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil { return sqlError("connect", err) }
	defer conn.Close()
	t := target{Address:cfg.Addr, User:user, Revision:revision, SchemaHash:digest(schema), ToolVersion:toolVersion}
	if err := conn.QueryRowContext(ctx, "SELECT @@hostname, @@server_id, @@port, DATABASE(), CURRENT_USER(), VERSION()").Scan(&t.Server,&t.ServerID,&t.Port,&t.Database,&t.Account,&t.Version); err != nil {
		return sqlError("preflight",err)
	}
	if t.Database != "sfs" || !strings.Contains(strings.ToLower(t.Version), "mariadb") { return errors.New("unexpected database or engine") }
	if mode == "apply" {
		var acquired sql.NullInt64
		if err := conn.QueryRowContext(ctx, "SELECT GET_LOCK(?, 0)", lockName).Scan(&acquired); err != nil { return sqlError("lock",err) }
		if !acquired.Valid || acquired.Int64 != 1 { return errors.New("another migration holds the database lock") }
		defer func(){
			unlockCtx, stop := context.WithTimeout(context.Background(),5*time.Second)
			defer stop()
			_, _ = conn.ExecContext(unlockCtx,"SELECT RELEASE_LOCK(?)",lockName)
		}()
	}
	fmt.Printf("revision=%s schema_sha256=%s tool=%s database=%s server=%s version=%s\n",revision,t.SchemaHash,toolVersion,t.Database,t.Server,t.Version)
	if mode == "preflight" {
		fmt.Println("connection verified; DDL privileges require separate review")
		return nil
	}
	plan, statements, err := dryRun(ctx,host,port,user,password,schema)
	if mode == "plan" && plan != "" {
		fmt.Println(plan)
		fmt.Println("plan_sha256="+planHash(t,plan))
	}
	if err != nil { return err }
	if mode == "plan" { return nil }
	if mode == "apply" {
		if err := requireStagedRacingMigration(ctx, conn); err != nil {
			return err
		}
		if planHash(t,plan) != os.Getenv("MIGRATION_APPROVED_PLAN") { return errors.New("approved plan no longer matches") }
		if statements != "" {
			if _, err := conn.ExecContext(ctx, statements); err != nil {
				return sqlError("DDL batch failed; database may be partially migrated", err)
			}
			fmt.Println("applied_ddl_batch=yes")
		} else {
			fmt.Println("applied_ddl_batch=no")
		}
		_, statements, err = dryRun(ctx,host,port,user,password,schema)
		if err != nil { return err }
	}
	if statements != "" { return errors.New("schema differences remain") }
	fmt.Println("schema_diff=empty")
	return nil
}

// requireStagedRacingMigration prevents the declarative migration runner from
// adding NOT NULL ticket columns to populated legacy rows before backfill.
// Existing installations must finish the staged scripts first. A genuinely new
// schema can still be created by the normal declarative migration.
func requireStagedRacingMigration(ctx context.Context, conn *sql.Conn) error {
	var ticketTables int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.tables
		WHERE table_schema=DATABASE() AND table_name='racing_tickets'`).Scan(&ticketTables); err != nil {
		return sqlError("racing migration preflight", err)
	}
	if ticketTables == 0 {
		return nil
	}
	var cols, sales, approvals, indexes, legacyIndexes, checks int
	err := conn.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='racing_tickets'
		 AND column_name IN ('ticket_kind','selection','selection_key','odds_version','rule_version') AND is_nullable='NO'),
		(SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='racing_standard_sales'
		 AND column_name IN ('profile_id','profile_digest') AND is_nullable='NO'),
		(SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='racing_standard_profile_approvals'),
		(SELECT COUNT(*) FROM (SELECT index_name FROM information_schema.statistics WHERE table_schema=DATABASE()
		 AND table_name='racing_tickets' AND non_unique=0 GROUP BY index_name
		 HAVING GROUP_CONCAT(column_name ORDER BY seq_in_index SEPARATOR ',')='race_id,discord_id,ticket_kind,selection_key,active') ready_index),
		(SELECT COUNT(*) FROM information_schema.statistics WHERE table_schema=DATABASE()
		 AND table_name='racing_tickets' AND index_name='uq_racing_ticket_active'),
		(SELECT COUNT(*) FROM information_schema.check_constraints WHERE constraint_schema=DATABASE() AND table_name='racing_tickets'
		 AND ((constraint_name='stake' AND LOWER(REPLACE(REPLACE(check_clause,CHAR(96),''),' ',''))='stakebetween10and1000andstakemod10=0')
		 OR (constraint_name='odds_tenths' AND LOWER(REPLACE(REPLACE(check_clause,CHAR(96),''),' ',''))='odds_tenthsbetween10and10000')))`).
		Scan(&cols, &sales, &approvals, &indexes, &legacyIndexes, &checks)
	if err != nil {
		return sqlError("racing migration preflight", err)
	}
	if cols != 5 || sales != 2 || approvals != 1 || indexes != 1 || legacyIndexes != 0 || checks != 2 {
		return errors.New("racing ticket migration incomplete; stop writers and follow the staged racing migration procedure")
	}
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr,err)
		os.Exit(1)
	}
}
