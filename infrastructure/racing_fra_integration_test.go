package infrastructure

import (
	"context"
	"database/sql"
	"maps"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

func fraExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), query, args...)
	mustFinance(t, err)
}

// 実運用のテーブルからは複製しない。空の隔離スキーマに数値集計用の最小行だけを作る。
func TestFRAMariaDBLong(t *testing.T) {
	db := p5Database(t, "SFS_RACING_FRA_LONG_TEST_DSN")
	start := time.Date(2016, 1, 4, 0, 0, 0, 0, usecase.RacingJST())
	seed := func(query string, args ...any) { t.Helper(); fraExec(t, db, query, args...) }
	seed("INSERT INTO racing_settings(id,guild_id,channel_id,role_id,notifications,role_sync,revision,updated_us) VALUES (1,'901','903','',0,0,1,1)")
	seed("INSERT INTO racing_master(id,generation_version,generation_seed,snapshot) VALUES(1,'2',1,'{}')")
	seed("INSERT INTO racing_schedules(week_start,master_id,generation_version,generation_seed,snapshot) SELECT DATE_ADD('2016-01-04',INTERVAL seq WEEK),1,'4',1,'{}' FROM seq_0_to_519")
	seed(`INSERT INTO fgb_accounts(discord_id,available,held,debt,opened_us,joined_us,last_purchase_us,joined,consent_version,
		desired_role,consecutive_weeks,maximum_weeks,total_weeks,granted_count,escaped_count,last_settlement_week)
		SELECT 1000+seq,0,0,0,1,1,1,1,'3',0,0,0,0,0,0,'' FROM seq_1_to_100`)
	seed(`INSERT INTO racing_finance_races(id,week_start,slot,scheduled_us,actual_start_us,settled_us,state,schedule_version,frozen,result,result_id,cancellation_reason)
		SELECT race_id,week_start,slot,at_us,at_us,at_us+60000000,'Settled','4','{"Input":{"Race":{"Division":1}}}','{}',CONCAT('result:',race_id),''
		FROM (SELECT CONCAT(s.week_start,'/',LPAD(n.seq,2,'0')) AS race_id,s.week_start,n.seq AS slot,
		  ? + (DATEDIFF(s.week_start,'2016-01-04') + FLOOR((n.seq-1)/2))*86400000000 +
		  IF(n.seq%2=1,45000000000,75600000000) AS at_us
		  FROM racing_schedules s CROSS JOIN seq_1_to_14 n) scheduled`, start.UnixMicro())
	seed(`INSERT INTO fgb_receipts(operation_key,fingerprint,response,created_us)
		SELECT CONCAT('weekly:',week_start),SHA2('weekly settlement',256),'null',MAX(settled_us)+1
		FROM racing_finance_races GROUP BY week_start`)
	seed(`INSERT INTO racing_tickets(race_id,discord_id,horse_id,ticket_kind,selection,selection_key,odds_version,rule_version,odds_tenths,stake,ticket_state,payout,result_id,created_us)
		SELECT r.id,a.discord_id,1,'win','[1]','1','1','1',100,10,IF(a.discord_id%10=0,'won','lost'),IF(a.discord_id%10=0,100,0),r.result_id,r.scheduled_us-3600000000
		FROM racing_finance_races r CROSS JOIN fgb_accounts a`)
	clock := new(p5Clock)
	clock.set(start.AddDate(0, 0, 520*7))
	store := NewRacingReadRepository(db)
	store.clock = clock.now
	reader := usecase.NewRacingRead(store)
	for _, admin := range []bool{true, false} {
		at := time.Now()
		report, err := reader.FRAReport(t.Context(), usecase.FRARequest{GuildID: "901", Period: "all", Category: "all", Admin: admin})
		mustFinance(t, err)
		t.Logf("520 weeks, 7,280 races, 728,000 tickets, admin=%t: %s", admin, time.Since(at))
		a := report.Total.Amounts
		if len(report.Weeks) != 520 || report.Total.Completed != 7280 || a == nil || a.Tickets != 728000 || a.Sales.String() != "7280000" || a.Net().Sign() != 0 {
			t.Fatal(report.Total, len(report.Weeks))
		}
	}
}

