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

	// 旧版で公開済みの場合は事前告知後の再確認まで個人別枚数を出さない。
	for _, query := range []string{
		`INSERT INTO racing_settings(id,guild_id,channel_id,role_id,notifications,role_sync,revision,updated_us) VALUES(1,'999','123','',1,0,1,50)`,
		`INSERT INTO racing_pnl_settings(id,enabled,enabled_since_us) VALUES(1,1,100)`,
		`INSERT INTO racing_management_audit(interaction_id,guild_id,actor_id,operation,before_state,after_state,created_us)
		 VALUES('601','999','200','pnl_setting','{}','{"enabled":true}',100)`,
		`INSERT INTO racing_master(id,generation_version,generation_seed,snapshot) VALUES(1,'test',1,'{}')`,
		`INSERT INTO racing_schedules(week_start,master_id,generation_version,generation_seed,snapshot) VALUES('2026-12-07',1,'test',1,'{}')`,
		`INSERT INTO racing_finance_races(id,week_start,slot,scheduled_us,opened_us,actual_start_us,settled_us,state,schedule_version,cancellation_reason)
		 VALUES('2026-12-07/01','2026-12-07',1,300,200,300,400,'Settled','test',''),
		 ('2026-12-07/02','2026-12-07',2,310,201,310,410,'Settled','test','')`,
	} {
		_, err := db.ExecContext(ctx, query)
		mustFinance(t, err)
	}
	finance, clock := NewRacingFinanceRepository(db), new(p5Clock)
	finance.clock = clock.now
	check := func(race, guild string, want bool) {
		t.Helper()
		got, err := repo.RacePNLCountsAnnounced(ctx, race, guild)
		if err != nil || got != want {
			t.Fatalf("枚数公開 %s %s: %t, %v (want %t)", race, guild, got, err, want)
		}
	}
	set := func(at int64, id string, enabled bool) {
		t.Helper()
		clock.set(time.UnixMicro(at))
		mustFinance(t, finance.SetRacingPNLEnabled(ctx, enabled, usecase.RacingAdminActor{GuildID: "999", UserID: "200", InteractionID: id}))
	}
	const first, second = "2026-12-07/01", "2026-12-07/02"
	check(second, "999", false)
	set(200, "602", true)
	check(first, "999", false)
	check(second, "998", false)
	check(second, "999", true)
	set(202, "602", true)
	set(203, "603", true)
	check(second, "999", true)
	var since int64
	mustFinance(t, db.QueryRowContext(ctx, "SELECT enabled_since_us FROM racing_pnl_settings WHERE id=1").Scan(&since))
	if since != 100 {
		t.Fatalf("収支の公開開始時刻が変更された: %d", since)
	}
	set(210, "604", false)
	check(second, "999", false)
	set(220, "605", true)
	check(second, "999", false)
}
