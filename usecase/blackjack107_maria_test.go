package usecase_test

import (
	"database/sql"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/infrastructure"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/go-sql-driver/mysql"
)

func TestBlackjack107MariaDB(t *testing.T) {
	dsn := os.Getenv("SFS_RACING_BLACKJACK_TEST_DSN")
	if dsn == "" {
		t.Skip("requires dedicated, empty loopback sfs_racing_p5_blackjack")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal("invalid test DSN")
	}
	host, _, err := net.SplitHostPort(cfg.Addr)
	if err != nil || cfg.Net != "tcp" || host != "127.0.0.1" || cfg.DBName != "sfs_racing_p5_blackjack" {
		t.Fatal("refusing non-fixture database")
	}
	// fixture内のセッション時刻を初回発売と揃える。馬主の凍結は
	// OpenedAtとアダプタのDB時刻の完全一致を要求する。
	week := racing.WeekStart(time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC))
	cfg.Params = map[string]string{"timestamp": strconv.FormatInt(week.Add(time.Hour).Unix(), 10)}
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal("invalid test database config")
	}
	db := sql.OpenDB(connector)
	defer db.Close()
	ctx := t.Context()
	// 空の使い捨てfixtureへの誤投入防止だけに使う固定SQL。業務クエリには追加しない。
	var occupied bool
	if err = db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM racing_master) OR EXISTS(SELECT 1 FROM fgb_accounts)
		OR EXISTS(SELECT 1 FROM fgb_receipts) OR EXISTS(SELECT 1 FROM racing_settings)`).Scan(&occupied); err != nil || occupied {
		t.Fatal("requires a fresh test schema")
	}
	master, err := racing.GenerateMasterVersion(7301, racing.V9MasterVersion)
	if err != nil {
		t.Fatal(err)
	}

	s, err := racing.GenerateScheduleVersion(ctx, master, week, 100, nil, racing.SlotScheduleVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	repo := infrastructure.NewRacingRepository(db)
	if err = repo.Initialize(ctx, master); err != nil {
		t.Fatal(err)
	}
	if err = repo.Confirm(ctx, s, time.Time{}); err != nil {
		t.Fatal(err)
	}
	usecase.ExerciseBlackjack107(t, infrastructure.NewRacingFinanceRepository(db), s)
}
