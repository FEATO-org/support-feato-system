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
	hostPattern = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9.-]*$")
	userPattern = regexp.MustCompile("^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$")
	hashPattern = regexp.MustCompile("^[0-9a-f]{64}$")
	backupPattern = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,127}$")
	mysqlErrorPattern = regexp.MustCompile(`(?i)\bError ([0-9]{4})\b`)
	createPattern = regexp.MustCompile("(?i)^CREATE\\s+TABLE\\s+(?:[a-z0-9_]+|"+charTick+"[a-z0-9_]+"+charTick+")\\s*\\(")
	addPattern = regexp.MustCompile("(?i)^ALTER\\s+TABLE\\s+(?:[a-z0-9_]+|"+charTick+"[a-z0-9_]+"+charTick+")\\s+ADD\\s+(?:COLUMN|INDEX|KEY)\\s+")
	forbidden = regexp.MustCompile("(?i)\\b(DROP|TRUNCATE|RENAME|MODIFY|CHANGE|DELETE|INSERT|REPLACE|SELECT|ALTER|CREATE|GRANT|REVOKE|USE|CALL|EXECUTE|LOAD|INTO|OUTFILE|TABLESPACE|PARTITION)\\b")
)

const charTick = "\x60"

// Accept only the exact output contract of the pinned mysqldef. Unknown output
// and all non-additive changes require a separate reviewed migration.
func parsePlan(raw string) (string, []string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "-- Nothing is modified --" {
		return raw, nil, nil
	}
	if !strings.HasPrefix(raw, "-- dry run --\n") {
		return "", nil, errors.New("unrecognized dry-run output")
	}
	body := strings.TrimSpace(strings.TrimPrefix(raw, "-- dry run --\n"))
	if body == "" || !strings.HasSuffix(body, ";") {
		return "", nil, errors.New("incomplete dry-run output")
	}
	// Conservative SQL subset: reject comments, escapes and unsupported quoting.
	// Semicolons within literals are deliberately unsupported.
	var statements []string
	for _, part := range strings.Split(strings.TrimSuffix(body, ";"), ";") {
		stmt := strings.TrimSpace(part)
		if err := validateStatement(stmt); err != nil {
			return raw, nil, err
		}
		statements = append(statements, stmt)
	}
	return raw, statements, nil
}

func validateStatement(stmt string) error {
	if strings.ContainsAny(stmt, "\\\x00\"") || strings.Contains(stmt, "--") ||
		strings.Contains(stmt, "/*") || strings.Contains(stmt, "#") {
		return errors.New("unsupported SQL syntax")
	}
	create := createPattern.FindStringIndex(stmt)
	add := addPattern.FindStringIndex(stmt)
	var start int
	switch {
	case create != nil:
		start = create[1]-1
	case add != nil:
		start = add[1]
	default:
		return errors.New("only CREATE TABLE and single ALTER TABLE ADD COLUMN/INDEX/KEY are permitted")
	}
	// Remove literal and quoted identifier content before scanning for keywords
	// and top-level commas. No escape sequences or unbalanced quotes allowed.
	var plain strings.Builder
	var quote byte
	depth := 0
	for i := start; i < len(stmt); i++ {
		ch := stmt[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			plain.WriteByte(' ')
			continue
		}
		switch ch {
		case '\'', '\x60':
			quote = ch
			plain.WriteByte(' ')
		case '(':
			depth++
			plain.WriteByte(ch)
		case ')':
			depth--
			if depth < 0 { return errors.New("unbalanced SQL parentheses") }
			plain.WriteByte(ch)
		case ',':
			if add != nil && depth == 0 {
				return errors.New("compound ALTER is not permitted")
			}
			plain.WriteByte(ch)
		default:
			plain.WriteByte(ch)
		}
	}
	if quote != 0 || depth != 0 || forbidden.MatchString(plain.String()) {
		return errors.New("unsupported or potentially destructive DDL")
	}
	return nil
}

func sqlError(stage string, err error) error {
	var e *mysql.MySQLError
	if errors.As(err, &e) {
		return fmt.Errorf("%s: mysql_errno=%d", stage, e.Number)
	}
	return fmt.Errorf("%s failed (%T)", stage, err)
}

func dryRun(ctx context.Context, host, port, user, password string, schema []byte) (string, []string, error) {
	// --enable-drop-table is only used in dry-run to expose otherwise skipped
	// drops. The actual execution path never invokes mysqldef in apply mode.
	cmd := exec.CommandContext(ctx, toolPath, "--dry-run", "--enable-drop-table", "--host="+host, "--port="+port, "--user="+user, "sfs")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "MYSQL_PWD="+password, "HOME=/nonexistent"}
	cmd.Stdin = bytes.NewReader(schema)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		if m := mysqlErrorPattern.FindStringSubmatch(stderr.String()); m != nil {
			return "", nil, fmt.Errorf("mysqldef dry-run failed: mysql_errno=%s", m[1])
		}
		return "", nil, fmt.Errorf("mysqldef dry-run failed (%T); raw diagnostics suppressed", err)
	}
	if stderr.Len() != 0 {
		return "", nil, errors.New("mysqldef produced unexpected diagnostics")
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
	cfg.MultiStatements = false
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
		if planHash(t,plan) != os.Getenv("MIGRATION_APPROVED_PLAN") { return errors.New("approved plan no longer matches") }
		for i, stmt := range statements {
			if _, err := conn.ExecContext(ctx,stmt); err != nil {
				return sqlError(fmt.Sprintf("DDL %d/%d; database may be partially migrated",i+1,len(statements)),err)
			}
		}
		fmt.Printf("applied_statements=%d\n",len(statements))
		_, statements, err = dryRun(ctx,host,port,user,password,schema)
		if err != nil { return err }
	}
	if len(statements) != 0 { return errors.New("schema differences remain") }
	fmt.Println("schema_diff=empty")
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr,err)
		os.Exit(1)
	}
}
