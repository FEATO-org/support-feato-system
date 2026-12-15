package infrastructure

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

// 対象テーブルの件数だけでなく既存行の変更も検出する。接続先は空のローカル専用DB。
func historyLiveChecksums(t *testing.T, db *sql.DB) map[string]int64 {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `CHECKSUM TABLE racing_master, racing_schedules, racing_operations,
        racing_management_lock, racing_settings, racing_management_audit, racing_admin_jobs, racing_admin_confirmations,
        racing_owner_state, racing_owners, racing_horse_ownerships, racing_race_owners,
        racing_finance_races, racing_tickets, racing_standard_sales, racing_standard_profile_approvals,
        fgb_accounts, fgb_ledger, fgb_receipts, fgb_ranking_consents, racing_weekly_role_transitions,
        racing_delivery_jobs, racing_dm_delivery_jobs, racing_dm_settings, racing_pnl_settings, racing_discord_prompts,
        racing_weekly_delivery_pages, racing_pnl_delivery_pages EXTENDED`)
	mustFinance(t, err)
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var table string
		var sum int64
		mustFinance(t, rows.Scan(&table, &sum))
		out[table] = sum
	}
	mustFinance(t, rows.Err())
	if len(out) != 28 {
		t.Fatalf("incomplete live checksums: %d", len(out))
	}
	return out
}

