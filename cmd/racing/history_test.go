package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"

	"github.com/FEATO-org/support-feato-system/domain/repository"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/go-sql-driver/mysql"
)

func TestHistoryCLIValidation(t *testing.T) {
	for _, args := range []string{"history", "history delete", "history status extra", "history generate", "history generate --seed 0 --apply",
		"history generate --seed 0 --weeks -2", "history generate --seed 1 --plan-digest x",
		"history generate --seed 2 --dry-run --apply --plan-digest " + strings.Repeat("0", 64)} {
		err := run(t.Context(), strings.Fields(args), func(string) string { t.Fatal("invalid flags reached database settings"); return "" }, io.Discard, io.Discard)
		if err == nil {
			t.Fatal("unsafe invocation accepted", args)
		}
	}
	var out bytes.Buffer
	if err := run(t.Context(), []string{"history", "--help"}, nil, &out, io.Discard); err != nil || !strings.Contains(out.String(), "-plan-digest") {
		t.Fatal("missing approval usage")
	}
}

func TestHistoryCLIMariaDB(t *testing.T) {
	dsn := os.Getenv("SFS_RACING_HISTORY_CLI_TEST_DSN")
	if dsn == "" {
		t.Skip("requires a fresh local history CLI schema")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil || cfg.Net != "tcp" || !strings.HasPrefix(cfg.DBName, "sfs_racing_p5_history_cli") {
		t.Fatal("only a local sfs_racing_p5_history_cli fixture is allowed")
	}
	host, _, err := net.SplitHostPort(cfg.Addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("test DSN must use loopback")
	}
	cfg.ParseTime = false // 通常設定と同じく日付の自動変換に依存しない。
	getenv := func(k string) string {
		if k == "RACING_DB_DSN" {
			return cfg.FormatDSN()
		}
		return ""
	}
	db, err := openRacingDB(getenv)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err = db.QueryRowContext(t.Context(), "SELECT (SELECT COUNT(*) FROM racing_master)+(SELECT COUNT(*) FROM racing_backfill_batches)").Scan(&n); err != nil || n != 0 {
		t.Fatal("history CLI fixture must be empty")
	}
	invoke := func(args string, want error, out any) {
		t.Helper()
		var data bytes.Buffer
		err := run(t.Context(), strings.Fields(args), getenv, &data, io.Discard)
		if !errors.Is(err, want) {
			t.Fatalf("unexpected CLI result: %v", err)
		}
		if out != nil {
			if err = json.Unmarshal(data.Bytes(), out); err != nil {
				t.Fatal(err)
			}
			for _, label := range []string{"Seed", "Abilities", "Traits", "Input\"", "Snapshot", "Probability"} {
				if strings.Contains(data.String(), label) {
					t.Fatal("report includes private inputs", label)
				}
			}
		}
	}
	invoke("history generate --seed 0 --before 2024-01-01", repository.ErrRacingMasterMissing, nil)
	invoke("init --seed 7301", nil, nil)
	if err = run(t.Context(), strings.Fields("history generate --seed 0"), getenv, io.Discard, io.Discard); err == nil {
		t.Fatal("inferred a boundary on an empty calendar")
	}
	args := "history generate --before 2024-01-01 --seed 0"
	var dry, applied, replay usecase.RacingHistoryReport
	var receipts []usecase.RacingHistoryReceipt
	invoke(args, nil, &dry)
	invoke("history status", nil, &receipts)
	if len(receipts) != 0 || dry.Weeks != 52 || dry.Action != "dry-run" || dry.Slots != 728 || len(dry.PlanDigest) != 64 {
		t.Fatal("unsafe defaults")
	}
	args += " --weeks 1"
	invoke(args+" --dry-run", nil, &dry)
	invoke(args+" --apply --plan-digest "+strings.Repeat("0", 64), usecase.ErrHistoryChanged, nil)
	invoke("history status", nil, &receipts)
	if len(receipts) != 0 {
		t.Fatal("unapproved write")
	}
	apply := args + " --apply --plan-digest " + dry.PlanDigest
	invoke(apply, nil, &applied)
	invoke(apply, nil, &replay)
	invoke("history status", nil, &receipts)
	if applied.Action != "published" || replay.Action != "already-published" || len(receipts) != 1 || receipts[0].PlanDigest != dry.PlanDigest ||
		receipts[0].ImportedAt.IsZero() || !receipts[0].ImportedAt.Equal(applied.ImportedAt) || !replay.ImportedAt.Equal(applied.ImportedAt) {
		t.Fatal("status, atomic publication or retry failed")
	}
	invoke("schedule --week 2023-12-25 --seed 7", repository.ErrRacingWeekExists, nil)
	invoke("schedule --week 2024-01-01 --seed 7", nil, nil)
	if err = db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM racing_schedules").Scan(&n); err != nil || n != 1 {
		t.Fatal("backfill became a real program")
	}
}
