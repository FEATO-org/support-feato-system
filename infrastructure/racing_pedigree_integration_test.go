package infrastructure

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/db/sqlc"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/domain/repository"
	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

// 馬主の隔離DB・擬似時計・Discord受付の試験器を共用する。専用の空DB以外を拒否。
func pedigreeDB(t *testing.T, key string) *ownerDB {
	t.Helper()
	x := newOwnerDB(t, key)
	x.wantCount(0, "SELECT (SELECT COUNT(*) FROM racing_pedigree_horses)+(SELECT COUNT(*) FROM racing_pedigree_state)+(SELECT COUNT(*) FROM racing_management_audit)+(SELECT COUNT(*) FROM racing_settings)")
	return x
}

func TestPedigreeFreshMariaDB(t *testing.T) {
	x := pedigreeDB(t, "PEDIGREE")
	ctx := x.ctx
	admin := interfaces.NewRacingAdminDiscord(x.store, nil, nil, x.ops, []string{"100"}, nil)
	public := interfaces.NewRacingDiscord(x.reads, nil, "100")
	public.SetPromptDB(x.db)
	public.SetModeReader(x.store.RacingMode)
	cmd := func(args ...any) *discordgo.InteractionCreate { return x.command("race-admin", "pedigree", args...) }
	click := func(c *horseProfileClient, label string) *discordgo.InteractionCreate {
		t.Helper()
		key := ownerButton(c, label)
		if key == "" || len(key) > 100 {
			t.Fatal("missing button", label, c.text)
		}
		return x.command("", key)
	}
	selectID := func(c *horseProfileClient, id string) *discordgo.InteractionCreate {
		t.Helper()
		menu := c.buttons[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
		event := x.command("", menu.CustomID)
		event.Member.Permissions = 0
		event.Data = discordgo.MessageComponentInteractionData{CustomID: menu.CustomID, ComponentType: discordgo.SelectMenuComponent, Values: []string{id}}
		return event
	}
	apply := func(args ...any) {
		t.Helper()
		p := x.dispatch(admin, cmd(append(args, "reason", "血統設定")...), "血統変更の確認")
		x.dispatch(admin, click(p, "確認して実行"), "確定しました")
	}
	_, err := x.ops.Reconcile(ctx, false)
	mustFinance(t, err)
	x.dispatch(admin, cmd("action", "list"), "setup")
	x.setup()
	x.dispatch(admin, cmd("action", "list"), "未初期化")
	x.dispatch(public, x.command("race", "pedigree"), "初期設定中")
	x.dispatch(admin, cmd("action", "register", "name", "アサカゼ", "sex", "male", "reason", "登録"), "未初期化")
	x.wantCount(0, "SELECT COUNT(*) FROM racing_pedigree_horses")
	init, err := usecase.NewRacing(x.repo).InitializeVersion(ctx, 7301, false, racing.V9MasterVersion)
	mustFinance(t, err)
	m := init.Master
	x.parallelPrepare()
	x.wantCount(len(m.Horses), "SELECT COUNT(DISTINCT race_horse_id) FROM racing_pedigree_horses WHERE race_horse_id=pedigree_horse_id AND pedigree_name IS NULL AND pedigree_sex IS NULL AND sire_id IS NULL AND dam_id IS NULL")
	x.wantCount(1, "SELECT COUNT(*) FROM racing_management_audit WHERE operation='pedigree-bind'")
	x.dispatch(admin, cmd("action", "list", "page", 5), "5 / 5 ページ")
	x.dispatch(admin, cmd("action", "show", "id", "P1"), "父 不明｜母 不明")
	x.dispatch(admin, cmd("action", "edit", "id", "P1", "name", "ヨソノウマ", "reason", "改名"), "改名はできません")
	// 実際のコマンドを介し、プレビュー時に累積した名義・運営・監査を含め書込ゼロとする。
	start := func() *discordgo.InteractionCreate {
		return cmd("action", "edit", "id", "P1", "sire", "new:ｱｻｶｾﾞ", "dam", "new:ユウナミ", "reason", "二頭の追加")
	}
	sl := start()
	sl.Member.Permissions = 0
	x.dispatch(admin, sl, "利用できません")
	p := x.dispatch(admin, start(), "父：不明 → P41 アサカゼ")
	if !strings.Contains(p.text, "母：不明 → P42 ユウナミ") || !strings.Contains(p.text, "変更後の3代血統表") || !strings.Contains(p.text, "父 P41 アサカゼ｜母 P42 ユウナミ") {
		t.Fatal(p.text)
	}
	for _, mutate := range []func(*discordgo.InteractionCreate){
		func(i *discordgo.InteractionCreate) { i.Member.Permissions = 0 },
		func(i *discordgo.InteractionCreate) { i.Member.User.Bot = true },
		func(i *discordgo.InteractionCreate) { i.Member.User.ID = "400" },
		func(i *discordgo.InteractionCreate) { i.ChannelID = "900" },
		func(i *discordgo.InteractionCreate) { i.GuildID = "910" },
	} {
		i := click(p, "確認して実行")
		mutate(i)
		if got := x.dispatch(admin, i, ""); strings.Contains(got.text, "確定しました") {
			t.Fatal(got.text)
		}
	}
	x.dispatch(admin, click(p, "取り消す"), "変更はありません")
	x.dispatch(admin, click(p, "確認して実行"), "再度プレビュー")
	p = x.dispatch(admin, start(), "血統変更の確認")
	x.clock.set(x.week.Add(2 * time.Minute))
	x.dispatch(admin, click(p, "確認して実行"), "期限切れ")
	x.wantCount(0, "SELECT COUNT(*) FROM racing_management_audit WHERE operation='pedigree-change'")
	x.wantCount(40, "SELECT COUNT(*) FROM racing_pedigree_horses WHERE revision=1")
	x.wantCount(0, "SELECT COUNT(*) FROM racing_discord_prompts")
	slash := start()
	p = x.dispatch(admin, slash, "血統変更の確認")
	confirm := click(p, "確認して実行")
	for range 2 {
		x.dispatch(admin, confirm, "P1 "+m.Horses[0].Name+" の血統情報を確定")
	}
	x.dispatch(admin, slash, "再度プレビュー")
	x.dispatch(admin, click(p, "確認して実行"), "再度プレビュー")
	x.wantCount(1, "SELECT COUNT(*) FROM racing_management_audit WHERE operation='pedigree-change' AND actor_id=? AND interaction_id=? AND created_us=? AND JSON_UNQUOTE(JSON_EXTRACT(after_state,'$.from'))=? AND after_state LIKE '%二頭の追加%'", confirm.Member.User.ID, confirm.ID, x.week.Add(2*time.Minute).UnixMicro(), slash.ID)
	x.wantCount(42, "SELECT COUNT(*) FROM racing_pedigree_horses")
	x.wantCount(1, "SELECT COUNT(*) FROM racing_pedigree_horses WHERE race_horse_id=1 AND sire_id=41 AND dam_id=42 AND revision=2")
	// 同名をIDと性別で区別。部分設定・全兄弟・半兄弟・世代を超えた共有を表現。
	apply("action", "register", "name", "ユウナミ", "sex", "female")
	x.dispatch(admin, cmd("action", "list", "search", "ﾕｳﾅﾐ", "sex", "female"), "2頭")
	x.dispatch(admin, cmd("action", "list", "search", "ユウナミ", "sex", "male"), "0頭")
	x.dispatch(admin, cmd("action", "list", "search", "P43"), "P43 ユウナミ")
	apply("action", "edit", "id", "P2", "sire", "P41", "dam", "P42")
	apply("action", "edit", "id", "P3", "sire", "P41")
	apply("action", "edit", "id", "P4", "sire", "P41", "dam", "P43")
	for i := 5; i <= 10; i++ {
		apply("action", "edit", "id", fmt.Sprintf("P%d", i), "sire", "P41")
	}
	apply("action", "edit", "id", "P41", "sire", "new:ヒカリ")
	apply("action", "edit", "id", "P42", "sire", "P44")
	apply("action", "edit", "id", "P44", "dam", "new:カナデ", "name", "ホシカゲ")
	apply("action", "edit", "id", "P45", "sire", "new:ナツ")
	x.dispatch(admin, cmd("action", "edit", "id", "P46", "sire", "P41", "reason", "循環確認"), "循環")
	x.dispatch(admin, cmd("action", "edit", "id", "P1", "sire", "P42", "reason", "父確認"), "父は牡")
	x.dispatch(admin, cmd("action", "show", "id", "P41"), "直接産駒 10頭")
	for _, h := range m.Horses {
		if h.Sex == "male" && h.ID != 11 {
			apply("action", "edit", "id", "P11", "sire", fmt.Sprintf("P%d", h.ID))
			x.dispatch(admin, cmd("action", "show", "id", "P11"), "父 P"+strconv.Itoa(h.ID)+" "+h.Name)
			break
		}
	}
	x.parallelPrepare()
	x.activation(m)
	horse := x.dispatch(public, x.command("race", "horse", "id", 1), "父 P41 アサカゼ｜母 P42 ユウナミ")
	if ownerButton(horse, "馬主詳細（現在）") == "" || !strings.Contains(horse.text, "FRA") {
		t.Fatal("owner lost")
	}
	tree := x.dispatch(public, click(horse, "血統表（現在）"), "3代血統表（現在の登録）")
	if strings.Count(tree.text, "P44 ホシカゲ") != 2 || strings.Count(tree.text, "P45 カナデ") != 2 || strings.Contains(tree.text, "P46") {
		t.Fatal(tree.text)
	}
	father := x.dispatch(public, selectID(tree, "P41"), "血統専用・競走記録対象外")
	if ownerButton(father, "競走馬詳細") != "" || strings.Contains(father.text, "0勝") {
		t.Fatal(father.text)
	}
	first := x.dispatch(public, click(father, "直接産駒"), "1 / 2 ページ")
	last := x.dispatch(public, click(first, "次へ"), "2 / 2 ページ")
	x.dispatch(public, click(last, "前へ"), "1 / 2 ページ")
	child := x.dispatch(public, selectID(last, "P10"), "競走馬ID 10")
	x.dispatch(public, click(child, "競走馬詳細"), "父 P41 アサカゼ｜母 不明")
	siblings := x.dispatch(public, click(tree, "兄弟・片親共通"), "全兄弟｜P2")
	if !strings.Contains(siblings.text, "半兄弟｜P4") || !strings.Contains(siblings.text, "片親共通（他方不明）｜P3") {
		t.Fatal(siblings.text)
	}
	x.dispatch(public, x.command("race", "pedigree", "id", "P45"), "父 P46 ナツ")
	x.dispatch(public, x.command("race", "pedigree", "horse-id", 1), "父 P41 アサカゼ")
	x.dispatch(public, x.command("race", "pedigree"), "血統馬一覧")
	x.dispatch(public, x.command("race", "pedigree", "id", "P99"), "血統馬が見つかりません")
	x.dispatch(public, x.command("race", "horse", "id", 41), "見つかりません")
	x.dispatch(public, x.command("race", "owner", "id", 1), "現在の所有馬 40頭")
	if _, err = x.db.ExecContext(ctx, "DELETE FROM racing_pedigree_horses WHERE pedigree_horse_id=41"); err == nil {
		t.Fatal("deleted a referenced parent")
	}
	apply("action", "edit", "id", "P1", "dam", "P43")
	apply("action", "edit", "id", "P1", "sire", "clear")
	x.dispatch(public, x.command("race", "horse", "id", 1), "父 不明｜母 P43 ユウナミ")
	apply("action", "edit", "id", "P1", "dam", "clear")
	x.dispatch(public, x.command("race", "horse", "id", 1), "父 不明｜母 不明")
	x.dispatch(public, x.command("race", "pedigree", "id", "P41"), "直接産駒 9頭")
	x.parallelPrepare()
	x.wantCount(46, "SELECT COUNT(*) FROM racing_pedigree_horses")
	x.wantCount(1, "SELECT COUNT(*) FROM racing_master WHERE snapshot=?", ownerJSON(t, m))
	x.wantCount(40, "SELECT COUNT(*) FROM racing_horse_ownerships WHERE owner_id=1 AND active=1")
	x.noMoney()
	// 同じスナップショット内の一括取得。履歴生成の有無によらず追加1 SELECTだけ。
	x.db.SetMaxOpenConns(1)
	begin := profileSelects(t, x.db)
	_, err = x.reads.HorseProfiles(ctx, "")
	mustFinance(t, err)
	base := profileSelects(t, x.db) - begin
	begin = profileSelects(t, x.db)
	profiles, err := x.reads.CurrentHorseProfiles(ctx)
	mustFinance(t, err)
	current := profileSelects(t, x.db) - begin
	begin = profileSelects(t, x.db)
	_, err = x.reads.Pedigree(ctx, 41, 0)
	mustFinance(t, err)
	treeReads := profileSelects(t, x.db) - begin
	if len(profiles.Horses) != 40 || current != base+1 || treeReads > 4 {
		t.Fatal(len(profiles.Horses), base, current, treeReads)
	}
	t.Logf("馬詳細：既存%d + 父母1、血統表・産駒・兄弟一括%d SELECT（試験時計）", base, treeReads)
}

func pedigreePreview(x *ownerDB, r racing.PedigreeRequest) usecase.RacingPedigreeConfirmation {
	x.t.Helper()
	r.Reason = "運用設定"
	c, err := x.store.PreviewPedigreeChange(x.ctx, r, x.actor())
	mustFinance(x.t, err)
	return c
}

func TestPedigreeConflictMariaDB(t *testing.T) {
	x := pedigreeDB(t, "PEDIGREE_CONFLICT")
	ctx := x.ctx
	x.setup()
	m, err := racing.GenerateMasterVersion(7301, racing.V9MasterVersion)
	mustFinance(t, err)
	x.exec("CREATE TRIGGER fail_binding BEFORE INSERT ON racing_pedigree_horses FOR EACH ROW BEGIN IF NEW.race_horse_id=7 THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='binding fixture'; END IF; END")
	if err = x.repo.Initialize(ctx, m); err == nil || !strings.Contains(err.Error(), "binding fixture") {
		t.Fatal(err)
	}
	x.wantCount(0, "SELECT (SELECT COUNT(*) FROM racing_master)+(SELECT COUNT(*) FROM racing_pedigree_state)+(SELECT COUNT(*) FROM racing_pedigree_horses)+(SELECT COUNT(*) FROM racing_horse_ownerships)")
	x.exec("DROP TRIGGER fail_binding")
	assertRacingConcurrentInsert(t, repository.ErrRacingMasterExists, func() error { return x.repo.Initialize(ctx, m) })
	req := racing.PedigreeRequest{Action: "edit", ID: 1, Sire: racing.PedigreeParent{NewName: "ホシゾラ"}, Dam: racing.PedigreeParent{NewName: "ヤマカゼ"}}
	stale := pedigreePreview(x, req)
	settings, err := x.store.RacingSettings(ctx)
	mustFinance(t, err)
	settings.ChannelID = "200"
	mustFinance(t, x.store.SaveRacingSettings(ctx, settings, x.actor()))
	expectFinance(t, x.store.ApplyPedigreeChange(ctx, stale, x.actor()), usecase.ErrRacingConfirmationChanged)
	plan := pedigreePreview(x, req)
	actor := x.actor()
	// 新規の父母・既存馬更新後に監査だけ失敗させても、予約IDも含めて全体を戻せる。
	x.exec("CREATE TRIGGER fail_pedigree BEFORE INSERT ON racing_management_audit FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='pedigree audit fixture'")
	if err = x.store.ApplyPedigreeChange(ctx, plan, actor); err == nil || !strings.Contains(err.Error(), "pedigree audit fixture") {
		t.Fatal(err)
	}
	x.wantCount(1, "SELECT COUNT(*) FROM racing_pedigree_state WHERE revision=? AND next_id=41", plan.Plan.Revision)
	x.wantCount(40, "SELECT COUNT(*) FROM racing_pedigree_horses WHERE sire_id IS NULL AND dam_id IS NULL")
	x.wantCount(0, "SELECT COUNT(*) FROM racing_management_audit WHERE operation='pedigree-change'")
	x.exec("DROP TRIGGER fail_pedigree")
	x.parallelPrepare()
	mustFinance(t, x.store.ApplyPedigreeChange(ctx, plan, actor))
	mustFinance(t, x.store.ApplyPedigreeChange(ctx, plan, actor))
	altered := plan
	altered.Request.Reason = "再送内容を変更"
	expectFinance(t, x.store.ApplyPedigreeChange(ctx, altered, actor), usecase.ErrFinanceConflict)
	x.wantCount(1, "SELECT COUNT(*) FROM racing_management_audit WHERE operation='pedigree-change'")
	x.wantCount(42, "SELECT COUNT(*) FROM racing_pedigree_horses")
	// 異なる子を同時に編集。個体revisionだけではどちらも成功し得るケース。
	for _, name := range []string{"アオ", "アカ"} {
		c := pedigreePreview(x, racing.PedigreeRequest{Action: "register", Name: name, Sex: "male"})
		mustFinance(t, x.store.ApplyPedigreeChange(ctx, c, x.actor()))
	}
	a := pedigreePreview(x, racing.PedigreeRequest{Action: "edit", ID: 43, Sire: racing.PedigreeParent{ID: 44}})
	b := pedigreePreview(x, racing.PedigreeRequest{Action: "edit", ID: 44, Sire: racing.PedigreeParent{ID: 43}})
	results := make(chan error, 2)
	for _, c := range []usecase.RacingPedigreeConfirmation{a, b} {
		go func(actor usecase.RacingAdminActor) { results <- x.store.ApplyPedigreeChange(ctx, c, actor) }(x.actor())
	}
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, usecase.ErrRacingConfirmationChanged) {
		t.Fatal(first, second)
	}
	x.wantCount(1, "SELECT COUNT(*) FROM racing_pedigree_horses WHERE pedigree_horse_id IN (43,44) AND sire_id IS NOT NULL")
	x.parallelPrepare()
	x.noMoney()
	// 読み取り・起動のどちらも、管理経路外からの循環や末尾欠落を発見する。
	x.exec("UPDATE racing_pedigree_horses SET sire_id=IF(pedigree_horse_id=43,44,43) WHERE pedigree_horse_id IN (43,44)")
	_, err = x.reads.Pedigree(ctx, 1, 0)
	expectFinance(t, err, racing.ErrPedigreeIntegrity)
	expectFinance(t, x.repo.PrepareRacingMasterData(ctx), racing.ErrPedigreeIntegrity)
	x.exec("UPDATE racing_pedigree_horses SET sire_id=NULL WHERE pedigree_horse_id IN (43,44)")
	x.exec("DELETE FROM racing_pedigree_horses WHERE pedigree_horse_id=44")
	expectFinance(t, x.repo.PrepareRacingMasterData(ctx), racing.ErrPedigreeIntegrity)
	x.exec("DELETE FROM racing_pedigree_state")
	expectFinance(t, x.repo.PrepareRacingMasterData(ctx), racing.ErrPedigreeIntegrity)
	x.wantCount(43, "SELECT COUNT(*) FROM racing_pedigree_horses")
}

