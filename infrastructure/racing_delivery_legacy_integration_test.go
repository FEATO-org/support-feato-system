package infrastructure

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type legacyDeliveryReader struct{ now time.Time }

func (r legacyDeliveryReader) Card(_ context.Context, id string) (usecase.PublicRacingCard, error) {
	if id == "2026-12-07/01" {
		return usecase.PublicRacingCard{PublicFinanceRace: usecase.PublicFinanceRace{ID: id, Name: "旧競走", State: usecase.Refunded}, Cancelled: true}, nil
	}
	return usecase.PublicRacingCard{PublicFinanceRace: usecase.PublicFinanceRace{
		ID: id, Name: "test", State: usecase.BettingOpen, Scheduled: r.now.Add(20 * time.Minute), Cutoff: r.now.Add(15 * time.Minute),
	}}, nil
}

type legacyResultTransport struct{ final bool }

func (f legacyResultTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet {
		return nil, errors.New("proof request must be read-only")
	}
	var body string
	switch {
	case strings.HasSuffix(req.URL.Path, "/channels/123"):
		body = `{"id":"123","guild_id":"999"}`
	case strings.HasSuffix(req.URL.Path, "/channels/123/messages/555"):
		description := "旧競走 2026-12-07/01 **確定着順**"
		if f.final {
			// 2026-12-06.2 racingResult の中止・返還時の本文。
			description = "**旧競走**  " + "`2026-12-07/01`" + `\n—｜DIV.0 ｜ 0m｜—｜0頭｜中止・返還済み`
		}
		body = `{"id":"555","channel_id":"123","author":{"id":"901","bot":true},"embeds":[{"description":"` + description + `"}]}`
	default:
		return nil, errors.New("unexpected Discord endpoint")
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
}

func (legacyDeliveryReader) WeeklyFor(context.Context, string) (usecase.RacingWeekly, error) {
	return usecase.RacingWeekly{}, nil
}
func (legacyDeliveryReader) Account(context.Context, string) (usecase.FinanceAccount, error) {
	return usecase.FinanceAccount{}, nil
}

type legacyDeliveryClient struct{ messages []string }

func (*legacyDeliveryClient) Channels(context.Context, string) ([]*discordgo.Channel, error) {
	return []*discordgo.Channel{{ID: "123", GuildID: "999"}}, nil
}
func (c *legacyDeliveryClient) SendRacingMessage(_ context.Context, _ string, content string) (string, error) {
	c.messages = append(c.messages, content)
	return "557", nil
}
func (*legacyDeliveryClient) EditRacingMessage(context.Context, string, string, string) error {
	return nil
}

func legacyFixture(t *testing.T, variable string) (*sql.DB, *RacingDeliveryRepository, int64) {
	t.Helper()
	db := p5Database(t, variable)
	ctx := t.Context()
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
	exec(`INSERT INTO racing_master(id,generation_version,generation_seed,snapshot) VALUES(1,'test',1,'{}')`)
	exec(`INSERT INTO racing_schedules(week_start,master_id,generation_version,generation_seed,snapshot) VALUES('2026-12-07',1,'test',1,'{}')`)
	exec(`INSERT INTO racing_operations(id,first_week,first_slot,activated_us) VALUES(1,'2026-12-07',1,?)`, now-120*minute)
	exec(`INSERT INTO racing_settings(id,guild_id,channel_id,role_id,notifications,role_sync,revision,updated_us) VALUES(1,'999','123','234',1,0,1,?)`, now-120*minute)
	exec(`INSERT INTO racing_finance_races(id,week_start,slot,scheduled_us,opened_us,result_ready_us,actual_start_us,settled_us,state,pre_activation_skip,schedule_version,frozen,result,cancellation_reason)
		VALUES('2026-12-07/01','2026-12-07',1,?,?,?,?,?,'Refunded',0,'test','{}','{}','test'),
		('2026-12-07/02','2026-12-07',2,?,?,0,0,0,'BettingOpen',0,'test','{}','{}','')`,
		now-50*minute, now-100*minute, now-40*minute, 0, now-39*minute, now+20*minute, now-80*minute)
	// 旧版の直接編集経路は最終結果の編集後も stage=1 のままになり得る。
	exec(`INSERT INTO racing_delivery_jobs(job_key,kind,subject,destination,status,message_id,stage,created_us,updated_us)
		VALUES('result:2026-12-07/01:123','result','2026-12-07/01','123','done','555',1,?,?),
		('open:2026-12-07/02:123','open','2026-12-07/02','123','done','556',1,?,?),
		('reminder:2026-12-07/02','reminder','2026-12-07/02','123','pending','',0,?,?)`,
		now-40*minute, now-39*minute, now-80*minute, now-79*minute, now-79*minute, now-79*minute)
	return db, NewRacingDeliveryRepository(db), now
}

func TestRacingLegacyResultConfirmationMariaDB(t *testing.T) {
	db, repo, now := legacyFixture(t, "SFS_RACING_LEGACY_TEST_DSN")
	ctx := t.Context()
	candidate, ok, err := repo.LegacyResultCandidate(ctx, "999", "123")
	if err != nil || !ok || candidate.RaceID != "2026-12-07/01" || candidate.MessageID != "555" {
		t.Fatalf("candidate: %+v %t %v", candidate, ok, err)
	}
	if _, claimed, err := repo.Claim(ctx, time.Minute, "123", "", ""); err != nil || claimed {
		t.Fatalf("unproven result allowed reminder: %t %v", claimed, err)
	}
	session, err := discordgo.New("Bot isolated-proof-test")
	if err != nil {
		t.Fatal(err)
	}
	session.Client = &http.Client{Transport: legacyResultTransport{}}
	verifier := interfaces.RacingDiscordSession{Session: session, ApplicationID: "902", BotUserID: "901"}
	proofWorker := interfaces.RacingLegacyResultWorker{Store: repo, Reader: legacyDeliveryReader{}, Verifier: verifier}
	if _, outcome, err := proofWorker.RunOnce(ctx, "999", "123"); outcome != "message_mismatch" || !errors.Is(err, interfaces.ErrRacingLegacyResultMismatch) {
		t.Fatalf("unverified Discord message: %q %v", outcome, err)
	}
	if _, claimed, err := repo.Claim(ctx, time.Minute, "123", "", ""); err != nil || claimed {
		t.Fatalf("mismatched result allowed reminder: %t %v", claimed, err)
	}
	session.Client = &http.Client{Transport: legacyResultTransport{final: true}}
	// Discord の照合後に二重実行しても証明を一度だけ保存する。
	var wg sync.WaitGroup
	var results [2]string
	var errs [2]error
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			worker := interfaces.RacingLegacyResultWorker{Store: repo, Reader: legacyDeliveryReader{}, Verifier: verifier}
			_, results[i], errs[i] = worker.RunOnce(ctx, "999", "123")
		}(i)
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil || (results[0] == "confirmed_at_database_time") == (results[1] == "confirmed_at_database_time") {
		t.Fatalf("concurrent confirmation: %v %v", results, errs)
	}
	if confirmed, err := repo.ConfirmLegacyResult(ctx, candidate); err != nil || confirmed {
		t.Fatalf("repeated confirmation: %t %v", confirmed, err)
	}
	var published int64
	if err := db.QueryRowContext(ctx, `SELECT published_us FROM racing_delivery_jobs WHERE job_key='result:2026-12-07/01:123'`).Scan(&published); err != nil || published < now {
		t.Fatalf("confirmation timestamp: %d %v", published, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE racing_delivery_jobs SET due_us=0 WHERE job_key='reminder:2026-12-07/02'`); err != nil {
		t.Fatal(err)
	}
	client := &legacyDeliveryClient{}
	worker := interfaces.RacingDeliveryWorker{Store: repo, Reader: legacyDeliveryReader{now: time.UnixMicro(now)}, Client: client, Channel: "123", Guild: "999", Messages: true}
	for range 2 {
		if err := worker.RunOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(client.messages) != 1 || !strings.Contains(client.messages[0], "締切30分前") {
		t.Fatalf("reminder messages: %v", client.messages)
	}
}

func TestRacingLegacyCandidateRejectsChangesMariaDB(t *testing.T) {
	db, repo, now := legacyFixture(t, "SFS_RACING_LEGACY_CAS_TEST_DSN")
	ctx := t.Context()
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ change, restore string }{
		{`UPDATE racing_delivery_jobs SET message_id='' WHERE kind='result'`, `UPDATE racing_delivery_jobs SET message_id='555' WHERE kind='result'`},
		{`UPDATE racing_delivery_jobs SET send_uncertain=1 WHERE kind='result'`, `UPDATE racing_delivery_jobs SET send_uncertain=0 WHERE kind='result'`},
		{`UPDATE racing_delivery_jobs SET status='failed' WHERE kind='result'`, `UPDATE racing_delivery_jobs SET status='done' WHERE kind='result'`},
		{`UPDATE racing_delivery_jobs SET last_error='pre_activation_skip' WHERE kind='result'`, `UPDATE racing_delivery_jobs SET last_error='' WHERE kind='result'`},
		{`UPDATE racing_delivery_jobs SET lease_token='busy' WHERE kind='result'`, `UPDATE racing_delivery_jobs SET lease_token='' WHERE kind='result'`},
		{`UPDATE racing_delivery_jobs SET published_us=1 WHERE kind='result'`, `UPDATE racing_delivery_jobs SET published_us=0 WHERE kind='result'`},
		{`UPDATE racing_finance_races SET pre_activation_skip=1 WHERE slot=2`, `UPDATE racing_finance_races SET pre_activation_skip=0 WHERE slot=2`},
		{`UPDATE racing_finance_races SET result_ready_us=result_ready_us-7200000000 WHERE slot=1`, `UPDATE racing_finance_races SET result_ready_us=result_ready_us+7200000000 WHERE slot=1`},
		{`UPDATE racing_settings SET notifications=0 WHERE id=1`, `UPDATE racing_settings SET notifications=1 WHERE id=1`},
	} {
		exec(tc.change)
		if _, ok, err := repo.LegacyResultCandidate(ctx, "999", "123"); err != nil || ok {
			t.Fatalf("disqualified candidate %s: %t %v", tc.change, ok, err)
		}
		exec(tc.restore)
	}
	for _, tc := range []struct{ change, restore string }{
		{`UPDATE racing_finance_races SET result='{"changed":true}' WHERE id='2026-12-07/01'`, `UPDATE racing_finance_races SET result='{}' WHERE id='2026-12-07/01'`},
		{`UPDATE racing_schedules SET snapshot='{"changed":true}' WHERE week_start='2026-12-07'`, `UPDATE racing_schedules SET snapshot='{}' WHERE week_start='2026-12-07'`},
		{`UPDATE racing_settings SET channel_id='124' WHERE id=1`, `UPDATE racing_settings SET channel_id='123' WHERE id=1`},
		{`UPDATE racing_settings SET revision=revision+1 WHERE id=1`, `UPDATE racing_settings SET revision=revision-1 WHERE id=1`},
		{`UPDATE racing_operations SET suspended_us=1 WHERE id=1`, `UPDATE racing_operations SET suspended_us=0 WHERE id=1`},
		{`UPDATE racing_finance_races SET pre_activation_skip=1 WHERE id='2026-12-07/01'`, `UPDATE racing_finance_races SET pre_activation_skip=0 WHERE id='2026-12-07/01'`},
	} {
		candidate, ok, err := repo.LegacyResultCandidate(ctx, "999", "123")
		if err != nil || !ok {
			t.Fatalf("missing initial candidate: %t %v", ok, err)
		}
		exec(tc.change)
		if confirmed, err := repo.ConfirmLegacyResult(ctx, candidate); err != nil || confirmed {
			t.Fatalf("stale candidate %s: %t %v", tc.change, confirmed, err)
		}
		exec(tc.restore)
	}
	// 締切到達後は証明があっても予告を復活させない。
	if _, err := db.ExecContext(ctx, `UPDATE racing_finance_races SET scheduled_us=? WHERE slot=2`, now+5*racingMicrosPerMinute); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := repo.LegacyResultCandidate(ctx, "999", "123"); err != nil || ok {
		t.Fatalf("candidate after cutoff: %t %v", ok, err)
	}
}
