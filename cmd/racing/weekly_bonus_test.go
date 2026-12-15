package main

import (
	"bytes"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/infrastructure"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/go-sql-driver/mysql"
)

func TestWeeklyBonusCLIGatesBeforeDB(t *testing.T) {
	args := []string{"operations", "weekly-bonus", "-week", "2027-01-04", "-guild", "102", "-actor", "103", "-request", "104"}
	for _, flags := range [][]string{{"-apply"}, {"-apply", "-reviewed-sha", "unknown"}, {"-reviewed-sha", usecase.WeeklyBonusReviewSHA}} {
		getenv := func(string) string { t.Fatal("missing approval reached the database"); return "" }
		if err := run(t.Context(), append(args, flags...), getenv, io.Discard, io.Discard); err == nil {
			t.Fatal("incomplete approval accepted")
		}
	}
}

func TestWeeklyBonusCLIMariaDB(t *testing.T) {
	dsn := os.Getenv("SFS_RACING_BONUS_CLI_TEST_DSN")
	if dsn == "" {
		t.Skip("set SFS_RACING_BONUS_CLI_TEST_DSN to an empty disposable local schema")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil || cfg.Net != "tcp" || cfg.DBName != "sfs_racing_p5_bonus_cli" {
		t.Fatal("invalid weekly bonus test schema")
	}
	host, _, err := net.SplitHostPort(cfg.Addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("loopback only")
	}
	ctx := t.Context()
	getenv := func(k string) string {
		if k == "RACING_DB_DSN" {
			return dsn
		}
		return ""
	}
	db, err := openRacingDB(getenv)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRowContext(ctx, "SELECT (SELECT COUNT(*) FROM racing_master)+(SELECT COUNT(*) FROM racing_settings)+(SELECT COUNT(*) FROM fgb_receipts)").Scan(&count); err != nil || count != 0 {
		t.Fatal("empty schema required")
	}
	master, err := racing.GenerateMasterVersion(7301, racing.V9MasterVersion)
	if err != nil {
		t.Fatal(err)
	}
	week := racing.WeekStart(time.Now()).AddDate(0, 0, 14)
	schedule, err := racing.GenerateScheduleVersion(ctx, master, week, 120, nil, racing.SlotScheduleVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	base := infrastructure.NewRacingRepository(db)
	if err := base.Initialize(ctx, master); err != nil {
		t.Fatal(err)
	}
	if err := base.Confirm(ctx, schedule, time.Time{}); err != nil {
		t.Fatal(err)
	}
	store := infrastructure.NewRacingFinanceRepository(db)
	if err := store.SaveRacingSettings(ctx, usecase.RacingSettings{GuildID: "102"}, usecase.RacingAdminActor{GuildID: "102", UserID: "103", InteractionID: "100"}); err != nil {
		t.Fatal(err)
	}
	key := week.Format("2006-01-02")
	args := []string{"operations", "weekly-bonus", "-week", key, "-guild", "102", "-actor", "103", "-request", "104", "-apply", "-reviewed-sha", usecase.WeeklyBonusReviewSHA}
	for range 2 {
		var out bytes.Buffer
		if err := run(ctx, args, getenv, &out, io.Discard); err != nil || !strings.Contains(out.String(), key) {
			t.Fatal("CLI activation/replay failed", err)
		}
	}
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM racing_management_audit WHERE operation='weekly_bonus'").Scan(&count); err != nil || count != 1 {
		t.Fatal("wrong number of approvals")
	}
	if err := run(ctx, []string{"finance", "audit"}, getenv, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
}