func TestPedigreeUpgradeMariaDB(t *testing.T) {
	x := pedigreeDB(t, "PEDIGREE_UPGRADE")
	ctx := x.ctx
	x.setup()
	m, err := racing.GenerateMasterVersion(7301, racing.LegacyMasterVersion)
	mustFinance(t, err)
	raw := ownerJSON(t, m)
	q := sqlc.New(x.db)
	mustFinance(t, q.CreateRacingMaster(ctx, sqlc.CreateRacingMasterParams{GenerationVersion: m.Version, GenerationSeed: m.Seed, Snapshot: raw}))
	// 旧マスターから移行中の失敗後、同じプロセスの次回再照合で復旧。
	x.exec("CREATE TRIGGER fail_upgrade BEFORE INSERT ON racing_pedigree_horses FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='upgrade fixture'")
	if _, err = x.ops.Reconcile(ctx, false); err == nil || !strings.Contains(err.Error(), "upgrade fixture") {
		t.Fatal(err)
	}
	x.wantCount(0, "SELECT COUNT(*) FROM racing_pedigree_state")
	x.exec("DROP TRIGGER fail_upgrade")
	_, err = x.ops.Reconcile(ctx, false)
	mustFinance(t, err)
	x.parallelPrepare()
	x.wantCount(len(m.Horses), "SELECT COUNT(*) FROM racing_pedigree_horses WHERE sire_id IS NULL AND dam_id IS NULL")
	c := pedigreePreview(x, racing.PedigreeRequest{Action: "edit", ID: 3, Dam: racing.PedigreeParent{NewName: "ホノカ"}})
	mustFinance(t, x.store.ApplyPedigreeChange(ctx, c, x.actor()))
	_, err = usecase.NewRacing(x.repo).Initialize(ctx, 999, false)
	expectFinance(t, err, repository.ErrRacingMasterExists)
	_, err = usecase.NewRacingOperations(x.store, x.finance).Reconcile(ctx, false)
	mustFinance(t, err)
	x.wantCount(1, "SELECT COUNT(*) FROM racing_master WHERE snapshot=?", raw)
	x.wantCount(1, "SELECT COUNT(*) FROM racing_pedigree_horses WHERE race_horse_id=3 AND dam_id=41")
	x.wantCount(1, "SELECT COUNT(*) FROM racing_management_audit WHERE operation='pedigree-bind'")
	x.noMoney()
}

