package infrastructure

import (
	"errors"
	"strings"
	"testing"

	"github.com/FEATO-org/support-feato-system/usecase"
)

func TestRacingNoticeDiagnosticsMariaDB(t *testing.T) {
	db := p5Database(t, "SFS_RACING_DIAGNOSTICS_TEST_DSN")
	ctx := t.Context()
	repo := NewRacingDeliveryRepository(db)
	clock, err := racingDatabaseTime(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	now, minute := clock.UnixMicro(), racingMicrosPerMinute
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO racing_master(id,generation_version,generation_seed,snapshot) VALUES (1,'test',1,'{}')`)
	exec(`INSERT INTO racing_schedules(week_start,master_id,generation_version,generation_seed,snapshot) VALUES ('2026-12-07',1,'test',1,'{}')`)
	exec(`INSERT INTO racing_operations(id,first_week,first_slot,activated_us) VALUES(1,'2026-12-07',1,?)`, now-60*minute)
	exec(`INSERT INTO racing_settings(id,guild_id,channel_id,role_id,notifications,role_sync,revision,updated_us) VALUES(1,'999','123','234',1,0,1,?)`, now-60*minute)
	exec(`INSERT INTO racing_finance_races(id,week_start,slot,scheduled_us,opened_us,result_ready_us,actual_start_us,settled_us,state,pre_activation_skip,schedule_version,frozen,result,cancellation_reason)
		VALUES ('2026-12-07/01','2026-12-07',1,?,?,?,?,?,'Refunded',0,'test','{}','{}','test'),
		('2026-12-07/02','2026-12-07',2,?,?,0,0,0,'BettingOpen',0,'test','{}','{}','')`,
		now-20*minute, now-30*minute, now-18*minute, 0, now-17*minute, now+40*minute, now-10*minute)
	exec(`INSERT INTO racing_delivery_jobs(job_key,kind,subject,destination,status,message_id,created_us,updated_us,due_us)
		VALUES ('result:2026-12-07/01:123','result','2026-12-07/01','123','done','555',?,?,0),
		('open:2026-12-07/02:123','open','2026-12-07/02','123','done','556',?,?,0),
		('reminder:2026-12-07/02','reminder','2026-12-07/02','123','pending','',?,?,?)`,
		now-18*minute, now-17*minute, now-10*minute, now-10*minute, now-10*minute, now-10*minute, now+5*minute)
	job := usecase.RacingDeliveryJob{Key: "reminder:2026-12-07/02", Kind: "reminder", Subject: "2026-12-07/02", Destination: "123", Created: financeTime(now - 10*minute)}
	check := func(reason, recovery string) {
		t.Helper()
		var detail racingNoticeDetail
		_, err := repo.raceNoticeGateDetail(ctx, db, job, "999", now, &detail)
		if !errors.Is(err, usecase.ErrDeliveryWaiting) || detail.reason != reason || (recovery != "" && detail.recovery != recovery) || detail.previous != "2026-12-07/01" {
			t.Fatalf("detail=%+v err=%v, want %s/%s", detail, err, reason, recovery)
		}
	}
	check("previous_result_unproven", "message_verification_needed")
	message, err := repo.AdminDeliverySummary(ctx)
	if err != nil || !strings.Contains(message, "previous_result_unproven") || !strings.Contains(message, "2026-12-07/01") ||
		!strings.Contains(message, "message_verification_needed") || !strings.Contains(message, "締切 ") {
		t.Fatalf("admin detail %q, %v", message, err)
	}
	exec(`UPDATE racing_delivery_jobs SET send_uncertain=1 WHERE kind='reminder'`)
	message, err = repo.AdminDeliverySummary(ctx)
	if err != nil || !strings.Contains(message, "not_eligible_for_verification") {
		t.Fatalf("admin detail for ineligible notice %q, %v", message, err)
	}
	exec(`UPDATE racing_delivery_jobs SET send_uncertain=0 WHERE kind='reminder'`)
	exec(`UPDATE racing_delivery_jobs SET send_uncertain=1 WHERE kind='result'`)
	check("previous_result_uncertain", "uncertain")
	exec(`DELETE FROM racing_delivery_jobs WHERE kind='result'`)
	check("previous_result_missing", "no_result_job")
	exec(`INSERT INTO racing_delivery_jobs(job_key,kind,subject,destination,status,message_id,created_us,updated_us,published_us)
		VALUES ('result:2026-12-07/01:123','result','2026-12-07/01','123','done','555',?,?,?)`, now-18*minute, now-17*minute, now-17*minute)
	check("before_due", "")
	exec(`UPDATE racing_delivery_jobs SET status='working',lease_token='busy' WHERE kind='result'`)
	check("previous_result_unproven", "awaiting_finish")
	exec(`UPDATE racing_delivery_jobs SET status='done',lease_token='',published_us=1 WHERE kind='result'`)
	check("previous_result_unproven", "timestamp_invalid")
	exec(`UPDATE racing_delivery_jobs SET published_us=updated_us WHERE kind='result'`)
	exec(`UPDATE racing_delivery_jobs SET status='working',published_us=updated_us WHERE kind='open'`)
	check("current_open_unpublished", "")
	exec(`UPDATE racing_delivery_jobs SET status='pending',message_id='',published_us=0 WHERE kind='open'`)
	check("current_open_unpublished", "")
	exec(`UPDATE racing_finance_races SET settled_us=0 WHERE id='2026-12-07/01'`)
	check("previous_settlement_pending", "")
}
