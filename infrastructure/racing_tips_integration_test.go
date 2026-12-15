package infrastructure

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/usecase"
)

// 実際の UTC_TIMESTAMP(6) を接続ごとに固定。グローバル時計や本番 DSN は使わない。
func tipDatabaseAt(t *testing.T, at time.Time) *sql.DB {
	t.Helper()
	db, err := sql.Open("mysql", os.Getenv("SFS_RACING_TIPS_TEST_DSN")+"&timestamp="+strconv.FormatInt(at.Unix(), 10))
	if err != nil {
		t.Fatal("invalid tips test DSN")
	}
	t.Cleanup(func() { _ = db.Close() })
	if now, err := racingDatabaseTime(t.Context(), db); err != nil || !now.Equal(at) {
		t.Fatalf("session database clock: %v, %v", now, err)
	}
	return db
}

type tipDeliveryClient struct {
	interfaces.RacingNarrationClient
	mu       sync.Mutex
	sent     []usecase.RacingTipMessage
	verified int
	sendErr  error
}

func (c *tipDeliveryClient) SendRacingTip(_ context.Context, channel string, m usecase.RacingTipMessage) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent = append(c.sent, m)
	return strconv.Itoa(700 + len(c.sent)), c.sendErr
}
func (c *tipDeliveryClient) VerifyRacingTip(_ context.Context, guild, channel, id string, proof usecase.RacingTipDelivery) (time.Time, error) {
	c.verified++
	if guild != "999" || channel != "123" || id != "702" || proof.Message.Title != "スピードだけでは勝てない" {
		return time.Time{}, interfaces.ErrRacingNarrationUncertain
	}
	return proof.Slot.Add(10 * time.Minute), nil
}