func fraQuery(t *testing.T, reader *usecase.RacingRead, period string, admin bool) usecase.FRAReport {
	t.Helper()
	report, err := reader.FRAReport(t.Context(), usecase.FRARequest{GuildID: "901", Period: period, Category: "betting", Admin: admin})
	mustFinance(t, err)
	return report
}

// 口座、設定、通知、同意や短命な確認tokenまで含めて、参照前後の全行を比較する。
func fraChecksums(t *testing.T, db *sql.DB) map[string]int64 {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `CHECKSUM TABLE fgb_accounts,fgb_receipts,fgb_ledger,racing_finance_races,racing_tickets,
	  racing_operations,racing_settings,racing_delivery_jobs,racing_dm_delivery_jobs,racing_discord_prompts,
	  racing_management_audit,racing_win5_events,racing_win5_tickets,racing_win5_legs EXTENDED`)
	mustFinance(t, err)
	defer rows.Close()
	values := map[string]int64{}
	for rows.Next() {
		var name string
		var sum int64
		mustFinance(t, rows.Scan(&name, &sum))
		values[name] = sum
	}
	mustFinance(t, rows.Err())
	if len(values) != 14 {
		t.Fatal("missing checksums")
	}
	return values
}

func TestFRAMariaDBDiscordWin5(t *testing.T) {
	x := newWin5Test(t, "FRA", 10, 5, true, false)
	line := x.line()
	x.write(x.order("101", line, 20))
	x.write(x.order("101", line, 0))
	for i := 101; i <= 105; i++ {
		x.write(x.order(strconv.Itoa(i), line, 10))
	}
	for i := range line {
		x.run(i, false)
	}
	before := fraQuery(t, x.read, "all", true)
	if before.Total.Completed != 5 || before.Total.Amounts.Tickets != 4 {
		t.Fatal("unsettled WIN5 counted", before.Total)
	}
	mustFinance(t, x.f.ReconcileWin5(x.ctx, x.week, false))
	mustFinance(t, x.f.WeeklySettlement(x.ctx, x.week))
	x.clock.set(x.schedule.Week.AddDate(0, 0, 7))
	fgb, err := x.read.WeeklyFor(x.ctx, x.week)
	mustFinance(t, err)
	state := fraChecksums(t, x.db)
	for _, admin := range []bool{false, true} {
		r := fraQuery(t, x.read, "last-week", admin)
		a := r.Total.Amounts
		if a == nil || fgb.PublicFinance == nil || r.Total.Completed != 5 || a.Tickets != 9 || a.Sales.String() != "90" ||
			a.Net().Int64() != -(fgb.PublicFinance.Payout-fgb.PublicFinance.Stake) || fgb.PublicFinance.Bets != a.Tickets {
			t.Fatalf("weekly reconciliation failed admin=%t: %+v %+v", admin, r.Total, fgb.PublicFinance)
		}
		if admin {
			if len(r.Markets) != 2 || r.Markets[1].Key != "win5" || r.Markets[1].Amounts.Tickets != 5 || r.Markets[1].Amounts.Sales.String() != "50" {
				t.Fatal("missing or duplicated event", r.Markets)
			}
		} else if len(r.Markets)+len(r.Divisions) != 0 || a.Refunds != nil {
			t.Fatal("private details escaped")
		}
	}
	adapter := interfaces.NewRacingDiscord(x.read, x.f, "901")
	adapter.SetPromptDB(x.db)
	adapter.SetModeReader(x.repo.RacingMode)
	i := &discordgo.Interaction{
		Type: discordgo.InteractionApplicationCommand, ID: x.token(), GuildID: "901", ChannelID: "903",
		Member: &discordgo.Member{User: &discordgo.User{ID: "987654321"}, Permissions: discordgo.PermissionAdministrator},
		Data: discordgo.ApplicationCommandInteractionData{Name: "race", Options: []*discordgo.ApplicationCommandInteractionDataOption{
			{Name: "fra-report", Type: discordgo.ApplicationCommandOptionSubCommand, Options: []*discordgo.ApplicationCommandInteractionDataOption{
				{Name: "scope", Type: discordgo.ApplicationCommandOptionString, Value: "admin"},
			}},
		}},
	}
	handle := func() *win5Client {
		t.Helper()
		c := new(win5Client)
		ok, err := adapter.Handle(x.ctx, c, &discordgo.InteractionCreate{Interaction: i})
		mustFinance(t, err)
		if !ok || !c.private || c.sends != 0 || strings.Contains(c.body, "987654321") {
			t.Fatal("not private", c.body)
		}
		return c
	}
	c := handle()
	if !strings.Contains(c.body, "売上 90") || !strings.Contains(c.body, "成立 9枚") || len(c.controls) != 3 {
		t.Fatal(c.body)
	}
	var custom string
	for _, component := range c.controls[2].(discordgo.ActionsRow).Components {
		if btn := component.(discordgo.Button); btn.Label == "券種別" {
			custom = btn.CustomID
		}
	}
	i.Type, i.ID = discordgo.InteractionMessageComponent, x.token()
	i.Message = &discordgo.Message{Flags: discordgo.MessageFlagsEphemeral, ChannelID: "903", Timestamp: time.Now(), Author: &discordgo.User{Bot: true},
		InteractionMetadata: &discordgo.MessageInteractionMetadata{Type: discordgo.InteractionApplicationCommand, User: i.Member.User}}
	i.Data = discordgo.MessageComponentInteractionData{CustomID: custom, ComponentType: discordgo.ButtonComponent}
	if body := handle().body; !strings.Contains(body, "**単勝**｜成立 4枚") || !strings.Contains(body, "**WIN5**｜成立 5枚") {
		t.Fatal(body)
	}
	if !maps.Equal(state, fraChecksums(t, x.db)) {
		t.Fatal("report changed stored state")
	}
	// 古い登録先の状態がキャッシュされていても、集計取引側の照合で遮断する。
	fraExec(t, x.db, "UPDATE racing_settings SET guild_id='905' WHERE id=1")
	if body := handle().body; strings.Contains(body, "売上") || !strings.Contains(body, "確認できません") {
		t.Fatal(body)
	}
}

