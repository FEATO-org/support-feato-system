package infrastructure

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/usecase"
	_ "github.com/go-sql-driver/mysql"
)

func TestRacingDeliveryMariaDBLease(t *testing.T) {
	dsn := os.Getenv("SFS_RACING_DELIVERY_TEST_DSN")
	if dsn == "" {
		t.Skip("dedicated delivery test DB not configured")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ctx := context.Background()
	key := "test:delivery:lease"
	_, err = db.ExecContext(ctx, `INSERT INTO racing_delivery_jobs(job_key,kind,subject,destination,status,created_us,updated_us) VALUES(?, 'result','2026-12-07/01','123','pending',1,1)`, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.ExecContext(ctx, `DELETE FROM racing_delivery_jobs WHERE job_key=?`, key) })
	repo := NewRacingDeliveryRepository(db)
	if err := repo.Reconcile(ctx, "123", "999", "234", true, true); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := repo.Claim(ctx, time.Minute, "999", "", ""); err != nil || ok {
		t.Fatalf("unrelated channel claimed the job: %t, %v", ok, err)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	jobs := make(chan usecase.RacingDeliveryJob, 2)
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			defer wg.Done()
			j, ok, e := repo.Claim(ctx, time.Minute, "123", "", "")
			if e != nil {
				errs <- e
			} else if ok {
				jobs <- j
			}
		}()
	}
	wg.Wait()
	close(jobs)
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}
	var first usecase.RacingDeliveryJob
	n := 0
	for j := range jobs {
		first = j
		n++
	}
	if n != 1 {
		t.Fatalf("claimed %d times", n)
	}
	first.SendUncertain = true
	if err = repo.Checkpoint(ctx, first); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `UPDATE racing_delivery_jobs SET lease_until_us=0 WHERE job_key=?`, key); err != nil {
		t.Fatal(err)
	}
	second, ok, err := repo.Claim(ctx, time.Minute, "123", "", "")
	if err != nil || !ok || !second.SendUncertain {
		t.Fatalf("reclaim %+v %v %v", second, ok, err)
	}
	first.SendUncertain = false
	if err = repo.Checkpoint(ctx, first); !errors.Is(err, usecase.ErrDeliveryLease) {
		t.Fatalf("stale checkpoint: %v", err)
	}
	if err = repo.Finish(ctx, second, "uncertain", 0); err != nil {
		t.Fatal(err)
	}
	if err = repo.Retry(ctx, key, "", false); !errors.Is(err, usecase.ErrFinanceState) {
		t.Fatalf("unreconciled retry: %v", err)
	}
	if err = repo.Retry(ctx, key, "987654321", false); err != nil {
		t.Fatal(err)
	}
	third, ok, err := repo.Claim(ctx, time.Minute, "123", "", "")
	if err != nil || !ok || third.MessageID != "987654321" || third.SendUncertain {
		t.Fatalf("retry %+v %v %v", third, ok, err)
	}
	roleKey := "role:1234:999:234"
	_, err = db.ExecContext(ctx, `INSERT INTO racing_delivery_jobs(job_key,kind,subject,destination,status,attempts,created_us,updated_us) VALUES(?, 'role','1234','999','pending',10,1,1)`, roleKey)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM racing_delivery_jobs WHERE job_key=?`, roleKey) })
	if _, ok, err := repo.Claim(ctx, time.Minute, "", "999", "235"); err != nil || ok {
		t.Fatalf("replacement role claimed retired job: %t, %v", ok, err)
	}
	roleJob, ok, err := repo.Claim(ctx, time.Minute, "", "999", "234")
	if err != nil || !ok {
		t.Fatalf("role claim: %t, %v", ok, err)
	}
	if err = repo.Finish(ctx, roleJob, "", 0); err != nil {
		t.Fatal(err)
	}
	var attempts int
	if err = db.QueryRowContext(ctx, `SELECT attempts FROM racing_delivery_jobs WHERE job_key=?`, roleKey).Scan(&attempts); err != nil || attempts != 0 {
		t.Fatalf("successful recurring role attempts: %d, %v", attempts, err)
	}

}
