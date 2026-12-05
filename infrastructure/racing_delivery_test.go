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

func TestRacingWeeklyPagesMariaDB(t *testing.T) {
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
	key := "test:weekly:pages"
	_, err = db.ExecContext(ctx, `INSERT INTO racing_delivery_jobs(job_key,kind,subject,destination,status,lease_token,lease_until_us,created_us,updated_us) VALUES(?,'weekly','2026-12-07','123','working','test-token',9223372036854775807,1,1)`, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM racing_weekly_delivery_pages WHERE job_key IN (?,?)`, key, key+":page:2")
		_, _ = db.ExecContext(ctx, `DELETE FROM racing_delivery_jobs WHERE job_key IN (?,?)`, key, key+":page:2")
	})
	repo := NewRacingDeliveryRepository(db)
	job := usecase.RacingDeliveryJob{Key: key, Kind: "weekly", Subject: "2026-12-07", Destination: "123", Token: "test-token", Created: time.UnixMicro(1)}
	body, err := repo.PrepareWeeklyPages(ctx, job, []string{"first", "second"})
	if err != nil || body != "first" {
		t.Fatalf("prepare %q %v", body, err)
	}
	body, err = repo.PrepareWeeklyPages(ctx, job, []string{"changed"})
	if err != nil || body != "first" {
		t.Fatalf("snapshot changed: %q %v", body, err)
	}
	page, found, err := repo.WeeklyPage(ctx, key+":page:2")
	if err != nil || !found || page != "second" {
		t.Fatalf("page %q %v %v", page, found, err)
	}
	var kind, subject, destination string
	if err := db.QueryRowContext(ctx, `SELECT kind,subject,destination FROM racing_delivery_jobs WHERE job_key=?`, key+":page:2").Scan(&kind, &subject, &destination); err != nil || kind != "weekly_page" || subject != job.Subject || destination != job.Destination {
		t.Fatalf("page route %q %q %q: %v", kind, subject, destination, err)
	}
	job.Token = "stale"
	if _, err = repo.PrepareWeeklyPages(ctx, job, []string{"stale"}); !errors.Is(err, usecase.ErrDeliveryLease) {
		t.Fatalf("stale lease: %v", err)
	}
}

// Uses a separate, empty pre-migrated local schema; no production DB is accepted.
func TestRacingReminderMariaDB(t *testing.T) {
	db := p5Database(t, "SFS_RACING_REMINDER_TEST_DSN")
	ctx := t.Context()
	if p5Count(t, db, `SELECT COUNT(*) FROM racing_settings`) != 0 {
		t.Fatal("reminder fixture settings must be empty")
	}
	var now int64
	if err := db.QueryRowContext(ctx, `SELECT TIMESTAMPDIFF(MICROSECOND,'1970-01-01 00:00:00',UTC_TIMESTAMP(6))`).Scan(&now); err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM racing_delivery_jobs WHERE job_key LIKE 'reminder:2026-12-07/%' OR job_key LIKE 'open:2026-12-07/%' OR job_key LIKE 'result:2026-12-07/%' OR subject='2026-12-07'`)
		_, _ = db.ExecContext(context.Background(), `DELETE FROM racing_finance_races WHERE week_start='2026-12-07'`)
		_, _ = db.ExecContext(context.Background(), `DELETE FROM racing_schedules WHERE week_start='2026-12-07'`)
		_, _ = db.ExecContext(context.Background(), `DELETE FROM racing_operations WHERE id=1`)
		_, _ = db.ExecContext(context.Background(), `DELETE FROM racing_settings WHERE id=1`)
		_, _ = db.ExecContext(context.Background(), `DELETE FROM racing_master WHERE id=1`)
	})
	exec(`INSERT INTO racing_master(id,generation_version,generation_seed,snapshot) VALUES(1,'test',1,'{}')`)
	exec(`INSERT INTO racing_schedules(week_start,master_id,generation_version,generation_seed,snapshot) VALUES('2026-12-07',1,'test',1,'{}')`)
	exec(`INSERT INTO racing_operations(id,first_week,activated_us) VALUES(1,'2026-12-07',?)`, now-int64(time.Hour/time.Microsecond))
	exec(`INSERT INTO racing_settings(id,guild_id,channel_id,role_id,notifications,role_sync,revision,updated_us) VALUES(1,'999','123','234',1,0,1,?)`, now-int64(time.Hour/time.Microsecond))
	insertRace := func(id string, slot int, scheduled, opened int64) {
		exec(`INSERT INTO racing_finance_races(id,week_start,slot,scheduled_us,opened_us,actual_start_us,settled_us,state,schedule_version,cancellation_reason) VALUES(?,'2026-12-07',?,?,?,0,0,'BettingOpen','test','')`, id, slot, scheduled, opened)
	}
	minute := int64(time.Minute / time.Microsecond)
	insertRace("2026-12-07/01", 1, now+10*minute, now-40*minute)
	insertRace("2026-12-07/02", 2, now+10*minute, now-minute)
	insertRace("2026-12-07/03", 3, now+36*minute, now-40*minute)
	insertRace("2026-12-07/04", 4, now+4*minute, now-40*minute)
	repo := NewRacingDeliveryRepository(db)
	if err := repo.Reconcile(ctx, "123", "999", "234", true, false); err != nil {
		t.Fatal(err)
	}
	if count := p5Count(t, db, `SELECT COUNT(*) FROM racing_delivery_jobs WHERE kind='reminder'`); count != 2 {
		t.Fatalf("reminders=%d", count)
	}
	job := usecase.RacingDeliveryJob{Subject: "2026-12-07/01", Destination: "123", Created: time.UnixMicro(now)}
	if ok, err := repo.ReminderEligible(ctx, job); err != nil || !ok {
		t.Fatalf("due eligibility=%v err=%v", ok, err)
	}
	job.Subject = "2026-12-07/03"
	if ok, err := repo.ReminderEligible(ctx, job); err != nil || ok {
		t.Fatalf("early eligibility=%v err=%v", ok, err)
	}
	// A role-only edit must preserve already queued notifications.
	exec(`UPDATE racing_settings SET notification_since_us=updated_us,updated_us=?,role_id='300' WHERE id=1`, now+minute)
	job.Subject = "2026-12-07/01"
	if ok, err := repo.ReminderEligible(ctx, job); err != nil || !ok {
		t.Fatalf("role edit discarded reminder: %v, %v", ok, err)
	}
	// A cancellation committed after an actual notification edit belongs to
	// the new route even if the scheduled start predated that edit.
	exec(`UPDATE racing_settings SET notification_since_us=?,channel_id='124' WHERE id=1`, now-minute)
	exec(`UPDATE racing_finance_races SET state='Cancelled',scheduled_us=?,result_ready_us=? WHERE id='2026-12-07/04'`, now-2*minute, now)
	if err := repo.Reconcile(ctx, "124", "999", "", true, false); err != nil {
		t.Fatal(err)
	}
	if count := p5Count(t, db, `SELECT COUNT(*) FROM racing_delivery_jobs WHERE kind='result' AND subject='2026-12-07/04' AND destination='124'`); count != 1 {
		t.Fatalf("result jobs for current channel: %d", count)
	}
	exec(`UPDATE racing_settings SET channel_id='123' WHERE id=1`)
	exec(`UPDATE racing_operations SET suspended_us=? WHERE id=1`, now)
	job.Subject = "2026-12-07/01"
	if ok, err := repo.ReminderEligible(ctx, job); err != nil || ok {
		t.Fatalf("suspended eligibility=%v err=%v", ok, err)
	}
}