func TestFRAMariaDBRefund(t *testing.T) {
	x := newWin5Test(t, "FRAREFUND", 10, 2, false, false)
	line := x.line()
	x.write(x.order("101", line, 10))
	x.write(x.order("101", line, 40))
	bet := usecase.FinanceBet{RaceID: x.id(0), User: "101", HorseID: line[0].HorseID, Stake: 50, Interaction: x.token()}
	_, err := x.f.Purchase(x.ctx, bet)
	mustFinance(t, err)
	bet.Stake, bet.Interaction = 20, x.token()
	_, err = x.f.Change(x.ctx, bet)
	mustFinance(t, err)
	_, err = x.f.CancelRace(x.ctx, x.id(0), "isolated")
	mustFinance(t, err)
	unsettled := fraQuery(t, x.read, "this-week", true)
	if unsettled.Total.Amounts.Refunds.Sign() != 0 || len(unsettled.Weeks) != 0 {
		t.Fatal(unsettled)
	}
	_, err = x.f.SettleRace(x.ctx, x.id(0))
	mustFinance(t, err)
	mustFinance(t, x.f.ReconcileWin5(x.ctx, x.week, false))
	r := fraQuery(t, x.read, "this-week", true)
	a := r.Total.Amounts
	p, m := a.Rates()
	if r.Total.Completed != 0 || a.Refunds.String() != "60" || a.Tickets != 0 || a.Sales.Sign() != 0 || a.Payout.Sign() != 0 ||
		p != "N/A" || m != "N/A" || len(r.Markets) != 2 || len(r.Weeks) != 1 || len(r.Divisions) != 2 {
		t.Fatal(r.Total, a)
	}
}

