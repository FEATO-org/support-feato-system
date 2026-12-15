package infrastructure

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/usecase"
)

func TestRacingDeliveryLifecycleMariaDB(t *testing.T) {
	db := p5Database(t, "SFS_RACING_LIFECYCLE_TEST_DSN")
	ctx := t.Context()
	repo := NewRacingDeliveryRepository(db)
	clock, err := racingDatabaseTime(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	now := clock.UnixMicro()
	minute := racingMicrosPerMinute
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// Leave enough space around the real DB clock for Reconcile/Claim. Exact
	// boundaries below pass a fixed DB timestamp to the same gate used by Claim.
	exec(`INSERT INTO racing_master(id,generation_version,generation_seed,snapshot) VALUES (1,'test',1,'{}')`)
	exec(`INSERT INTO racing_schedules(week_start,master_id,generation_version,generation_seed,snapshot)
		VALUES ('2026-12-07',1,'test',1,'{}'),('2026-12-14',1,'test',1,'{}')`)
	exec(`INSERT INTO racing_operations(id,first_week,first_slot,activated_us) VALUES(1,'2026-12-07',14,?)`, now-60*minute)
	exec(`INSERT INTO racing_settings(id,guild_id,channel_id,role_id,notifications,role_sync,revision,updated_us)
		VALUES(1,'999','123','234',1,0,1,?)`, now-60*minute)
	const previous = "2026-12-07/14"
	const current = "2026-12-14/02"
	exec(`INSERT INTO racing_finance_races(id,week_start,slot,scheduled_us,opened_us,result_ready_us,actual_start_us,settled_us,state,
			pre_activation_skip,schedule_version,frozen,result,cancellation_reason)
		VALUES (?,'2026-12-07',14,?,?,?,?,?,'Refunded',0,'test','{}','{}','test'),
			('2026-12-14/01','2026-12-14',1,?,0,0,0,0,'Cancelled',1,'test','{}','{}','test'),
			(?,'2026-12-14',2,?,?,0,0,0,'BettingOpen',0,'test','{}','{}','')`,
		previous, now-10*minute, now-40*minute, now-8*minute, 0, now-6*minute, now-8*minute, current, now+20*minute, now-6*minute)
	const openKey = "open:" + current + ":123"
	const resultKey = "result:" + previous + ":123"
	exec(`INSERT INTO racing_delivery_jobs(job_key,kind,subject,destination,status,message_id,stage,created_us,updated_us)
		VALUES (?,'open',?,'123','pending','',0,?,?), (?,'result',?,'123','done','555',6,?,?)`,
		openKey, current, now-6*minute, now-6*minute, resultKey, previous, now-8*minute, now-8*minute)

	open := usecase.RacingDeliveryJob{Key: openKey, Kind: "open", Subject: current, Destination: "123", Created: financeTime(now - 6*minute)}
	expect := func(job usecase.RacingDeliveryJob, at int64, want error) {
		t.Helper()
		_, err := repo.raceNoticeGate(ctx, db, job, "999", at)
		if !errors.Is(err, want) {
			t.Fatalf("gate %s at offset %s: %v; want %v", job.Key, time.Duration(at-now)*time.Microsecond, err, want)
		}
	}
	expect(open, now, usecase.ErrDeliveryWaiting)
	// 同じ宛先でも、通知再開前に結果が確定し配送ジョブも作られた場合は
	// 照合対象外。前競走の返還時刻から5分は短縮しない。
	exec(`UPDATE racing_settings SET notification_since_us=? WHERE id=1`, now-7*minute)
	expect(open, now-minute-1, usecase.ErrDeliveryWaiting)
	expect(open, now-minute, nil)
	exec(`UPDATE racing_settings SET notification_since_us=0 WHERE id=1`)
	if _, ok, err := repo.Claim(ctx, time.Minute, "123", "", ""); err != nil || ok {
		t.Fatalf("unproven legacy result allowed an open claim: %v %v", ok, err)
	}
	var attempts int
	var outcome string
	if err := db.QueryRowContext(ctx, `SELECT attempts,last_error FROM racing_delivery_jobs WHERE job_key=?`, openKey).Scan(&attempts, &outcome); err != nil || attempts != 0 || outcome != "dependency_wait" {
		t.Fatalf("dependency spent an attempt: %d %s %v", attempts, outcome, err)
	}
	// Failed/uncertain prior publication is still required; a persisted
	// timestamp only appears when the final write succeeds.
	exec(`UPDATE racing_delivery_jobs SET status='failed',last_error='uncertain',send_uncertain=1 WHERE job_key=?`, resultKey)
	expect(open, now, usecase.ErrDeliveryWaiting)
	exec(`UPDATE racing_delivery_jobs SET status='pending',last_error='',send_uncertain=0 WHERE job_key=?`, resultKey)
	result, ok, err := repo.Claim(ctx, time.Minute, "123", "", "")
	if err != nil || !ok || result.Key != resultKey {
		t.Fatalf("result claim: %+v %v %v", result, ok, err)
	}
	result.ResultPublished = true
	if err := repo.Checkpoint(ctx, result); err != nil {
		t.Fatal(err)
	}
	// 最終編集を保存しても、リースを終了する前に別 worker が先行しない。
	expect(open, now+minute, usecase.ErrDeliveryWaiting)
	exec(`INSERT INTO racing_pnl_settings(id,enabled,enabled_since_us) VALUES(1,1,?)`, now-60*minute)
	pnl := usecase.RacingDeliveryJob{Kind: "race_pnl", Subject: previous, Destination: "123"}
	if eligible, err := repo.RacePNLEligible(ctx, pnl, "999"); err != nil || eligible {
		t.Fatalf("unfinished result allowed public report: %v %v", eligible, err)
	}
	if err := repo.Finish(ctx, result, "", 0); err != nil {
		t.Fatal(err)
	}
	if eligible, err := repo.RacePNLEligible(ctx, pnl, "999"); err != nil || !eligible {
		t.Fatalf("finished result blocked public report: %v %v", eligible, err)
	}
	exec(`UPDATE racing_pnl_settings SET enabled=0 WHERE id=1`)
	var proof int64
	if err := db.QueryRowContext(ctx, `SELECT published_us FROM racing_delivery_jobs WHERE job_key=?`, resultKey).Scan(&proof); err != nil || proof < now {
		t.Fatalf("missing finished proof: %d %v", proof, err)
	}
	expect(open, proof, nil)
	for _, invalid := range []string{"status='failed'", "send_uncertain=1", "message_id=''", "last_error='permission'", "lease_token='busy'", "lease_until_us=1", "published_us=1"} {
		exec(`UPDATE racing_delivery_jobs SET `+invalid+` WHERE job_key=?`, resultKey)
		expect(open, proof, usecase.ErrDeliveryWaiting)
		exec(`UPDATE racing_delivery_jobs SET status='done',send_uncertain=0,message_id='555',last_error='',
			lease_token='',lease_until_us=0,published_us=? WHERE job_key=?`, proof, resultKey)
	}

	// Make settlement the later baseline and verify before, at and after five minutes.
	exec(`UPDATE racing_delivery_jobs SET published_us=? WHERE job_key=?`, now-minute, resultKey)
	exec(`UPDATE racing_finance_races SET settled_us=? WHERE id=?`, now, previous)
	expect(open, now+5*minute-1_000_000, usecase.ErrDeliveryWaiting)
	expect(open, now+5*minute, nil)
	expect(open, now+5*minute+1_000_000, nil)
	exec(`UPDATE racing_finance_races SET settled_us=0 WHERE id=?`, previous)
	expect(open, now+6*minute, usecase.ErrDeliveryWaiting)
	exec(`UPDATE racing_finance_races SET settled_us=? WHERE id=?`, now, previous)
	// Explicit PnL epoch covers the prior opening. Publication is the later
	// baseline here, and a restart reuses the same bound.
	exec(`UPDATE racing_pnl_settings SET enabled=1 WHERE id=1`)
	exec(`INSERT INTO racing_dm_delivery_jobs(race_id,discord_id,status,created_us,updated_us) VALUES(?,'111','pending',?,?)`, previous, now, now)
	exec(`UPDATE racing_delivery_jobs SET published_us=? WHERE job_key=?`, now+6*minute, resultKey)
	expect(open, now+7*minute-1_000_000, usecase.ErrDeliveryWaiting)
	repo = NewRacingDeliveryRepository(db)
	expect(open, now+7*minute, nil)
	expect(open, now+7*minute+1_000_000, nil)
	reportKey := "race_pnl:" + previous
	exec(`INSERT INTO racing_delivery_jobs(job_key,kind,subject,destination,status,message_id,published_us,created_us,updated_us)
		VALUES (?,'race_pnl',?,'123','done','321',?,?,?)`, reportKey, previous, now+6*minute, now, now)
	exec(`INSERT INTO racing_pnl_delivery_pages(job_key,root_key,page_no,page_count,content) VALUES (?,?,1,2,'first'),(?,?,2,2,'last')`,
		reportKey, reportKey, reportKey+":page:2", reportKey)
	exec(`INSERT INTO racing_delivery_jobs(job_key,kind,subject,destination,status,created_us,updated_us)
		VALUES (?,'race_pnl_page',?,'123','failed',?,?)`, reportKey+":page:2", previous, now, now)
	expect(open, now+7*minute-1, usecase.ErrDeliveryWaiting)
	expect(open, now+7*minute, nil)
	exec(`UPDATE racing_delivery_jobs SET status='done',message_id='322',published_us=? WHERE job_key=?`, now+6*minute+1, reportKey+":page:2")
	expect(open, now+6*minute+1, nil)
	exec(`DELETE FROM racing_pnl_delivery_pages WHERE root_key=?`, reportKey)
	exec(`DELETE FROM racing_delivery_jobs WHERE job_key IN (?,?)`, reportKey, reportKey+":page:2")
	exec(`UPDATE racing_pnl_settings SET enabled=0 WHERE id=1`)
	expect(open, now+6*minute, nil)
	expect(open, now+15*minute, usecase.ErrDeliveryDeadline)

	exec(`UPDATE racing_finance_races SET state='BettingClosed',scheduled_us=? WHERE id=?`, now+2*minute, current)
	if err := repo.Reconcile(ctx, "123", "999", "", true, false); err != nil {
		t.Fatal(err)
	}
	closeJob, ok, err := repo.Claim(ctx, time.Minute, "123", "", "")
	if err != nil || !ok || closeJob.Key != "close:"+current {
		t.Fatalf("close claim: %+v %v %v", closeJob, ok, err)
	}
	expect(closeJob, now-3*minute-1, usecase.ErrDeliveryOutOfScope)
	expect(closeJob, now-3*minute, nil)
	expect(closeJob, now+2*minute-1, nil)
	expect(closeJob, now+2*minute, usecase.ErrDeliveryDeadline)
	exec(`UPDATE racing_finance_races SET actual_start_us=? WHERE id=?`, now, current)
	expect(closeJob, now, usecase.ErrDeliveryOutOfScope)
	exec(`UPDATE racing_finance_races SET actual_start_us=0 WHERE id=?`, current)
	exec(`UPDATE racing_settings SET channel_id='124',notification_since_us=? WHERE id=1`, now)
	if err := repo.Reconcile(ctx, "124", "999", "", true, false); err != nil {
		t.Fatal(err)
	}
	if count := p5Count(t, db, `SELECT COUNT(*) FROM racing_delivery_jobs WHERE kind='close'`); count != 1 {
		t.Fatalf("change of destination duplicated close job: %d", count)
	}
	expect(closeJob, now, usecase.ErrDeliveryOutOfScope)

	// Many lexically earlier dependent pages must not starve page 2.
	exec(`UPDATE racing_delivery_jobs SET status='done' WHERE destination='123'`)
	root := usecase.RacingDeliveryJob{Key: "race_pnl:" + previous, Kind: "race_pnl", Subject: previous,
		Destination: "123", Token: "pnl-root-test", Created: clock, MessageID: "654"}
	exec(`INSERT INTO racing_delivery_jobs(job_key,kind,subject,destination,status,lease_token,lease_until_us,created_us,updated_us)
		VALUES (?,'race_pnl',?,'123','working',?,?,?,?)`, root.Key, previous, root.Token, now+minute, now, now)
	pages := make([]string, 40)
	for n := range pages {
		pages[n] = fmt.Sprintf("固定ページ %d", n+1)
	}
	if _, err := repo.PrepareRacePNLPages(ctx, root, pages); err != nil {
		t.Fatal(err)
	}
	root.NoticePublished = true
	if err := repo.Checkpoint(ctx, root); err != nil {
		t.Fatal(err)
	}
	if err := repo.Finish(ctx, root, "", 0); err != nil {
		t.Fatal(err)
	}
	for n := 2; n <= len(pages); n++ {
		job, ok, err := repo.Claim(ctx, time.Minute, "123", "", "")
		if want := fmt.Sprintf("%s:page:%d", root.Key, n); err != nil || !ok || job.Key != want {
			t.Fatalf("ordered page claim: %s, %v, %v; want %s", job.Key, ok, err, want)
		}
		if _, ok, err := NewRacingDeliveryRepository(db).Claim(ctx, time.Minute, "123", "", ""); err != nil || ok {
			t.Fatalf("a second worker bypassed in-flight page %d: %t, %v", n, ok, err)
		}
		job.MessageID = fmt.Sprint(1000 + n)
		job.NoticePublished = true
		if err := repo.Checkpoint(ctx, job); err != nil {
			t.Fatal(err)
		}
		if err := repo.Finish(ctx, job, "", 0); err != nil {
			t.Fatal(err)
		}
	}

}
