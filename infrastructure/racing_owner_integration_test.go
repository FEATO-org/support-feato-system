package infrastructure

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/db/sqlc"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/domain/repository"
	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

// DNSや本番への接続を避けるため、既存のローカル専用P5ガードを通した空DBでのみ実行。
type ownerDB struct {
	t       *testing.T
	ctx     context.Context
	db      *sql.DB
	clock   *p5Clock
	week    time.Time
	repo    *RacingRepository
	store   *RacingFinanceRepository
	reads   *usecase.RacingRead
	finance *usecase.RacingFinance
	ops     *usecase.RacingOperations
	seq     int
}

func newOwnerDB(t *testing.T, key string) *ownerDB {
	t.Helper()
	db := p5Database(t, "SFS_RACING_"+key+"_TEST_DSN")
	r, s, read := NewRacingRepository(db), NewRacingFinanceRepository(db), NewRacingReadRepository(db)
	clock := new(p5Clock)
	week := time.Date(2027, 1, 4, 0, 0, 0, 0, usecase.RacingJST())
	clock.set(week)
	r.clock, s.clock, read.clock = clock.now, clock.now, clock.now
	f := usecase.NewRacingFinanceWithSeedSource(s, true, func() (int64, error) { return 555, nil })
	return &ownerDB{t: t, ctx: t.Context(), db: db, clock: clock, week: week, repo: r, store: s, reads: usecase.NewRacingRead(read), finance: f, ops: usecase.NewRacingOperations(s, f), seq: 40000}
}
func (x *ownerDB) actor() usecase.RacingAdminActor {
	x.seq++
	return usecase.RacingAdminActor{GuildID: "100", UserID: "300000045", InteractionID: strconv.Itoa(x.seq)}
}
func (x *ownerDB) setup() {
	x.t.Helper()
	mustFinance(x.t, x.store.SaveRacingSettings(x.ctx, usecase.RacingSettings{GuildID: "100"}, x.actor()))
}
func (x *ownerDB) exec(q string, args ...any) {
	x.t.Helper()
	_, err := x.db.ExecContext(x.ctx, q, args...)
	mustFinance(x.t, err)
}
func (x *ownerDB) wantCount(n int, q string, args ...any) {
	x.t.Helper()
	if got := p5Count(x.t, x.db, q, args...); got != n {
		x.t.Fatalf("%s: got %d, want %d", q, got, n)
	}
}
func (x *ownerDB) preview(req racing.OwnerRequest) usecase.RacingOwnerConfirmation {
	x.t.Helper()
	req.Reason = "運用設定"
	c, err := x.store.PreviewOwnerChange(x.ctx, req, x.actor())
	mustFinance(x.t, err)
	return c
}
func (x *ownerDB) apply(req racing.OwnerRequest) usecase.RacingOwnerConfirmation {
	x.t.Helper()
	c := x.preview(req)
	mustFinance(x.t, x.store.ApplyOwnerChange(x.ctx, c, x.actor()))
	return c
}
func (x *ownerDB) activation(m racing.Master) racing.Schedule {
	x.t.Helper()
	s, err := racing.GenerateScheduleVersion(x.ctx, m, x.week, 100, nil, racing.SlotScheduleVersion, nil)
	mustFinance(x.t, err)
	mustFinance(x.t, x.repo.Confirm(x.ctx, s, time.Time{}))
	x.clock.set(s.Races[0].Start.Add(-time.Hour))
	preview, err := x.store.PreviewRacingActivation(x.ctx)
	mustFinance(x.t, err)
	mustFinance(x.t, x.store.ConfirmRacingActivation(x.ctx, preview, x.actor()))
	return s
}
func ownerJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	mustFinance(t, err)
	return string(raw)
}
func (x *ownerDB) noMoney() {
	x.t.Helper()
	x.wantCount(0, "SELECT (SELECT COUNT(*) FROM fgb_accounts)+(SELECT COUNT(*) FROM fgb_ledger)+(SELECT COUNT(*) FROM fgb_receipts WHERE operation_key NOT LIKE 'daily-skip:%')+(SELECT COUNT(*) FROM racing_tickets)")
}
func (x *ownerDB) parallelPrepare() {
	x.t.Helper()
	results := make(chan error, 4)
	for range 4 {
		go func() { results <- x.repo.PrepareRacingMasterData(x.ctx) }()
	}
	for range 4 {
		mustFinance(x.t, <-results)
	}
}