func TestRacingHistoryMariaDB(t *testing.T) {
	x := newOwnerDB(t, "HISTORY")
	ctx, db := x.ctx, x.db
	x.setup()
	m, err := racing.GenerateMasterVersion(7301, racing.DefaultMasterVersion)
	mustFinance(t, err)
	mustFinance(t, x.repo.Initialize(ctx, m))
	repo := NewRacingHistoryRepository(db)
	repo.clock = x.clock.now
	probe := usecase.RacingHistoryRequest{Weeks: 1, Seed: 17, Before: x.week.Format(racingDate)}
	old, err := repo.Generate(ctx, probe)
	mustFinance(t, err)
	// dry-run と apply の間に管理境界が設定された。日付が同じでも承認し直す。
	program := x.activation(m)
	probe.Apply, probe.PlanDigest = true, old.PlanDigest
	_, err = repo.Generate(ctx, probe)
	expectFinance(t, err, usecase.ErrHistoryChanged)
	id := usecase.FinanceRaceID(x.week.Format(racingDate), 1)
	mustFinance(t, x.finance.Join(ctx, "1000", "2000", usecase.FGBConsentVersion))
	_, err = x.ops.Reconcile(ctx, true)
	mustFinance(t, err)
	bet := usecase.FinanceBet{User: "1000", Interaction: "2001", RaceID: id, HorseID: program.Races[0].Entries[0].HorseID, Stake: 10}
	_, err = x.finance.Purchase(ctx, bet)
	mustFinance(t, err)
	x.clock.set(program.Races[0].Start.Add(-time.Minute * 59))
	// マスターの版とシードが同じでもスナップショットが変われば拒否する。
	probe.Apply, probe.PlanDigest = false, ""
	old, err = repo.Generate(ctx, probe)
	mustFinance(t, err)
	probe.Apply, probe.PlanDigest = true, old.PlanDigest
	changed := m
	changed.Horses = append([]racing.Horse(nil), m.Horses...)
	changed.Horses[0].Name, changed.Horses[1].Name = m.Horses[1].Name, m.Horses[0].Name
	x.exec("UPDATE racing_master SET snapshot=? WHERE id=1", ownerJSON(t, changed))
	_, err = repo.Generate(ctx, probe)
	expectFinance(t, err, usecase.ErrHistoryChanged)
	x.exec("UPDATE racing_master SET snapshot=? WHERE id=1", ownerJSON(t, m))
	// 有効な通常開催・口座・台帳・馬券・ロールジョブを置いたまま、公開前後を比較。
	delivery := NewRacingDeliveryRepository(db)
	mustFinance(t, delivery.Reconcile(ctx, "200", "100", "400", true, true))
	before, err := x.ops.Reconcile(ctx, true)
	mustFinance(t, err)
	audit, err := x.finance.Audit(ctx)
	mustFinance(t, err)
	next, err := x.reads.Next(ctx)
	mustFinance(t, err)
	if audit.OpenTickets != 1 || next.ID != id || before.NextRaceID != id {
		t.Fatal("live fixture missing")
	}
	live := historyLiveChecksums(t, db)
	checkLive := func() {
		t.Helper()
		got := historyLiveChecksums(t, db)
		for table, sum := range live {
			if got[table] != sum {
				t.Fatalf("history touched %s", table)
			}
		}
	}
	empty := func() {
		t.Helper()
		x.wantCount(0, "SELECT (SELECT COUNT(*) FROM racing_backfill_batches)+(SELECT COUNT(*) FROM racing_backfill_weeks)+(SELECT COUNT(*) FROM racing_backfill_races)")
	}
	empty()
	// 公開時刻と既存発売時刻が一致しても、後から新聞の集計を変えない。
	var opening int64
	mustFinance(t, db.QueryRowContext(ctx, "SELECT opened_us FROM racing_finance_races WHERE id=?", id).Scan(&opening))
	tie := NewRacingHistoryRepository(db)
	tie.clock = func(context.Context, *sql.Tx) (time.Time, error) {
		return financeTime(opening), nil
	}
	_, err = tie.Generate(ctx, probe)
	expectFinance(t, err, errHistoryTime)
	empty()
	checkLive()
	req := usecase.RacingHistoryRequest{Weeks: 52, Seed: 20261201}
	started := time.Now()
	dry, err := repo.Generate(ctx, req)
	mustFinance(t, err)
	t.Logf("preview %s, weeks=%d slots=%d races=%d starts=%d", time.Since(started), dry.Weeks, dry.Slots, dry.Races, dry.Starts)
	if dry.BeforeWeek != x.week.Format(racingDate) || dry.Slots != 728 || dry.Boundary.FirstRaceWeek != dry.BeforeWeek ||
		dry.Boundary.ManagedWeek != dry.BeforeWeek || dry.Boundary.FirstSchedule != dry.BeforeWeek || dry.Boundary.ManagedSlot != 1 {
		t.Fatal("incorrect preview boundary")
	}
	empty()
	checkLive()
	// 故障注入は公開直前、全件INSERT後。独立した読み手からは1件も見えず、失敗時には全件ロールバック。
	var calls int
	fail := NewRacingHistoryRepository(db)
	fail.clock = func(ctx context.Context, tx *sql.Tx) (time.Time, error) {
		calls++
		if calls == 3 {
			var n int
			if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM racing_backfill_races").Scan(&n); err != nil || n != dry.Races {
				t.Fatal("not at publication barrier", n, err)
			}
			empty()
			return time.Time{}, errP5Injected
		}
		return x.clock.now(ctx, tx)
	}
	req.Apply, req.PlanDigest = true, dry.PlanDigest
	_, err = fail.Generate(ctx, req)
	expectFinance(t, err, errP5Injected)
	empty()
	checkLive()
	// 同じ承認済み計画で障害から再開し、並行しても1バッチだけを公開する。
	type outcome struct {
		report usecase.RacingHistoryReport
		err    error
	}
	results := make(chan outcome, 2)
	started = time.Now()
	for range 2 {
		go func() { r, err := repo.Generate(ctx, req); results <- outcome{r, err} }()
	}
	actions := map[string]int{}
	for range 2 {
		result := <-results
		mustFinance(t, result.err)
		actions[result.report.Action]++
		if result.report.PlanDigest != dry.PlanDigest || result.report.ImportedAt.IsZero() {
			t.Fatal("lost batch identity")
		}
	}
	t.Logf("two concurrent applies (including generation) %s", time.Since(started))
	if actions["published"] != 1 || actions["already-published"] != 1 {
		t.Fatal(actions)
	}
	checkLive()
	x.wantCount(1, "SELECT COUNT(*) FROM racing_backfill_batches")
	x.wantCount(52, "SELECT COUNT(*) FROM racing_backfill_weeks")
	x.wantCount(dry.Races, "SELECT COUNT(*) FROM racing_backfill_races")
	x.wantCount(1, "SELECT COUNT(*) FROM racing_backfill_batches b JOIN racing_master m ON m.id=1 WHERE b.master_snapshot=m.snapshot")
	_, err = repo.Generate(ctx, probe)
	expectFinance(t, err, usecase.ErrHistoryOverlap)
	conflict := req
	conflict.Seed++
	_, err = repo.Generate(ctx, conflict)
	expectFinance(t, err, usecase.ErrHistoryChanged)
	conflict.Apply, conflict.PlanDigest = false, ""
	_, err = repo.Generate(ctx, conflict)
	expectFinance(t, err, usecase.ErrHistoryOverlap)
	historyID := usecase.RacingHistoryIDPrefix + usecase.FinanceRaceID(dry.FirstWeek, 1)
	bet.Interaction, bet.RaceID = "2002", historyID
	_, err = x.finance.Purchase(ctx, bet)
	expectFinance(t, err, usecase.ErrInvalidBet)
	if _, err = x.reads.Card(ctx, historyID); err == nil {
		t.Fatal("history available as a live card")
	}
	if _, err = x.reads.HistoryResult(ctx, id); err == nil {
		t.Fatal("normal race reached generated result reader")
	}
	if len(interfaces.RacingPublicButtons(historyID)) != 0 {
		t.Fatal("generated result has purchase buttons")
	}
	after, err := x.ops.Reconcile(ctx, true)
	mustFinance(t, err)
	afterAudit, err := x.finance.Audit(ctx)
	mustFinance(t, err)
	afterNext, err := x.reads.Next(ctx)
	mustFinance(t, err)
	if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(next, afterNext) || audit != afterAudit {
		t.Fatal("reconcile/next/audit treated history as live")
	}
	mustFinance(t, delivery.Reconcile(ctx, "200", "100", "400", true, true))
	tickets, err := x.reads.Tickets(ctx, "1000", 0)
	mustFinance(t, err)
	if len(tickets.Rows) != 1 || tickets.Rows[0].RaceID != id {
		t.Fatal("generated ticket")
	}
	checkLive()
	testHistoryRead(t, x, dry, id, historyID, program)
	// 実発走・マスター編集後でも応答喪失時の再試行で新たな履歴を作らない。
	retry, err := repo.Generate(ctx, req)
	mustFinance(t, err)
	if retry.Action != "already-published" || retry.MasterDigest != dry.MasterDigest || retry.PlanDigest != req.PlanDigest {
		t.Fatal("retry did not return original receipt")
	}
	x.wantCount(1, "SELECT COUNT(*) FROM racing_backfill_batches")
}