func TestPedigreeAppendMariaDB(t *testing.T) {
	x := pedigreeDB(t, "PEDIGREE_APPEND")
	ctx := x.ctx
	// 将来の可変頭数マスターとの接続点だけを試験する。現行40頭バリデータは緩めない。
	m := racing.Master{Horses: []racing.Horse{{ID: 7, Name: "アサヒ", Sex: "male"}, {ID: 90, Name: "オト", Sex: "female"}}}
	extend := func() error {
		tx, err := x.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err = lockRacingManagement(ctx, tx); err != nil {
			return err
		}
		if err = x.repo.preparePedigree(ctx, tx, m); err != nil {
			return err
		}
		return tx.Commit()
	}
	mustFinance(t, extend())
	x.exec("UPDATE racing_pedigree_horses SET sire_id=1,revision=2 WHERE race_horse_id=90")
	m.Horses = append(m.Horses, racing.Horse{ID: 1, Name: "アサヒ", Sex: "male"})
	x.exec("CREATE TRIGGER fail_append BEFORE INSERT ON racing_pedigree_horses FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='append fixture'")
	if err := extend(); err == nil || !strings.Contains(err.Error(), "append fixture") {
		t.Fatal(err)
	}
	x.exec("DROP TRIGGER fail_append")
	mustFinance(t, extend())
	mustFinance(t, extend())
	x.wantCount(1, "SELECT COUNT(*) FROM racing_pedigree_horses WHERE race_horse_id=1 AND pedigree_horse_id=3")
	x.wantCount(1, "SELECT COUNT(*) FROM racing_pedigree_horses WHERE race_horse_id=90 AND pedigree_horse_id=2 AND sire_id=1 AND revision=2")
	x.wantCount(3, "SELECT COUNT(*) FROM racing_pedigree_horses")
	x.wantCount(2, "SELECT COUNT(*) FROM racing_management_audit WHERE operation='pedigree-bind'")
}