// 導入先を読んだ後、別接続で精算をコミット。最初の照会だけは旧スナップショットのまま。
type fraInterleavedRead struct {
	store  *RacingReadRepository
	settle func() error
}

func (s fraInterleavedRead) View(ctx context.Context, work func(usecase.RacingReadSnapshot) error) error {
	return s.store.View(ctx, func(tx usecase.RacingReadSnapshot) error {
		if _, err := tx.FRAGuild(); err != nil {
			return err
		}
		if err := s.settle(); err != nil {
			return err
		}
		return work(tx)
	})
}

func TestFRAMariaDBMultiTicket(t *testing.T) {
	x := newWin5Test(t, "FRAMIX", 11, 5, false, false)
	x.run(1, false) // 11枠は旧単勝。12枠以降は隔離fixtureでのみ通常券4種に切り替える。
	plan, err := x.repo.PreviewStandardAdmin(x.ctx, "901", "enable")
	mustFinance(t, err)
	_, err = x.repo.ApplyStandardAdmin(x.ctx, plan, x.admin())
	mustFinance(t, err)
	id := x.id(2)
	start := x.schedule.Races[11].Start
	x.clock.set(start.Add(-10 * time.Minute))
	_, err = x.f.Open(x.ctx, id)
	mustFinance(t, err)
	store := NewRacingReadRepository(x.db)
	store.clock = x.clock.now
	var frozen usecase.FinanceRace
	mustFinance(t, store.View(x.ctx, func(tx usecase.RacingReadSnapshot) error {
		var err error
		frozen, err = tx.Race(id)
		return err
	}))
	result, err := racing.RunRace(*frozen.Input)
	mustFinance(t, err)
	first, second := result.Finish[0].HorseID, result.Finish[1].HorseID
	buy := func(user string, old int64, kind racing.StandardKind, selection ...int) int64 {
		t.Helper()
		_, key, err := racing.NormalizeStandardSelection(kind, selection)
		mustFinance(t, err)
		rule, odds, ok := frozen.Odds.StandardQuote(kind, key)
		if !ok {
			t.Fatal("missing quote", kind)
		}
		receipt, err := x.f.PurchaseStandard(x.ctx, usecase.FinanceBet{User: user, RaceID: id, Interaction: x.token(),
			Stake: 10, Kind: kind, Selection: selection, ExpectedTicketID: old, ExpectedOddsTenths: odds, ExpectedOddsVersion: rule.ModelVersion, ExpectedRuleVersion: rule.Version})
		mustFinance(t, err)
		return receipt.Ticket.ID
	}
	buy("101", 0, racing.TicketWin, first)
	buy("101", 0, racing.TicketWin, second)
	buy("101", 0, racing.TicketPlace, first)
	pair := buy("101", 0, racing.TicketQuinella, first, second)
	buy("101", pair, racing.TicketQuinella, second, first)
	buy("101", 0, racing.TicketExacta, first, second)
	for _, u := range []string{"102", "103", "104"} {
		buy(u, 0, racing.TicketWin, second)
	}
	cancel := buy("105", 0, racing.TicketWin, first)
	_, err = x.f.CancelStandard(x.ctx, id, "105", x.token(), cancel)
	mustFinance(t, err)
	x.clock.set(start.Add(time.Minute))
	_, err = x.f.Close(x.ctx, id)
	mustFinance(t, err)
	_, err = x.f.Start(x.ctx, id)
	mustFinance(t, err)
	_, err = x.f.ConfirmResult(x.ctx, id)
	mustFinance(t, err)
	barrier := fraInterleavedRead{store, func() error { _, err := x.f.SettleRace(x.ctx, id); return err }}
	if got := fraQuery(t, usecase.NewRacingRead(barrier), "all", true); got.Total.Completed != 1 || got.Total.Amounts.Tickets != 1 {
		t.Fatal("inconsistent read", got.Total)
	}
	x.run(3, false)
	x.run(4, false)
	mustFinance(t, x.f.WeeklySettlement(x.ctx, x.week))
	x.clock.set(x.schedule.Week.AddDate(0, 0, 7))
	hidden := fraQuery(t, x.read, "last-week", false)
	if hidden.Total.Amounts != nil || len(hidden.Weeks) != 1 || hidden.Weeks[0].Amounts != nil {
		t.Fatal("cancelled / multiple tickets counted as fifth buyer", hidden)
	}
	r := fraQuery(t, x.read, "last-week", true)
	a := r.Total.Amounts
	var userNet int64
	for i := 101; i <= 105; i++ {
		week, err := x.read.Weekly(x.ctx, strconv.Itoa(i))
		mustFinance(t, err)
		userNet += week.OwnFinance.Payout - week.OwnFinance.Stake
	}
	if r.Total.Completed != 4 || a.Tickets != 10 || a.Sales.String() != "110" || a.Net().Int64() != -userNet || a.Refunds.Sign() != 0 ||
		len(r.Markets) != 4 || r.Markets[2].Key != "quinella" || r.Markets[2].Amounts.Sales.String() != "20" {
		t.Fatal(r.Total, a, r.Markets, userNet)
	}
	// FKだけでは禁止されない「同一選択に複数の確定券」を故障注入し、黙って加算しないことを確認。
	fraExec(t, x.db, `INSERT INTO racing_tickets(race_id,discord_id,horse_id,ticket_kind,selection,selection_key,odds_version,rule_version,odds_tenths,
	  stake,ticket_state,payout,result_id,created_us)
	  SELECT race_id,discord_id,horse_id,ticket_kind,selection,selection_key,odds_version,rule_version,odds_tenths,stake,ticket_state,payout,result_id,created_us
	  FROM racing_tickets WHERE race_id=? AND ticket_kind='quinella' AND ticket_state='won'`, id)
	report, err := x.read.FRAReport(x.ctx, usecase.FRARequest{GuildID: "901", Period: "all", Category: "all", Admin: true})
	expectFinance(t, err, usecase.ErrFinanceInvariant)
	if report.Total.Amounts != nil {
		t.Fatal("partial result")
	}
}