func testHistoryRead(t *testing.T, x *ownerDB, dry usecase.RacingHistoryReport, id, historyID string, program racing.Schedule) {
	t.Helper()
	ctx, db := x.ctx, x.db
	db.SetMaxOpenConns(1)
	// テスト時計なので DB 時刻の1 SELECT は発生しない。
	before := profileSelects(t, db)
	start := time.Now()
	p, err := x.reads.TrainerProfiles(ctx, "")
	mustFinance(t, err)
	delta := profileSelects(t, db) - before
	t.Logf("all %d horses / %d trainers: %s, %d SELECT excluding fixture clock", len(p.Horses), len(p.Trainers), time.Since(start), delta)
	all := p.AllStables.Total
	if delta != 3 || len(p.Horses) != 40 || len(p.Trainers) != 10 || all.Starts != dry.Starts || all.Generated != dry.Starts ||
		all.Wins != dry.Races || all.Gate.Observed != dry.Starts || all.Styles.Observed != dry.Starts || all.Gate.Delayed == 0 ||
		all.ByWeather[""].Starts != dry.Starts || all.PlaceStarts != 0 || p.AllStables.FourWeeks.Starts == 0 || p.AllStables.FourWeeks.Starts >= dry.Starts {
		t.Fatal("invalid generated profile projection", all.Starts, all.Generated, all.Gate.Observed, all.Styles.Observed, p.AllStables.FourWeeks.Starts)
	}
	for _, h := range p.Horses {
		s := dry.Samples.ByHorse[h.ID]
		if h.Total.Starts != s.Starts || h.Total.Wins != s.Wins || len(h.Recent) != 5 ||
			!h.Recent[0].Generated || h.Recent[0].OddsTenths == 0 || h.Recent[0].Comment == "" {
			t.Fatal("incorrect horse projection", h.ID)
		}
	}
	for _, trainer := range []bool{false, true} {
		ranked, err := x.reads.RacingRanking(ctx, trainer)
		mustFinance(t, err)
		if len(ranked) == 0 || ranked[0].Starts != ranked[0].Generated {
			t.Fatal("generated ranking missing")
		}
	}
	old, err := x.reads.TrainerProfiles(ctx, id)
	mustFinance(t, err)
	if old.AllStables.Total.Starts != 0 || !old.AsOf.Before(p.AsOf) {
		t.Fatal("older paper contaminated by later import")
	}
	result, err := x.reads.HistoryResult(ctx, historyID)
	mustFinance(t, err)
	if result.ID != historyID || result.Result == nil || len(result.Result.Finish) != len(result.Entries) || result.State != "" ||
		result.Standard != nil || !result.Cutoff.IsZero() {
		t.Fatal("invalid generated public result")
	}
	for _, dto := range []any{result, p} {
		data, err := json.Marshal(dto)
		mustFinance(t, err)
		for _, field := range []string{"Abilities", "Traits", "Seed", "Condition", "Probability", "Stamina", "Position", "InputDigest"} {
			if strings.Contains(string(data), `"`+field+`"`) {
				t.Fatal("private value in generated DTO", field)
			}
		}
	}
	discord := interfaces.NewRacingDiscord(x.reads, nil, "100")
	discord.SetPromptDB(db)
	c := x.dispatch(discord, x.command("race", "result", "race-id", historyID), "生成履歴")
	if !strings.Contains(c.text, "馬券発売なし") || !strings.Contains(c.text, historyID) {
		t.Fatal("generated result not labelled")
	}
	x.dispatch(discord, x.command("race", "horse", "id", p.Horses[0].ID), "生成履歴")
	x.dispatch(discord, x.command("race", "trainer", "id", p.Trainers[0].ID), "生成履歴")
	paper := func(race, want string) {
		t.Helper()
		buttons := interfaces.RacingPublicButtons(race)
		event := x.command("", ownerButton(&horseProfileClient{buttons: buttons}, "競馬新聞"))
		event.Message = &discordgo.Message{GuildID: "100", ChannelID: "200", Components: buttons}
		x.dispatch(discord, event, want)
	}
	paper(id, "N/A（0走）")
	// 通常の次走だけを進める。既存の出走間隔・調子は生成履歴と接続しない。
	x.clock.set(program.Races[0].Start)
	_, err = x.ops.Reconcile(ctx, true)
	mustFinance(t, err)
	next := usecase.FinanceRaceID(x.week.Format(racingDate), 2)
	recent, err := x.reads.TrainerProfiles(ctx, next)
	mustFinance(t, err)
	if recent.AllStables.Total.Generated != dry.Starts || recent.AllStables.Total.Starts != dry.Starts+len(program.Races[0].Entries) {
		t.Fatal("current newspaper missing live or generated result")
	}
	for _, h := range recent.Horses {
		if h.Target.Rest != racing.RestDebut {
			t.Fatal("history affected live condition", h.ID)
		}
	}
	paper(next, "・生成")
	x.dispatch(discord, x.command("race", "horse", "id", recent.Horses[0].ID, "race-id", next), "生成履歴")
	// 読み取りは当時の入力を使用し、現在の名前を過去に遡及させない。
	stored, err := x.repo.Master(ctx)
	mustFinance(t, err)
	first := result.Entries[0].HorseID
	for n, h := range stored.Horses {
		if h.ID == first {
			other := (n + 1) % len(stored.Horses)
			stored.Horses[n].Name, stored.Horses[other].Name = stored.Horses[other].Name, h.Name
			break
		}
	}
	x.exec("UPDATE racing_master SET snapshot=? WHERE id=1", ownerJSON(t, stored))
	preserved, err := x.reads.HistoryResult(ctx, historyID)
	mustFinance(t, err)
	if !reflect.DeepEqual(result, preserved) {
		t.Fatal("generated snapshot rewritten")
	}
}