// 専用の小規模な試験DBに限り、血統を更新する前後で既存テーブルの全行を比較する。
func pedigreeIsolationSnapshot(t *testing.T, db *sql.DB) string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `CHECKSUM TABLE racing_master,racing_schedules,racing_finance_races,
		racing_tickets,fgb_accounts,fgb_ledger,fgb_receipts,racing_owner_state,racing_owners,
		racing_horse_ownerships,racing_race_owners EXTENDED`)
	mustFinance(t, err)
	defer rows.Close()
	var b strings.Builder
	n := 0
	for rows.Next() {
		var table string
		var checksum uint64
		mustFinance(t, rows.Scan(&table, &checksum))
		fmt.Fprintf(&b, "%s:%d\n", table, checksum)
		n++
	}
	mustFinance(t, rows.Err())
	if n != 11 {
		t.Fatal(n)
	}
	return b.String()
}

func TestPedigreeRaceIsolationMariaDB(t *testing.T) {
	x := pedigreeDB(t, "PEDIGREE_RACE")
	ctx := x.ctx
	x.setup()
	m, err := racing.GenerateMasterVersion(7301, racing.V9MasterVersion)
	mustFinance(t, err)
	mustFinance(t, x.repo.Initialize(ctx, m))
	change := func(r racing.PedigreeRequest) {
		t.Helper()
		before := pedigreeIsolationSnapshot(t, x.db)
		c := pedigreePreview(x, r)
		mustFinance(t, x.store.ApplyPedigreeChange(ctx, c, x.actor()))
		if after := pedigreeIsolationSnapshot(t, x.db); before != after {
			t.Fatal("unrelated change", before, after)
		}
	}
	expected, err := racing.GenerateScheduleVersion(ctx, m, x.week, 100, nil, racing.SlotScheduleVersion, nil)
	mustFinance(t, err)
	h := expected.Races[0].Entries[0].HorseID
	first := racing.PedigreeID(h)
	change(racing.PedigreeRequest{Action: "edit", ID: first, Sire: racing.PedigreeParent{NewName: "ハルノカゼ"}})
	current, err := x.repo.Master(ctx)
	mustFinance(t, err)
	s := x.activation(current)
	if ownerJSON(t, expected) != ownerJSON(t, s) || ownerJSON(t, m) != ownerJSON(t, current) {
		t.Fatal("master or program changed")
	}
	id := usecase.FinanceRaceID(x.week.Format(racingDate), 1)
	opened, err := x.finance.Open(ctx, id)
	mustFinance(t, err)
	mustFinance(t, x.finance.Join(ctx, "987", "87001", usecase.FGBConsentVersion))
	_, err = x.finance.Purchase(ctx, usecase.FinanceBet{User: "987", RaceID: id, HorseID: 41, Interaction: "87002", Stake: 10})
	expectFinance(t, err, usecase.ErrInvalidBet)
	_, err = x.finance.Purchase(ctx, usecase.FinanceBet{User: "987", RaceID: id, HorseID: h, Interaction: "87003", Stake: 10})
	mustFinance(t, err)
	x.wantCount(1, "SELECT COUNT(*) FROM racing_tickets WHERE ticket_state='open' AND horse_id=?", h)
	change(racing.PedigreeRequest{Action: "edit", ID: first, Dam: racing.PedigreeParent{NewName: "ハナアカリ"}})
	x.clock.set(opened.Cutoff)
	_, err = x.finance.Close(ctx, id)
	mustFinance(t, err)
	x.clock.set(opened.Scheduled)
	_, err = x.finance.Start(ctx, id)
	mustFinance(t, err)
	x.clock.set(opened.Scheduled.Add(time.Second))
	_, err = x.finance.ConfirmResult(ctx, id)
	mustFinance(t, err)
	_, err = x.finance.SettleRace(ctx, id)
	mustFinance(t, err)
	change(racing.PedigreeRequest{Action: "edit", ID: 41, Name: "ナツノカゼ"})
	// 血統を一切含まない同一seedの入力から、調子・オッズ・着順を含むJSON全体を比較。
	control := ownerOldFrozen(t, m, expected)
	result, err := racing.RunRace(*control.Input)
	mustFinance(t, err)
	x.wantCount(1, "SELECT COUNT(*) FROM racing_finance_races WHERE id=? AND frozen=? AND result=?", id, ownerJSON(t, control), ownerJSON(t, result))
	x.wantCount(1, "SELECT COUNT(*) FROM racing_schedules WHERE snapshot=?", ownerJSON(t, expected))
	public := interfaces.NewRacingDiscord(x.reads, nil, "100")
	public.SetPromptDB(x.db)
	old := x.dispatch(public, x.command("race", "horse", "id", h, "race-id", id), "馬主（発売時）：FRA")
	if strings.Contains(old.text, "ナツノカゼ") || strings.Contains(old.text, "ハナアカリ") || strings.Contains(old.text, "血統（現在") {
		t.Fatal("current data leaked into prediction", old.text)
	}
	x.dispatch(public, x.command("", ownerButton(old, "血統表（現在）")), "父 P41 ナツノカゼ｜母 P42 ハナアカリ")
	x.dispatch(public, x.command("race", "horse", "id", h), "父 P41 ナツノカゼ｜母 P42 ハナアカリ")
}
