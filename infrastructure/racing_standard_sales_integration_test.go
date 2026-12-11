package infrastructure

import (
	"database/sql"
	"errors"
	"net"
	"os"
	"strings"
	"testing"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/go-sql-driver/mysql"
)

func TestStandardProfileApprovalMariaDB(t *testing.T) {
	dsn := os.Getenv("SFS_RACING_PROFILE_TEST_DSN")
	if dsn == "" {
		t.Skip("set SFS_RACING_PROFILE_TEST_DSN to an empty isolated schema")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal("invalid profile test DSN")
	}
	host, _, err := net.SplitHostPort(cfg.Addr)
	if err != nil || (host != "127.0.0.1" && host != "::1" && host != "localhost") ||
		!strings.HasPrefix(cfg.DBName, "sfs_racing_profile_") {
		t.Fatal("profile test DSN must point to an isolated local sfs_racing_profile_ schema")
	}
	db, err := sql.Open("mysql", dsn)
	mustFinance(t, err)
	defer db.Close()
	ctx := t.Context()
	_, err = db.ExecContext(ctx, `INSERT INTO racing_settings
		(id,guild_id,channel_id,role_id,notifications,role_sync,revision,notification_since_us,updated_us)
		VALUES(1,'100','','',0,0,1,1,1)`)
	mustFinance(t, err)
	store := NewRacingFinanceRepository(db)
	store.fixtureUnmanaged = true
	actor := usecase.RacingAdminActor{GuildID: "100", UserID: "200", InteractionID: "301"}
	profile := racing.StandardProfileR2C
	digest := racing.StandardProfileDigest(profile)
	change := StandardSaleChange{Market: racing.TicketWin, Enabled: true, Profile: profile, ProfileDigest: digest}
	if err := store.ChangeStandardSale(ctx, change, actor); !errors.Is(err, usecase.ErrFinanceState) {
		t.Fatalf("unapproved profile enabled: %v", err)
	}
	invalid := StandardProfileApproval{Profile: profile, Digest: strings.Repeat("0", 64)}
	if err := store.ApproveStandardProfile(ctx, invalid, actor); !errors.Is(err, usecase.ErrFinanceState) {
		t.Fatalf("wrong profile digest approved: %v", err)
	}
	approval := StandardProfileApproval{Profile: profile, Digest: digest}
	mustFinance(t, store.ApproveStandardProfile(ctx, approval, actor))
	mustFinance(t, store.ApproveStandardProfile(ctx, approval, actor))
	actor.InteractionID = "3010"
	contract := StandardSaleChange{Market: StandardContractOnly, Enabled: true, Profile: profile, ProfileDigest: digest}
	mustFinance(t, store.ChangeStandardSale(ctx, contract, actor))
	mustFinance(t, store.Transact(ctx, func(tx usecase.RacingFinanceTx) error {
		sales, err := tx.(*racingFinanceTx).StandardSales()
		if err == nil && (sales.Profile != profile || sales.MultiWin || sales.Place || sales.Quinella || sales.Exacta) {
			t.Fatalf("single-win certified contract: %+v", sales)
		}
		return err
	}))
	actor.InteractionID = "3011"
	mustFinance(t, store.ChangeStandardSale(ctx, StandardSaleChange{Market: StandardContractOnly}, actor))
	actor.InteractionID = "302"
	mustFinance(t, store.ChangeStandardSale(ctx, change, actor))
	mustFinance(t, store.ChangeStandardSale(ctx, change, actor))
	mustFinance(t, store.Transact(ctx, func(tx usecase.RacingFinanceTx) error {
		sales, err := tx.(*racingFinanceTx).StandardSales()
		if err == nil && (!sales.MultiWin || sales.Profile != profile || sales.ProfileDigest != digest) {
			t.Fatalf("wrong approved contract: %+v", sales)
		}
		return err
	}))
	actor.InteractionID = "303"
	place := StandardSaleChange{Market: racing.TicketQuinella, Enabled: true, Profile: profile, ProfileDigest: digest}
	if err := store.ChangeStandardSale(ctx, place, actor); !errors.Is(err, usecase.ErrFinanceState) {
		t.Fatalf("prediction gate bypassed: %v", err)
	}
	place.PredictionReady = true
	mustFinance(t, store.ChangeStandardSale(ctx, place, actor))
	_, err = db.ExecContext(ctx, "DELETE FROM racing_standard_profile_approvals WHERE profile_id=?", profile)
	mustFinance(t, err)
	if err := store.Transact(ctx, func(tx usecase.RacingFinanceTx) error {
		_, err := tx.(*racingFinanceTx).StandardSales()
		return err
	}); !errors.Is(err, usecase.ErrFinanceState) {
		t.Fatalf("deleted approval left sales enabled: %v", err)
	}
	// Even an obsolete pl-1 flag without an approval can be disabled.
	actor.InteractionID = "304"
	mustFinance(t, store.ChangeStandardSale(ctx, StandardSaleChange{Market: racing.TicketWin}, actor))
	actor.InteractionID = "305"
	mustFinance(t, store.ChangeStandardSale(ctx, StandardSaleChange{Market: racing.TicketQuinella}, actor))
	actor.InteractionID = "306"
	mustFinance(t, store.ChangeStandardSale(ctx, StandardSaleChange{Market: StandardContractOnly}, actor))
	mustFinance(t, store.Transact(ctx, func(tx usecase.RacingFinanceTx) error {
		_, err := tx.(*racingFinanceTx).StandardSales()
		return err
	}))
	var count int
	mustFinance(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM racing_management_audit").Scan(&count))
	if count != 8 {
		t.Fatalf("profile approval or sales change audit missing: %d", count)
	}
}