func TestFRAMariaDBLate(t *testing.T) {
	x := newWin5Test(t, "FRALATE", 10, 5, false, false)
	line := x.line()
	for i := 101; i <= 105; i++ {
		x.write(x.order(strconv.Itoa(i), line, 10))
	}
	for i := range line {
		x.run(i, i == 4) // 日曜最終競走の精算を月曜1時まで遅らせる。
	}
	mustFinance(t, x.f.ReconcileWin5(x.ctx, x.week, false))
	mustFinance(t, x.f.WeeklySettlement(x.ctx, x.week))
	last := fraQuery(t, x.read, "last-week", true)
	now := fraQuery(t, x.read, "this-week", true)
	if last.Total.Completed != 5 || last.Total.Amounts.Sales.String() != "90" || now.Total.Completed != 0 || now.Total.Amounts.Tickets != 0 {
		t.Fatal(last.Total, now.Total)
	}
	for _, period := range []string{"all", "last-week", "last-4-weeks", "month", "year"} {
		r := fraQuery(t, x.read, period, false)
		if r.Total.Amounts != nil || len(r.Weeks) != 1 || r.Weeks[0].Amounts != nil {
			t.Fatal("late settlement released", period, r)
		}
	}
	// 確定の裏付けがない成立競走を、無購入だからといって黙って数えない。
	fraExec(t, x.db, "UPDATE racing_finance_races SET result=NULL WHERE id=?", x.id(4))
	report, err := x.read.FRAReport(x.ctx, usecase.FRARequest{GuildID: "901", Period: "all", Category: "all", Admin: true})
	expectFinance(t, err, usecase.ErrFinanceInvariant)
	if report.Total.Amounts != nil {
		t.Fatal("partial result")
	}
}