type ownerHandler interface {
	Handle(context.Context, interfaces.RacingInteractionClient, *discordgo.InteractionCreate) (bool, error)
}

func (x *ownerDB) command(root, sub string, args ...any) *discordgo.InteractionCreate {
	a := x.actor()
	event := &discordgo.Interaction{ID: a.InteractionID, GuildID: a.GuildID, ChannelID: "200", Member: &discordgo.Member{User: &discordgo.User{ID: a.UserID}}}
	if root == "" {
		event.Type = discordgo.InteractionMessageComponent
		event.Data = discordgo.MessageComponentInteractionData{CustomID: sub, ComponentType: discordgo.ButtonComponent}
	} else {
		o := &discordgo.ApplicationCommandInteractionDataOption{Name: sub, Type: discordgo.ApplicationCommandOptionSubCommand}
		for i := 0; i < len(args); i += 2 {
			opt := &discordgo.ApplicationCommandInteractionDataOption{Name: args[i].(string), Type: discordgo.ApplicationCommandOptionString, Value: args[i+1]}
			if n, ok := args[i+1].(int); ok {
				opt.Type, opt.Value = discordgo.ApplicationCommandOptionInteger, float64(n)
			}
			o.Options = append(o.Options, opt)
		}
		event.Type = discordgo.InteractionApplicationCommand
		event.Data = discordgo.ApplicationCommandInteractionData{Name: root, Options: []*discordgo.ApplicationCommandInteractionDataOption{o}}
	}
	if root != "race" {
		event.Member.Permissions = discordgo.PermissionAdministrator
	}
	return &discordgo.InteractionCreate{Interaction: event}
}
func (x *ownerDB) dispatch(h ownerHandler, event *discordgo.InteractionCreate, want string) *horseProfileClient {
	x.t.Helper()
	c := new(horseProfileClient)
	ok, err := h.Handle(x.ctx, c, event)
	mustFinance(x.t, err)
	if !ok || !c.private || !strings.Contains(c.text, want) || len(utf16.Encode([]rune(c.text))) > 2000 {
		x.t.Fatalf("wanted %q, got %q (private=%t)", want, c.text, c.private)
	}
	return c
}
func ownerButton(c *horseProfileClient, label string) string {
	for _, a := range c.buttons {
		for _, b := range a.(discordgo.ActionsRow).Components {
			if btn, ok := b.(discordgo.Button); ok && btn.Label == label {
				return btn.CustomID
			}
		}
	}
	return ""
}
func (x *ownerDB) prepared(h ownerHandler, args ...any) *horseProfileClient {
	x.t.Helper()
	c := x.dispatch(h, x.command("race-admin", "owner", args...), "馬主変更の確認")
	for ownerButton(c, "次へ") != "" {
		c = x.dispatch(h, x.command("", ownerButton(c, "次へ")), "ページ")
	}
	if ownerButton(c, "確認して実行") == "" {
		x.t.Fatal("missing apply")
	}
	return c
}

