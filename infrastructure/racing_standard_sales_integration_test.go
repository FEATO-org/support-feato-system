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
	store.standardManifest = []racing.StandardRelease{{Profile: racing.StandardProfileR2C,
		Digest: racing.StandardProfileDigest(racing.StandardProfileR2C), State: racing.StandardApproved,
		Default: true, Place: true, Quinella: true, Exacta: true}}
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

func TestStandardBatchMariaDB(t *testing.T) {
	dsn := os.Getenv("SFS_RACING_BATCH_TEST_DSN")
	if dsn == "" {
		t.Skip("set SFS_RACING_BATCH_TEST_DSN to an empty isolated schema")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal("invalid batch test DSN")
	}
	host, _, err := net.SplitHostPort(cfg.Addr)
	if err != nil || (host != "127.0.0.1" && host != "::1" && host != "localhost") ||
		!strings.HasPrefix(cfg.DBName, "sfs_racing_batch_") {
		t.Fatal("batch test requires an isolated local sfs_racing_batch_ schema")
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
	enable := usecase.RacingAdminActor{GuildID: "100", UserID: "200", InteractionID: "10001"}

	// The production manifest supports all approved markets without an
	// existing guild approval; preview itself must not change sales.
	launch, err := store.PreviewStandardAdmin(ctx, "100", "enable")
	mustFinance(t, err)
	if launch.Release.Profile != "r4x1-b-v1" || launch.ApprovedForGuild ||
		!launch.After.MultiWin || !launch.After.Place || !launch.After.Quinella || !launch.After.Exacta ||
		launch.Before != (racing.StandardSales{}) {
		t.Fatalf("unexpected production launch plan: %+v", launch)
	}

	// Simulate an already enabled staged release, then upgrade its sales
	// with the same profile/digest and the existing guild approval.
	staged := launch.Release
	staged.Quinella, staged.Exacta = false, false
	store.standardManifest = []racing.StandardRelease{staged}
	stageActor := enable
	stageActor.InteractionID = "10010"
	stagePlan, err := store.PreviewStandardAdmin(ctx, "100", "enable")
	mustFinance(t, err)
	if stagePlan.After.Quinella || stagePlan.After.Exacta {
		t.Fatalf("staged markets unexpectedly enabled: %+v", stagePlan)
	}
	_, err = store.ApplyStandardAdmin(ctx, stagePlan, stageActor)
	mustFinance(t, err)
	store.standardManifest = nil
	upgradeActor := enable
	upgradeActor.InteractionID = "10011"
	upgrade, err := store.PreviewStandardAdmin(ctx, "100", "enable")
	mustFinance(t, err)
	if !upgrade.ApprovedForGuild || upgrade.Before != stagePlan.After ||
		upgrade.After != launch.After {
		t.Fatalf("unexpected upgrade plan: %+v", upgrade)
	}
	_, err = store.ApplyStandardAdmin(ctx, upgrade, upgradeActor)
	mustFinance(t, err)
	mustFinance(t, store.Transact(ctx, func(tx usecase.RacingFinanceTx) error {
		sales, err := tx.(*racingFinanceTx).StandardSales()
		if err == nil && sales != launch.After {
			t.Fatalf("upgraded sales differ: %+v", sales)
		}
		return err
	}))
	offActor := enable
	offActor.InteractionID = "10012"
	offPlan, err := store.PreviewStandardAdmin(ctx, "100", "disable")
	mustFinance(t, err)
	_, err = store.ApplyStandardAdmin(ctx, offPlan, offActor)
	mustFinance(t, err)

	// Keep the unapproved-profile regression independent of the live manifest.
	store.standardManifest = []racing.StandardRelease{}
	_, err = store.PreviewStandardAdmin(ctx, "100", "enable")
	expectFinance(t, err, usecase.ErrNoApprovedStandardProfile)
	digest := racing.StandardProfileDigest(racing.StandardProfileR2C)
	err = store.ApproveStandardProfile(ctx, StandardProfileApproval{racing.StandardProfileR2C, digest}, enable)
	expectFinance(t, err, usecase.ErrFinanceState)
	err = store.ChangeStandardSale(ctx, StandardSaleChange{Market: StandardContractOnly, Enabled: true, Profile: racing.StandardProfileR2C, ProfileDigest: digest}, enable)
	expectFinance(t, err, usecase.ErrFinanceState)

	store.standardManifest = []racing.StandardRelease{{
		Profile: racing.StandardProfileR2C, Digest: digest, State: racing.StandardApproved,
		Default: true, Place: true, Quinella: true,
	}}
	plan, err := store.PreviewStandardAdmin(ctx, "100", "enable")
	mustFinance(t, err)
	if !plan.After.MultiWin || !plan.After.Place || !plan.After.Quinella || plan.After.Exacta {
		t.Fatalf("wrong plan with unapproved exacta: %+v", plan)
	}
	_, err = store.PreviewStandardAdmin(ctx, "101", "enable")
	expectFinance(t, err, usecase.ErrFinanceState)
	changed := plan
	changed.After.Exacta = true
	_, err = store.ApplyStandardAdmin(ctx, changed, enable)
	expectFinance(t, err, usecase.ErrFinanceConflict)

	_, err = db.ExecContext(ctx, `CREATE TRIGGER fail_racing_batch BEFORE INSERT ON racing_management_audit
		FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fixture batch audit failure'`)
	mustFinance(t, err)
	if _, err := store.ApplyStandardAdmin(ctx, plan, enable); err == nil {
		t.Fatal("injected audit failure committed")
	}
	_, err = db.ExecContext(ctx, "DROP TRIGGER fail_racing_batch")
	mustFinance(t, err)
	retry, err := store.PreviewStandardAdmin(ctx, "100", "enable")
	mustFinance(t, err)
	if retry != plan {
		t.Fatal("approval or settings survived rollback")
	}
	_, err = store.ApplyStandardAdmin(ctx, plan, enable)
	mustFinance(t, err)
	_, err = store.ApplyStandardAdmin(ctx, changed, enable)
	expectFinance(t, err, usecase.ErrFinanceConflict)

	disable := usecase.RacingAdminActor{GuildID: "100", UserID: "200", InteractionID: "10002"}
	off, err := store.PreviewStandardAdmin(ctx, "100", "disable")
	mustFinance(t, err)
	_, err = store.ApplyStandardAdmin(ctx, off, disable)
	mustFinance(t, err)
	replay, err := store.ApplyStandardAdmin(ctx, plan, enable)
	mustFinance(t, err)
	if replay != plan {
		t.Fatal("retry returned a different result")
	}
	status, err := store.PreviewStandardAdmin(ctx, "100", "status")
	mustFinance(t, err)
	if status.Before != (racing.StandardSales{}) {
		t.Fatalf("old interaction re-enabled the contract: %+v", status)
	}
	enable.InteractionID = "10003"
	_, err = store.ApplyStandardAdmin(ctx, plan, enable)
	expectFinance(t, err, usecase.ErrFinanceConflict)
	newPlan, err := store.PreviewStandardAdmin(ctx, "100", "enable")
	mustFinance(t, err)
	store.standardManifest[0].Exacta = true
	_, err = store.ApplyStandardAdmin(ctx, newPlan, enable)
	expectFinance(t, err, usecase.ErrFinanceConflict)
	newPlan, err = store.PreviewStandardAdmin(ctx, "100", "enable")
	mustFinance(t, err)
	if !newPlan.After.Quinella || !newPlan.After.Exacta {
		t.Fatalf("updated adoption boundaries differ: %+v", newPlan)
	}
	_, err = store.ApplyStandardAdmin(ctx, newPlan, enable)
	mustFinance(t, err)
}