func TestRacingTipsMariaDB(t *testing.T) {
	// 全接続で同じ、空のローカル専用スキーマを使う。
	base := p5Database(t, "SFS_RACING_TIPS_TEST_DSN")
	ctx := t.Context()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := base.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	slot := time.Date(2027, 1, 4, 9, 0, 0, 0, usecase.RacingJST())
	week := racing.WeekStart(slot)
	actor := func(id int) usecase.RacingAdminActor {
		return usecase.RacingAdminActor{GuildID: "999", UserID: "345", InteractionID: strconv.Itoa(id)}
	}
	master, err := racing.GenerateMasterVersion(7301, racing.V9MasterVersion)
	check(err)
	store := NewRacingRepository(base)
	check(store.Initialize(ctx, master))
	schedule, err := racing.GenerateScheduleVersion(ctx, master, week, 100, nil, racing.SlotScheduleVersion, nil)
	check(err)
	check(store.Confirm(ctx, schedule, time.Time{}))
	exec("INSERT INTO racing_operations (id,first_week,activated_us) VALUES (1,'2027-01-04',?)", week.UnixMicro())
	exec("INSERT INTO racing_settings(id,guild_id,channel_id,role_id,notifications,role_sync,revision,updated_us) VALUES (1,'999','123','234',1,0,1,?)", week.UnixMicro())
	start := tipDatabaseAt(t, slot.Add(-time.Hour))
	game := usecase.NewRacingFinance(NewRacingFinanceRepository(start))
	_, err = game.Open(ctx, "2027-01-04/01")
	check(err)
	// この試験では通常の出走表と予告は通知開始前の競走として扱う。
	exec("UPDATE racing_settings SET notification_since_us=? WHERE id=1", slot.Add(-30*time.Minute).UnixMicro())
	before := tipDatabaseAt(t, slot.Add(-time.Second))
	admin := NewRacingFinanceRepository(before)
	initial, err := admin.RacingSettings(ctx)
	check(err)
	status, err := admin.RacingTipsStatus(ctx, "999")
	if err != nil || status.Mode != "off" || status.Registered != 52 || status.Active != 52 || status.Posted != 0 || !status.Next.Equal(slot) {
		t.Fatalf("initial: %+v %v", status, err)
	}
	if _, err := admin.RacingTipsStatus(ctx, "123"); err == nil {
		t.Fatal("foreign guild status")
	}
	if err := admin.SetRacingTips(ctx, "unknown", actor(1)); err == nil {
		t.Fatal("accepted unknown mode")
	}
	check(admin.SetRacingTips(ctx, "sequential", actor(1)))
	check(admin.SetRacingTips(ctx, "sequential", actor(1)))
	if err := admin.SetRacingTips(ctx, "random", actor(1)); !errors.Is(err, usecase.ErrFinanceConflict) {
		t.Fatalf("replay: %v", err)
	}
	if current, err := admin.RacingSettings(ctx); err != nil || current != initial || p5Count(t, base, "SELECT COUNT(*) FROM racing_management_audit WHERE operation='tips_setting'") != 1 {
		t.Fatalf("changed other settings or audit: %+v %v", current, err)
	}
	reconcile := func(db *sql.DB) error {
		return NewRacingDeliveryRepository(db).Reconcile(ctx, "123", "999", "", true, false)
	}
	check(reconcile(before))
	if p5Count(t, base, "SELECT COUNT(*) FROM racing_delivery_jobs WHERE kind='tips'") != 0 {
		t.Fatal("posted early")
	}
	client := &tipDeliveryClient{}
	worker := func(db *sql.DB) *interfaces.RacingDeliveryWorker {
		return &interfaces.RacingDeliveryWorker{Store: NewRacingDeliveryRepository(db), Client: client, Channel: "123", Guild: "999", Messages: true,
			ValidateMessage: func(context.Context, string, string) error { return nil }}
	}
	db := tipDatabaseAt(t, slot)
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for range 6 {
		wg.Go(func() { errs <- worker(db).RunOnce(ctx) })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		check(err)
	}
	check(worker(db).RunOnce(ctx))
	if len(client.sent) != 1 || client.sent[0].Header != "🏇 SFS Racing Tips No.001" ||
		p5Count(t, base, "SELECT COUNT(*) FROM racing_delivery_jobs WHERE job_key='tips:2027-01-04' AND status='done' AND message_id='701' AND send_uncertain=0 AND published_us>0") != 1 ||
		p5Count(t, base, "SELECT COUNT(*) FROM racing_tips_snapshots WHERE cycle_id=1 AND body_version=1 AND tip_number=1") != 1 {
		t.Fatalf("one day multiple workers: %+v", client.sent)
	}
	status, err = NewRacingFinanceRepository(db).RacingTipsStatus(ctx, "999")
	if err != nil || status.Posted != 1 || status.Last != 1 || !status.LastAt.Equal(slot) || status.Today != "No.001 done" {
		t.Fatalf("receipt: %+v %v", status, err)
	}

	// 版と曜日以外の情報を Tips へ渡さず、同じ凍結入力で翌日以降の配送だけ再現する。
	next := func() {
		slot = slot.AddDate(0, 0, 1)
		exec("UPDATE racing_finance_races SET scheduled_us=? WHERE id='2027-01-04/01'", slot.Add(210*time.Minute).UnixMicro())
	}
	next()
	db = tipDatabaseAt(t, slot.Add(10*time.Minute))
	admin = NewRacingFinanceRepository(db)
	check(admin.SetRacingTips(ctx, "random", actor(2)))
	check(reconcile(db))
	check(admin.SetRacingTips(ctx, "sequential", actor(3)))
	delivery := NewRacingDeliveryRepository(db)
	key := usecase.RacingTipKey(slot)
	w := worker(db)
	w.ValidateMessage = func(context.Context, string, string) error { return interfaces.ErrRacingDeliveryPermission }
	check(w.RunOnce(ctx))
	summary, err := delivery.AdminDeliverySummary(ctx)
	if err != nil || !strings.Contains(summary, key) || !strings.Contains(summary, "permission") || len(client.sent) != 1 {
		t.Fatalf("permission diagnostics: %s %v", summary, err)
	}
	check(delivery.RetryAs(ctx, key, "", false, actor(4)))
	client.sendErr = interfaces.ErrRacingNarrationUncertain
	check(worker(db).RunOnce(ctx))
	if len(client.sent) != 2 || client.sent[1].Header != "🏇 SFS Racing Tips No.002" {
		t.Fatalf("delayed choice changed: %+v", client.sent)
	}
	if err := delivery.Retry(ctx, key, "", false); err == nil {
		t.Fatal("blind retry")
	}
	if err := delivery.RetryAs(ctx, key, "", false, actor(5)); err == nil {
		t.Fatal("blind admin retry")
	}
	client.sendErr = nil
	check(worker(db).RunOnce(ctx))
	status, err = admin.RacingTipsStatus(ctx, "999")
	if err != nil || status.Held != 1 || status.Posted != 1 || !strings.Contains(status.Today, "uncertain") {
		t.Fatalf("not held: %+v %v", status, err)
	}

	next()
	db = tipDatabaseAt(t, slot)
	check(reconcile(db))
	delivery = NewRacingDeliveryRepository(db)
	job, ok, err := delivery.Claim(ctx, time.Minute, "123", "", "")
	if err != nil || !ok || job.Key != usecase.RacingTipKey(slot) || p5Count(t, base, "SELECT COUNT(*) FROM racing_tips_snapshots WHERE job_key=? AND tip_number=3", job.Key) != 1 {
		t.Fatalf("held #2 was selected: %+v %v", job, err)
	}
	if _, ok, err := delivery.Claim(ctx, time.Minute, "123", "", ""); err != nil || ok {
		t.Fatalf("lease not exclusive: %v %v", ok, err)
	}
	admin = NewRacingFinanceRepository(db)
	settings, err := admin.RacingSettings(ctx)
	check(err)
	settings.ChannelID = "456"
	settings.Notifications = false
	check(admin.SaveRacingSettings(ctx, settings, actor(6)))
	if _, err := delivery.BeginRacingTip(ctx, job, "999"); !errors.Is(err, usecase.ErrDeliveryOutOfScope) {
		t.Fatalf("old destination after claim: %v", err)
	}
	check(delivery.Finish(ctx, job, "out_of_scope", 0))
	late := tipDatabaseAt(t, slot.Add(3*time.Hour))
	delivery = NewRacingDeliveryRepository(late)
	w = worker(late)
	w.Channel, w.Messages = "456", false
	check(delivery.RetryAs(ctx, key, "777", false, actor(7)))
	check(w.RunOnce(ctx))
	if p5Count(t, base, "SELECT COUNT(*) FROM racing_delivery_jobs WHERE job_key=? AND send_uncertain=1 AND status='failed'", key) != 1 {
		t.Fatal("wrong proof cleared hold")
	}
	check(delivery.RetryAs(ctx, key, "702", false, actor(8)))
	check(w.RunOnce(ctx))
	check(delivery.RetryAs(ctx, key, "702", false, actor(8)))
	status, err = NewRacingFinanceRepository(late).RacingTipsStatus(ctx, "999")
	if err != nil || client.verified != 2 || len(client.sent) != 2 || status.Held != 0 || status.Posted != 2 || status.Last != 2 || !status.LastAt.Equal(slot.Add(-24*time.Hour+10*time.Minute)) {
		t.Fatalf("read-only proof: %+v %v, proofs=%d sends=%d", status, err, client.verified, len(client.sent))
	}
	settings, err = admin.RacingSettings(ctx)
	check(err)
	settings.ChannelID = "123"
	settings.Notifications = true
	check(NewRacingFinanceRepository(late).SaveRacingSettings(ctx, settings, actor(9)))
	check(worker(late).RunOnce(ctx))
	if len(client.sent) != 2 || p5Count(t, base, "SELECT COUNT(*) FROM racing_delivery_jobs WHERE kind='tips'") != 3 {
		t.Fatal("same day redelivery")
	}

	next()
	db = tipDatabaseAt(t, slot.Add(149*time.Minute+59*time.Second))
	delivery = NewRacingDeliveryRepository(db)
	check(reconcile(db))
	job, ok, err = delivery.Claim(ctx, time.Minute, "123", "", "")
	if err != nil || !ok {
		t.Fatalf("11:29:59: %v", err)
	}
	prepared, err := delivery.BeginRacingTip(ctx, job, "999")
	if err != nil || prepared.Remaining != time.Second || !strings.HasSuffix(prepared.Message.Header, "003") {
		t.Fatalf("pre-send: %+v %v", prepared, err)
	}
	if _, err := delivery.BeginRacingTip(ctx, job, "999"); err == nil {
		t.Fatal("same intent twice")
	}
	// 送信直後にワーカーが消えた場合。lease 期限後に自動再送せず不在確認を待つ。
	db = tipDatabaseAt(t, slot.Add(152*time.Minute))
	check(worker(db).RunOnce(ctx))
	delivery = NewRacingDeliveryRepository(db)
	if err := delivery.Checkpoint(ctx, job); !errors.Is(err, usecase.ErrDeliveryLease) {
		t.Fatalf("expired checkpoint: %v", err)
	}
	check(delivery.RetryAs(ctx, job.Key, "", true, actor(10)))
	check(worker(db).RunOnce(ctx))
	if len(client.sent) != 2 || p5Count(t, base, "SELECT COUNT(*) FROM racing_delivery_jobs WHERE job_key=? AND last_error='deadline' AND send_uncertain=0 AND published_us=0", job.Key) != 1 {
		t.Fatal("late absence resent or held")
	}

	next()
	db = tipDatabaseAt(t, slot)
	check(reconcile(db))
	delivery = NewRacingDeliveryRepository(db)
	job, ok, err = delivery.Claim(ctx, 3*time.Hour, "123", "", "")
	if !ok || err != nil {
		t.Fatalf("claim %v", err)
	}
	late = tipDatabaseAt(t, slot.Add(150*time.Minute))
	delivery = NewRacingDeliveryRepository(late)
	if _, err = delivery.BeginRacingTip(ctx, job, "999"); !errors.Is(err, usecase.ErrDeliveryDeadline) {
		t.Fatalf("11:30: %v", err)
	}
	check(delivery.Finish(ctx, job, "deadline", 0))

	next()
	db = tipDatabaseAt(t, slot)
	for _, state := range []string{"suspended_us=1", "suspended_us=0,fault_reason='test'", "fault_reason='',loans_not_before_us=" + fmt.Sprint(slot.UnixMicro())} {
		exec("UPDATE racing_operations SET " + state + " WHERE id=1")
		check(reconcile(db))
		if p5Count(t, base, "SELECT COUNT(*) FROM racing_delivery_jobs WHERE job_key=?", usecase.RacingTipKey(slot)) != 0 {
			t.Fatalf("published %s", state)
		}
	}
	exec("UPDATE racing_operations SET loans_not_before_us=0 WHERE id=1")
	admin = NewRacingFinanceRepository(db)
	check(admin.SetRacingTips(ctx, "off", actor(11)))
	check(admin.SetRacingTips(ctx, "sequential", actor(12)))
	check(reconcile(db))
	if p5Count(t, base, "SELECT COUNT(*) FROM racing_delivery_jobs WHERE job_key=?", usecase.RacingTipKey(slot)) != 0 {
		t.Fatal("retroactive resume")
	}

	next()
	db = tipDatabaseAt(t, slot)
	client.sendErr = interfaces.ErrRacingDiscordRateLimit
	check(worker(db).RunOnce(ctx))
	if len(client.sent) != 3 || !strings.HasSuffix(client.sent[2].Header, "003") {
		t.Fatal("skip advanced rotation")
	}
	client.sendErr = nil
	check(worker(tipDatabaseAt(t, slot.Add(time.Minute))).RunOnce(ctx))
	if len(client.sent) != 4 || client.sent[3].Body != client.sent[2].Body || p5Count(t, base, "SELECT COUNT(*) FROM racing_delivery_jobs WHERE job_key=? AND status='done' AND attempts=2", usecase.RacingTipKey(slot)) != 1 {
		t.Fatal("known failure retry changed message")
	}
	if p5Count(t, base, "SELECT COUNT(*) FROM fgb_ledger") != 0 || p5Count(t, base, "SELECT COUNT(*) FROM racing_tickets") != 0 {
		t.Fatal("unexpected finance changes")
	}

	// 翌週は未発売。今週の確定番組だけを根拠にできる3件以外は休止する。
	nextWeek := week.AddDate(0, 0, 7)
	planned, err := racing.GenerateScheduleVersion(ctx, master, nextWeek, 101, []racing.Schedule{schedule}, racing.SlotScheduleVersion, nil)
	check(err)
	check(store.Confirm(ctx, planned, week))
	slot = slot.AddDate(0, 0, 1)
	db = tipDatabaseAt(t, slot)
	admin = NewRacingFinanceRepository(db)
	status, err = admin.RacingTipsStatus(ctx, "999")
	if err != nil || status.Active != 3 || status.Posted != 0 {
		t.Fatalf("version filter: %+v %v", status, err)
	}
	delivery = NewRacingDeliveryRepository(db)
	key = usecase.RacingTipKey(slot)
	check(delivery.Reconcile(ctx, "123", "998", "", true, false))
	check(delivery.Reconcile(ctx, "456", "999", "", true, false))
	check(delivery.Reconcile(ctx, "123", "999", "", false, false))
	if p5Count(t, base, "SELECT COUNT(*) FROM racing_delivery_jobs WHERE job_key=?", key) != 0 {
		t.Fatal("worker scope mismatch")
	}

	// スナップショット側の一意制約にだけ衝突させ、先行した job INSERT も取り消されることを確認。
	exec("INSERT INTO racing_delivery_jobs (job_key,kind,subject,destination,status,created_us,updated_us) VALUES ('fixture-conflict','tips','2026-12-01','123','done',1,1)")
	exec("INSERT INTO racing_tips_snapshots (job_key,guild_id,scheduled_us,cycle_id,tip_number,body_version,payload) VALUES ('fixture-conflict','999',?,1,1,1,'{}')", slot.UnixMicro())
	if err := reconcile(db); !errors.Is(err, usecase.ErrRacingTips) || !duplicateKey(err) || p5Count(t, base, "SELECT COUNT(*) FROM racing_delivery_jobs WHERE job_key=?", key) != 0 {
		t.Fatalf("partial job after snapshot conflict: %v", err)
	}
	exec("UPDATE racing_tips_snapshots SET scheduled_us=1 WHERE job_key='fixture-conflict'")
	check(reconcile(db))
	check(admin.SetRacingTips(ctx, "off", actor(13)))
	check(admin.SetRacingTips(ctx, "sequential", actor(14)))
	check(worker(db).RunOnce(ctx))
	if len(client.sent) != 4 || p5Count(t, base, "SELECT COUNT(*) FROM racing_delivery_jobs WHERE job_key=? AND status='done' AND last_error='out_of_scope' AND published_us=0", key) != 1 {
		t.Fatal("stop/restart revived queued job")
	}
	db = tipDatabaseAt(t, slot.AddDate(0, 0, 1))
	check(worker(db).RunOnce(ctx))
	if len(client.sent) != 5 || !strings.HasSuffix(client.sent[4].Header, "049") {
		t.Fatal("skipped number lost")
	}
}