func TestRacingOwnersFreshMariaDB(t *testing.T) {
	x := newOwnerDB(t, "OWNERS")
	ctx := x.ctx
	// 初期化前のサーバー再照合、およびジョブから呼ぶ通常初期化（候補の52週検証を含む）。
	status, err := x.ops.Reconcile(ctx, true)
	mustFinance(t, err)
	if status.Mode != usecase.RacingUnconfigured {
		t.Fatal(status.Mode)
	}
	x.setup()
	admin := interfaces.NewRacingAdminDiscord(x.store, nil, nil, x.ops, []string{"100"}, nil)
	x.dispatch(admin, x.command("race-admin", "owner", "action", "list"), "未初期化")
	public := interfaces.NewRacingDiscord(x.reads, nil, "100")
	public.SetPromptDB(x.db)
	public.SetModeReader(x.store.RacingMode)
	x.dispatch(public, x.command("race", "owners"), "初期設定中")
	x.wantCount(1, "SELECT COUNT(*) FROM racing_owners WHERE kind='system'")
	x.wantCount(0, "SELECT COUNT(*) FROM racing_horse_ownerships")
	init, err := usecase.NewRacing(x.repo).InitializeVersion(ctx, 7301, false, racing.V9MasterVersion)
	mustFinance(t, err)
	m := init.Master
	x.parallelPrepare()
	x.wantCount(40, "SELECT COUNT(*) FROM racing_horse_ownerships WHERE active=1 AND owner_id=1")
	x.dispatch(admin, x.command("race-admin", "owner", "action", "show", "id", 1), "現在の所有馬 40頭")
	x.clock.set(x.week.Add(time.Minute))
	// 実際の slash → 1ページずつ確認 → ボタン。確認前には管理監査・所有テーブルの変更なし。
	generate := []any{"action", "generate-allocate", "reason", "初期配分", "owners", 1, "seed", "789", "replace", "1=初代牧場|カナ|prefix"}
	p := x.prepared(admin, generate...)
	confirm := ownerButton(p, "確認して実行")
	for _, modify := range []func(*discordgo.InteractionCreate){
		func(i *discordgo.InteractionCreate) { i.Member.Permissions = 0 }, func(i *discordgo.InteractionCreate) { i.GuildID = "101" },
		func(i *discordgo.InteractionCreate) { i.Member.User.ID = "999" }, func(i *discordgo.InteractionCreate) { i.ChannelID = "299" },
	} {
		i := x.command("", confirm)
		modify(i)
		c := x.dispatch(admin, i, "")
		if strings.Contains(c.text, "確定しました") {
			t.Fatal(c.text)
		}
	}
	x.dispatch(admin, x.command("", ownerButton(p, "取り消す")), "変更はありません")
	x.dispatch(admin, x.command("", confirm), "再度プレビュー")
	x.wantCount(0, "SELECT COUNT(*) FROM racing_management_audit WHERE operation='owner-change'")
	x.wantCount(1, "SELECT COUNT(*) FROM racing_owners")
	p = x.prepared(admin, generate...)
	click := x.command("", ownerButton(p, "確認して実行"))
	for range 2 {
		x.dispatch(admin, click, "移動40頭")
	}
	x.wantCount(1, "SELECT COUNT(*) FROM racing_management_audit WHERE operation='owner-change' AND actor_id=? AND interaction_id=? AND after_state LIKE '%初期配分%'", click.Member.User.ID, click.ID)
	x.wantCount(40, "SELECT COUNT(*) FROM racing_horse_ownerships WHERE owner_id=2 AND active=1")
	x.parallelPrepare()
	x.noMoney()
	s := x.activation(m)
	id := usecase.FinanceRaceID(x.week.Format(racingDate), 1)
	first := s.Races[0].Entries[0].HorseID
	card, err := x.reads.Next(ctx)
	mustFinance(t, err)
	if !card.Owners.Current || card.Owners.Open[first].Name != "初代牧場" {
		t.Fatal(card.Owners)
	}
	selectFirst := func(c *horseProfileClient) *discordgo.InteractionCreate {
		t.Helper()
		menu := c.buttons[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
		event := x.command("", menu.CustomID)
		event.Member.Permissions = 0
		event.Data = discordgo.MessageComponentInteractionData{CustomID: menu.CustomID, ComponentType: discordgo.SelectMenuComponent, Values: []string{menu.Options[0].Value}}
		return event
	}
	list := x.dispatch(public, x.command("race", "owners", "search", "ｶﾅ"), "初代牧場")
	detail := x.dispatch(public, selectFirst(list), "現在の所有馬 40頭")
	x.dispatch(public, x.command("", ownerButton(detail, "次へ")), "2 / ")
	horse := x.dispatch(public, selectFirst(detail), "馬主（現在）：初代牧場")
	x.dispatch(public, x.command("", ownerButton(horse, "馬主詳細（現在）")), "現在の所有馬 40頭")
	x.dispatch(public, x.command("race", "owner", "id", 2), "現在の所有馬 40頭")
	x.dispatch(public, x.command("race", "owner", "id", 1), "所有馬なし")
	x.dispatch(public, x.command("race", "horse", "id", first), "初代牧場")
	assign := racing.OwnerRequest{Action: "assign", ID: 1, Horses: []int{first}, Reason: "運営へ"}
	stale := x.preview(assign)
	failSnapshot := func() {
		x.exec("CREATE TRIGGER fail_snapshot BEFORE INSERT ON racing_race_owners FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='snapshot fixture'")
	}
	failSnapshot()
	if _, err = x.finance.Open(ctx, id); err == nil || !strings.Contains(err.Error(), "snapshot fixture") {
		t.Fatal(err)
	}
	x.wantCount(0, "SELECT COUNT(*) FROM racing_finance_races")
	x.exec("DROP TRIGGER fail_snapshot")
	opened, err := x.finance.Open(ctx, id)
	mustFinance(t, err)
	expectFinance(t, x.store.ApplyOwnerChange(ctx, stale, x.actor()), usecase.ErrRacingConfirmationChanged)
	_, err = x.store.PreviewOwnerChange(ctx, assign, x.actor())
	expectFinance(t, err, racing.ErrOwnerLocked)
	x.parallelPrepare()
	x.clock.set(opened.Cutoff)
	_, err = x.finance.Close(ctx, id)
	mustFinance(t, err)
	edit := func(name string) {
		t.Helper()
		p := x.prepared(admin, "action", "edit", "id", 2, "name", name, "reason", "新名義")
		x.dispatch(admin, x.command("", ownerButton(p, "確認して実行")), "確定しました")
	}
	edit("発走牧場")
	start := opened.Scheduled.Add(30 * time.Second)
	x.clock.set(start)
	failSnapshot()
	if _, err = x.finance.Start(ctx, id); err == nil || !strings.Contains(err.Error(), "snapshot fixture") {
		t.Fatal(err)
	}
	x.wantCount(1, "SELECT COUNT(*) FROM racing_finance_races WHERE state='BettingClosed' AND actual_start_us=0")
	x.exec("DROP TRIGGER fail_snapshot")
	_, err = x.finance.Start(ctx, id)
	mustFinance(t, err)
	x.wantCount(len(opened.Entries), "SELECT COUNT(*) FROM racing_race_owners WHERE stage='start' AND frozen_us=?", start.UnixMicro())
	x.parallelPrepare()
	x.clock.set(start.Add(time.Second))
	edit("現在牧場")
	_, err = x.finance.ConfirmResult(ctx, id)
	mustFinance(t, err)
	_, err = x.finance.SettleRace(ctx, id)
	mustFinance(t, err)
	x.clock.set(start.Add(time.Minute))
	x.apply(assign)
	x.parallelPrepare()
	card, err = x.reads.Card(ctx, id)
	mustFinance(t, err)
	if card.Owners.Current || card.Owners.Legacy || card.Owners.Open[first].Name != "初代牧場" || card.Owners.Start[first].Name != "発走牧場" {
		t.Fatal(card.Owners)
	}
	data, err := x.reads.RacingOwners(ctx, true)
	mustFinance(t, err)
	if data.Owners[0].Starts != 0 || len(data.Owners[0].Horses) != 1 || data.Owners[1].Starts != len(opened.Entries) || data.Owners[1].Wins != 1 || data.Owners[1].Name != "現在牧場" {
		t.Fatal(data)
	}
	for _, bad := range []string{"Seed", "Ability", "Condition", "Traits", "Discord", "300000045", "Odds", "Payout"} {
		if strings.Contains(ownerJSON(t, data), bad) {
			t.Fatal("public leak", bad)
		}
	}
	x.dispatch(public, x.command("race", "horse", "id", first), "FRA")
	x.dispatch(public, x.command("race", "horse", "id", first, "race-id", id), "初代牧場")
	x.dispatch(public, x.command("race", "result", "race-id", id), "発走牧場")
	x.dispatch(public, x.command("race", "owner", "id", 2), "現在牧場")
	// 更新前と同じ独立入力から番組・固定オッズ・結果を照合し、JSON本体には名義を混ぜない。
	direct, err := racing.GenerateScheduleVersion(ctx, m, x.week, 100, nil, racing.SlotScheduleVersion, nil)
	mustFinance(t, err)
	x.wantCount(1, "SELECT COUNT(*) FROM racing_schedules WHERE snapshot=?", ownerJSON(t, direct))
	x.wantCount(1, "SELECT COUNT(*) FROM racing_master WHERE snapshot=?", ownerJSON(t, m))
	legacy := ownerOldFrozen(t, m, s)
	result, err := racing.RunRace(*legacy.Input)
	mustFinance(t, err)
	x.wantCount(1, "SELECT COUNT(*) FROM racing_finance_races WHERE id=? AND frozen=? AND result=?", id, ownerJSON(t, legacy), ownerJSON(t, result))
	// 取消で架空の発走時情報を作らない。
	id2 := usecase.FinanceRaceID(x.week.Format(racingDate), 2)
	_, err = x.finance.Open(ctx, id2)
	mustFinance(t, err)
	_, err = x.finance.CancelRace(ctx, id2, "テスト中止")
	mustFinance(t, err)
	_, err = x.finance.SettleRace(ctx, id2)
	mustFinance(t, err)
	x.wantCount(0, "SELECT COUNT(*) FROM racing_race_owners WHERE race_id=? AND stage='start'", id2)
	x.noMoney()
	x.parallelPrepare()
	// 新版の欠損を旧競走として取り扱わない（ローカル試験DBだけで障害を注入）。
	x.exec("DELETE FROM racing_race_owners WHERE race_id=? AND horse_id=? AND stage='open'", id, first)
	_, err = x.reads.Card(ctx, id)
	expectFinance(t, err, racing.ErrOwnerIntegrity)
	_, err = x.reads.HorseProfiles(ctx, id)
	expectFinance(t, err, racing.ErrOwnerIntegrity)
	expectFinance(t, x.repo.PrepareRacingMasterData(ctx), racing.ErrOwnerIntegrity)
}

// 旧バイナリが保存していた読取可能なJSON。名義の型・テーブルは参照しない。
func ownerOldFrozen(t *testing.T, m racing.Master, s racing.Schedule) financeFrozen {
	t.Helper()
	race := s.Races[0]
	in := &racing.EngineInput{RaceID: usecase.FinanceRaceID(s.Week.Format(racingDate), 1), Race: race, EngineVersion: racing.EngineVersion, ConfigVersion: racing.EngineConfigVersion2, Seed: 555}
	for _, c := range m.Courses {
		if c.ID == race.CourseID {
			in.Course = c
		}
	}
	horses, trainers := map[int]racing.Horse{}, map[int]racing.Trainer{}
	for _, h := range m.Horses {
		horses[h.ID] = h
	}
	for _, tr := range m.Trainers {
		trainers[tr.ID] = tr
	}
	f := financeFrozen{MasterVersion: m.Version, Input: in}
	for _, e := range race.Entries {
		h := horses[e.HorseID]
		tr := trainers[h.TrainerID]
		cond, err := racing.DrawSlotCondition(race.Start, nil, tr.Traits, 555)
		mustFinance(t, err)
		in.Entries = append(in.Entries, racing.EngineEntry{Number: e.Number, Horse: h, Trainer: tr, Condition: cond.Condition})
		f.Conditions = append(f.Conditions, usecase.FinanceCondition{HorseID: h.ID, Snapshot: cond, Seed: 555})
	}
	odds, err := racing.CalculateOdds(*in)
	mustFinance(t, err)
	f.Odds = &odds
	return f
}
func TestRacingOwnerUpgradeMariaDB(t *testing.T) {
	for _, tc := range []struct{ key, state string }{{"OWNER_UPGRADE", "BettingOpen"}, {"OWNER_RUNNING", "Running"}} {
		t.Run(tc.state, func(t *testing.T) {
			x := newOwnerDB(t, tc.key)
			ctx := x.ctx
			x.setup()
			m, err := racing.GenerateMasterVersion(7301, racing.V9MasterVersion)
			mustFinance(t, err)
			s, err := racing.GenerateScheduleVersion(ctx, m, x.week, 100, nil, racing.SlotScheduleVersion, nil)
			mustFinance(t, err)
			q := sqlc.New(x.db)
			mustFinance(t, q.CreateRacingMaster(ctx, sqlc.CreateRacingMasterParams{GenerationVersion: m.Version, GenerationSeed: m.Seed, Snapshot: ownerJSON(t, m)}))
			expectFinance(t, x.repo.Confirm(ctx, s, time.Time{}), racing.ErrOwnerIntegrity)
			mustFinance(t, q.CreateRacingSchedule(ctx, sqlc.CreateRacingScheduleParams{WeekKey: x.week.Format(racingDate), GenerationVersion: s.Version, GenerationSeed: s.Seed, Snapshot: ownerJSON(t, s)}))
			f := ownerOldFrozen(t, m, s)
			start, id := s.Races[0].Start, f.Input.RaceID
			at := start.Add(-15 * time.Minute)
			var actual int64
			if tc.state == "Running" {
				actual = start.UnixMicro()
				at = start.Add(time.Second)
			}
			x.exec("INSERT INTO racing_operations(id,first_week,activated_us) VALUES(1,?,?)", x.week.Format(racingDate), x.week.UnixMicro())
			x.exec("INSERT INTO racing_finance_races(id,week_start,slot,scheduled_us,opened_us,actual_start_us,settled_us,state,schedule_version,frozen,cancellation_reason) VALUES (?,?,1,?,?,?,0,?,?,?,'')", id, x.week.Format(racingDate), start.UnixMicro(), start.Add(-time.Hour).UnixMicro(), actual, tc.state, s.Version, ownerJSON(t, f))
			x.clock.set(at)
			x.parallelPrepare()
			x.wantCount(len(m.Horses), "SELECT COUNT(*) FROM racing_horse_ownerships WHERE owner_id=1 AND valid_from_us=?", at.UnixMicro())
			x.wantCount(1, "SELECT COUNT(*) FROM racing_management_audit WHERE operation='owner-bind'")
			x.clock.set(at.Add(time.Second))
			c := x.apply(racing.OwnerRequest{Action: "generate-allocate", Generate: 2, Seed: 555, NewOnly: true})
			if len(c.Plan.Excluded) != len(f.Input.Entries) || c.Plan.Remaining != len(f.Input.Entries) {
				t.Fatal(c.Plan.Excluded)
			}
			if actual == 0 {
				x.clock.set(start.Add(-5 * time.Minute))
				_, err = x.finance.Close(ctx, id)
				mustFinance(t, err)
				x.clock.set(start)
				_, err = x.finance.Start(ctx, id)
				mustFinance(t, err)
			}
			x.clock.set(start.Add(time.Minute))
			_, err = x.finance.ConfirmResult(ctx, id)
			mustFinance(t, err)
			_, err = x.finance.SettleRace(ctx, id)
			mustFinance(t, err)
			x.clock.set(start.Add(2 * time.Minute))
			x.apply(racing.OwnerRequest{Action: "allocate", Targets: []int{2}})
			x.parallelPrepare()
			x.wantCount(0, "SELECT COUNT(*) FROM racing_race_owners")
			x.wantCount(1, "SELECT COUNT(*) FROM racing_finance_races WHERE id=? AND frozen=?", id, ownerJSON(t, f))
			x.wantCount(1, "SELECT COUNT(*) FROM racing_master WHERE snapshot=?", ownerJSON(t, m))
			x.wantCount(1, "SELECT COUNT(*) FROM racing_schedules WHERE snapshot=?", ownerJSON(t, s))
			card, err := x.reads.Card(ctx, id)
			mustFinance(t, err)
			if !card.Owners.Legacy || len(card.Owners.Start) != 0 || len(card.Owners.Open) != 0 {
				t.Fatal(card.Owners)
			}
			public := interfaces.NewRacingDiscord(x.reads, nil, "100")
			public.SetPromptDB(x.db)
			x.dispatch(public, x.command("race", "result", "race-id", id), "馬主（発走時）：記録なし")
			b, err := x.reads.HorseProfiles(ctx, id)
			mustFinance(t, err)
			for _, h := range b.Horses {
				if h.Owner.ID != 0 {
					t.Fatal(h.Owner)
				}
			}
			d, err := x.reads.RacingOwners(ctx, true)
			mustFinance(t, err)
			for _, o := range d.Owners {
				if o.Starts != 0 || o.Wins != 0 {
					t.Fatal(o)
				}
			}
			x.noMoney()
		})
	}
}
func TestRacingOwnerConflictMariaDB(t *testing.T) {
	x := newOwnerDB(t, "OWNER_CONFLICT")
	ctx := x.ctx
	x.setup()
	m, err := racing.GenerateMasterVersion(7301, racing.V9MasterVersion)
	mustFinance(t, err)
	fail := func() {
		x.exec("CREATE TRIGGER fail_ownership BEFORE INSERT ON racing_horse_ownerships FOR EACH ROW BEGIN IF NEW.horse_id=" + strconv.Itoa(m.Horses[4].ID) + " THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='ownership fixture'; END IF; END")
	}
	fail()
	if err = x.repo.Initialize(ctx, m); err == nil || !strings.Contains(err.Error(), "ownership fixture") {
		t.Fatal(err)
	}
	x.wantCount(0, "SELECT (SELECT COUNT(*) FROM racing_master)+(SELECT COUNT(*) FROM racing_owners)+(SELECT COUNT(*) FROM racing_owner_state)+(SELECT COUNT(*) FROM racing_horse_ownerships)")
	x.exec("DROP TRIGGER fail_ownership")
	assertRacingConcurrentInsert(t, repository.ErrRacingMasterExists, func() error { return x.repo.Initialize(ctx, m) })
	x.clock.set(x.week.Add(time.Minute))
	req := racing.OwnerRequest{Action: "generate-allocate", Generate: 3, NewOnly: true, Seed: 555}
	c := x.preview(req)
	actor := x.actor()
	fail()
	if err = x.store.ApplyOwnerChange(ctx, c, actor); err == nil || !strings.Contains(err.Error(), "ownership fixture") {
		t.Fatal(err)
	}
	x.wantCount(1, "SELECT COUNT(*) FROM racing_owners")
	x.wantCount(len(m.Horses), "SELECT COUNT(*) FROM racing_horse_ownerships")
	x.wantCount(0, "SELECT COUNT(*) FROM racing_management_audit WHERE operation='owner-change'")
	x.exec("DROP TRIGGER fail_ownership")
	x.parallelPrepare()
	x.clock.set(x.week.Add(3 * time.Minute))
	expectFinance(t, x.store.ApplyOwnerChange(ctx, c, actor), usecase.ErrRacingConfirmationChanged)
	c = x.preview(req)
	mustFinance(t, x.store.ApplyOwnerChange(ctx, c, actor))
	mustFinance(t, x.store.ApplyOwnerChange(ctx, c, actor))
	altered := c
	altered.Request.Reason = "別操作"
	expectFinance(t, x.store.ApplyOwnerChange(ctx, altered, actor), usecase.ErrFinanceConflict)
	x.clock.set(x.week.Add(4 * time.Minute))
	first := m.Horses[0].ID
	race := x.preview(racing.OwnerRequest{Action: "assign", ID: 1, Horses: []int{first}})
	results := make(chan error, 2)
	for range 2 {
		go func(a usecase.RacingAdminActor) { results <- x.store.ApplyOwnerChange(ctx, race, a) }(x.actor())
	}
	a, b := <-results, <-results
	if a != nil {
		a, b = b, a
	}
	if a != nil || !errors.Is(b, usecase.ErrRacingConfirmationChanged) {
		t.Fatal(a, b)
	}
	x.wantCount(1, "SELECT COUNT(*) FROM racing_horse_ownerships WHERE horse_id=? AND owner_id=1 AND active=1", first)
	x.wantCount(2, "SELECT COUNT(*) FROM racing_management_audit WHERE operation='owner-change'")
	x.wantCount(2, "SELECT COUNT(*) FROM racing_horse_ownerships a JOIN racing_horse_ownerships b ON a.horse_id=b.horse_id AND a.valid_to_us=b.valid_from_us WHERE a.horse_id=?", first)
	// DB自体も現在期間の競合を拒否する。
	if _, err = x.db.ExecContext(ctx, "INSERT INTO racing_horse_ownerships(horse_id,owner_id,valid_from_us,active) VALUES(?,2,?,1)", first, x.week.Add(time.Hour).UnixMicro()); !duplicateKey(err) {
		t.Fatalf("missing unique constraint: %v", err)
	}
	x.parallelPrepare()
	_, err = usecase.NewRacing(x.repo).Initialize(ctx, 999, false)
	expectFinance(t, err, repository.ErrRacingMasterExists)
	x.wantCount(2*len(m.Horses)+1, "SELECT COUNT(*) FROM racing_horse_ownerships")
	x.clock.set(x.week.Add(5 * time.Minute))
	reg := racing.OwnerRequest{Action: "register", Identity: racing.OwnerIdentity{Name: "原野牧場"}, Horses: []int{first}}
	pending := x.preview(reg)
	settings, err := x.store.RacingSettings(ctx)
	mustFinance(t, err)
	settings.ChannelID = "200"
	mustFinance(t, x.store.SaveRacingSettings(ctx, settings, x.actor()))
	expectFinance(t, x.store.ApplyOwnerChange(ctx, pending, x.actor()), usecase.ErrRacingConfirmationChanged)
	x.apply(reg)
	x.wantCount(1, "SELECT COUNT(*) FROM racing_horse_ownerships WHERE horse_id=? AND active=1 AND owner_id=5", first)
	x.parallelPrepare()
	x.noMoney()
	x.exec("DELETE FROM racing_horse_ownerships WHERE horse_id=? AND active=1", first)
	expectFinance(t, x.repo.PrepareRacingMasterData(ctx), racing.ErrOwnerIntegrity)
	_, err = x.reads.RacingOwners(ctx, false)
	expectFinance(t, err, racing.ErrOwnerIntegrity)
	x.wantCount(0, "SELECT COUNT(*) FROM racing_horse_ownerships WHERE horse_id=? AND active=1", first)
}
