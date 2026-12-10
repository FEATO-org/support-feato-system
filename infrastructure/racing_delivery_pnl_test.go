package infrastructure

import (
	"errors"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/usecase"
)

func TestRacingPNLPagesMariaDB(t *testing.T) {
	db := p5Database(t, "SFS_RACING_PNL_TEST_DSN")
	ctx := t.Context()
	var now int64
	if err := db.QueryRowContext(ctx, `SELECT TIMESTAMPDIFF(MICROSECOND,'1970-01-01 00:00:00',UTC_TIMESTAMP(6))`).Scan(&now); err != nil {
		t.Fatal(err)
	}
	key := "race_pnl:2026-12-07/01"
	_, err := db.ExecContext(ctx, `INSERT INTO racing_delivery_jobs(job_key,kind,subject,destination,status,lease_token,lease_until_us,created_us,updated_us) VALUES(?,'race_pnl','2026-12-07/01','123','working','token',?,?,?)`, key, now+int64(time.Minute/time.Microsecond), now, now)
	if err != nil {
		t.Fatal(err)
	}
	repo := NewRacingDeliveryRepository(db)
	j := usecase.RacingDeliveryJob{Key: key, Kind: "race_pnl", Subject: "2026-12-07/01", Destination: "123", Token: "token", Created: time.UnixMicro(now)}
	content, err := repo.PrepareRacePNLPages(ctx, j, []string{"first", "second"})
	if err != nil || content != "first" {
		t.Fatalf("prepare %q %v", content, err)
	}
	content, err = repo.PrepareRacePNLPages(ctx, j, []string{"changed"})
	if err != nil || content != "first" {
		t.Fatalf("frozen page %q %v", content, err)
	}
	pageKey := key + ":page:2"
	ready, err := racePNLPageReady(ctx, db, pageKey)
	if err != nil || ready {
		t.Fatalf("early second page %v %v", ready, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE racing_delivery_jobs SET published_us=? WHERE job_key=?`, now, key); err != nil {
		t.Fatal(err)
	}
	ready, err = racePNLPageReady(ctx, db, pageKey)
	if err != nil || !ready {
		t.Fatalf("second page %v %v", ready, err)
	}
	j.Token = "wrong"
	if _, err := repo.PrepareRacePNLPages(ctx, j, []string{"ignored"}); !errors.Is(err, usecase.ErrDeliveryLease) {
		t.Fatalf("stale lease %v", err)
	}
}
