package infrastructure

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

// DB・有効化・金融・Discordの順に接続する。レジストリの差し替えはこの隔離DBのみに限定。
func TestRacingWideDiscordMariaDB(t *testing.T) {
	db := p5Database(t, "SFS_RACING_WIDE_TEST_DSN")
	ctx := t.Context()
	week := racing.WeekStart(time.Date(2027, 1, 4, 12, 0, 0, 0, time.UTC))
	clock := new(p5Clock)
	clock.set(week)
	repo := NewRacingRepository(db)
	store := NewRacingFinanceRepository(db)
	store.clock, store.fixtureUnmanaged = clock.now, true
	reader := NewRacingReadRepository(db)
	reader.clock = clock.now
	read := usecase.NewRacingRead(reader)
	finance := usecase.NewRacingFinanceWithSeedSource(store, true, func() (int64, error) { return 555, nil })
	master, err := racing.GenerateMasterVersion(7301, racing.V9MasterVersion)
	mustFinance(t, err)
	mustFinance(t, repo.Initialize(ctx, master))
	schedule, err := racing.GenerateScheduleVersion(ctx, master, week, 106, nil, racing.SlotScheduleVersion, nil)
	mustFinance(t, err)
	mustFinance(t, repo.Confirm(ctx, schedule, time.Time{}))
	_, err = db.ExecContext(ctx, "INSERT INTO racing_settings(id,guild_id,channel_id,role_id,notifications,role_sync,revision,updated_us) VALUES (1,'999','','',0,0,1,1)")
	mustFinance(t, err)
	_, err = db.ExecContext(ctx, "INSERT INTO racing_operations(id,first_week,activated_us) VALUES (1,?,?)", week.Format("2006-01-02"), week.UnixMicro())
	mustFinance(t, err)
	const user, other = "911", "912"
	serial := 88000
	req := func() string { serial++; return strconv.Itoa(serial) }
	actor := func() usecase.RacingAdminActor {
		return usecase.RacingAdminActor{GuildID: "999", UserID: "913", InteractionID: req()}
	}
	for _, u := range []string{user, other} {
		mustFinance(t, finance.Join(ctx, u, req(), usecase.FGBConsentVersion))
	}
	// 旧ランキング同意の残る口座。#74 適用後の公開範囲を変更するための操作ではない。
	_, err = db.ExecContext(ctx, "INSERT INTO fgb_ranking_consents(discord_id,alias,granted_us) VALUES (?,?,?)", user, "試験参加", week.UnixMicro())
	mustFinance(t, err)
	const profile racing.StandardProfile = "r4x1-b-w4c250-v1"
	digest := racing.StandardProfileDigest(profile)
	proposal := StandardProfileApproval{Profile: profile, Digest: digest}
	change := StandardSaleChange{Market: racing.TicketWide, Enabled: true, Profile: profile, ProfileDigest: digest}
	expectFinance(t, store.ApproveStandardProfile(ctx, proposal, actor()), usecase.ErrFinanceState)
	expectFinance(t, store.ChangeStandardSale(ctx, change, actor()), usecase.ErrFinanceState)
	plan, err := store.PreviewStandardAdmin(ctx, "999", "enable")
	mustFinance(t, err)
	if plan.Before.Wide || plan.After.Wide || plan.After.Trifecta || !plan.After.Exacta || plan.After.Profile != "r4x1-b-v1" {
		t.Fatal("一括操作で未採用の券種を発売")
	}
	store.standardManifest = []racing.StandardRelease{{Profile: profile, Digest: digest, State: racing.StandardApproved, Place: true, Exacta: true, Quinella: true, Wide: true}}
	expectFinance(t, store.ChangeStandardSale(ctx, change, actor()), usecase.ErrFinanceState)
	mustFinance(t, store.ApproveStandardProfile(ctx, proposal, actor()))
	for _, k := range []racing.StandardKind{racing.TicketWin, racing.TicketPlace, racing.TicketQuinella, racing.TicketExacta, racing.TicketWide} {
		x := change
		x.Market = k
		mustFinance(t, store.ChangeStandardSale(ctx, x, actor()))
	}
	card, err := finance.Open(ctx, "2027-01-04/01")
	mustFinance(t, err)
	if card.Standard == nil || len(card.Standard.Prices) != 128 || card.PurchaseLimit() != 1000 || len(card.Entries) != 8 {
		t.Fatal("形式3の5券種の価格表がない")
	}
	change.Enabled = false
	mustFinance(t, store.ChangeStandardSale(ctx, change, actor()))
	again, err := finance.Open(ctx, card.ID)
	mustFinance(t, err)
	if !reflect.DeepEqual(again, card) {
		t.Fatal("設定解除で既発売の価格表が変化")
	}
	change.Enabled = true
	mustFinance(t, store.ChangeStandardSale(ctx, change, actor()))

	// 非公開画面を本人の操作で進める。実行結果・旧券・逆順の増額を履歴と照合する。
	bot := interfaces.NewRacingDiscord(read, finance, "999")
	bot.SetPromptDB(db)
	client := new(exactaClient)
	send := func(who, id string, data discordgo.InteractionData) {
		t.Helper()
		i := &discordgo.Interaction{ID: id, GuildID: "999", ChannelID: "200", Member: &discordgo.Member{User: &discordgo.User{ID: who}}, Type: data.Type(), Data: data}
		if d, ok := data.(discordgo.MessageComponentInteractionData); ok && !strings.HasPrefix(d.CustomID, "sfs-race-public:") {
			i.Message = &discordgo.Message{Flags: discordgo.MessageFlagsEphemeral}
		}
		*client = exactaClient{}
		ok, err := bot.Handle(ctx, client, &discordgo.InteractionCreate{Interaction: i})
		if !ok || err != nil || !client.private || len(client.rows) > 5 || len(utf16.Encode([]rune(client.text))) > 1990 {
			t.Fatalf("本人操作 %t %v: %s", ok, err, client.text)
		}
	}
	command := func(name string) {
		t.Helper()
		send(user, req(), discordgo.ApplicationCommandInteractionData{Name: "race", Options: []*discordgo.ApplicationCommandInteractionDataOption{{Type: discordgo.ApplicationCommandOptionSubCommand, Name: name}}})
	}
	act := func(label, value string) { t.Helper(); send(user, req(), client.control(t, label, value)) }
	want := func(text string) {
		t.Helper()
		if !strings.Contains(client.text, text) {
			t.Fatalf("%q がない: %s", text, client.text)
		}
	}
	labels := map[int]string{}
	for _, entry := range card.Entries {
		labels[entry.Number] = fmt.Sprintf("%d番 %s", entry.Number, entry.Name)
	}
	pair := labels[1] + "－" + labels[8]
	preview := func(first, second, amount int) discordgo.MessageComponentInteractionData {
		t.Helper()
		act("ワイド", "")
		want("2頭とも3着以内")
		act("1頭目（順不同）", strconv.Itoa(first))
		act("相手馬・組み合わせオッズ", strconv.Itoa(second))
		act("購入金額", strconv.Itoa(amount))
		act("購入内容を確認", "")
		want(pair)
		want("2頭とも3着以内")
		return client.control(t, "確認して実行", "")
	}
	command("bet")
	confirm := preview(8, 1, 100)
	send(other, req(), confirm)
	want("本人")
	id := req()
	for range 2 {
		send(user, id, confirm)
		want("ワイド " + pair + "を100 F$購入しました")
	}
	client.rows = interfaces.RacingPublicButtons(card.ID)
	act("馬券購入・変更・取消", "")
	add := preview(1, 8, 50)
	want("逆順でも同じ買い目です")
	send(user, req(), add)
	want("計150 F$")
	before, err := read.TicketManagement(ctx, user, card.ID)
	mustFinance(t, err)
	if before.Total != 150 || len(before.Tickets) != 1 || before.Account.Balance.Held != 150 {
		t.Fatalf("逆順で重複: %+v", before.Tickets)
	}
	act("変更・取消する券", strconv.FormatInt(before.Tickets[0].ID, 10))
	act("操作を選択", "change")
	want("2頭とも3着以内")
	act("金額", "10")
	act("確認して実行", "")
	want("150 → 10 F$")
	command("tickets")
	want("ワイド " + pair)
	want("改券前")
	view, err := read.TicketManagement(ctx, user, card.ID)
	mustFinance(t, err)
	if len(view.Tickets) != 1 || view.Total != 10 || view.Tickets[0].ID == before.Tickets[0].ID {
		t.Fatal("減額後の旧券が残った")
	}
	first := view.Tickets[0]
	quote := func(u string, price racing.StandardPrice) usecase.FinanceBet {
		t.Helper()
		for _, rule := range card.Standard.Rules {
			if rule.Kind == price.Kind {
				return usecase.FinanceBet{RaceID: card.ID, User: u, Interaction: req(), Kind: price.Kind, Selection: slices.Clone(price.Selection), Stake: 10, ExpectedOddsTenths: price.Tenths, ExpectedOddsVersion: rule.ModelVersion, ExpectedRuleVersion: rule.Version}
			}
		}
		t.Fatal("券種のルール欠損")
		return usecase.FinanceBet{}
	}
	current := usecase.FinanceBet{RaceID: card.ID, User: user, Kind: first.Kind, Stake: 10, Selection: first.Selection, ExpectedTicketID: first.ID, ExpectedOddsTenths: first.OddsTenths, ExpectedOddsVersion: first.OddsVersion, ExpectedRuleVersion: first.RuleVersion}
	for _, alter := range []func(*usecase.FinanceBet){
		func(b *usecase.FinanceBet) { b.ExpectedOddsTenths++ },
		func(b *usecase.FinanceBet) { b.ExpectedOddsVersion = "r4x1-b-w4c100-v1" },
		func(b *usecase.FinanceBet) { b.ExpectedRuleVersion = "unknown" },
		func(b *usecase.FinanceBet) { b.ExpectedTicketID = before.Tickets[0].ID },
	} {
		bad := current
		bad.Interaction = req()
		alter(&bad)
		_, err = finance.PurchaseStandard(ctx, bad)
		expectFinance(t, err, usecase.ErrFinanceConflict)
	}
	current.Interaction = req()
	broken := usecase.NewRacingFinance(interruptedFinanceStore{RacingFinanceStore: store, failKind: "reserve"})
	_, err = broken.PurchaseStandard(ctx, current)
	expectFinance(t, err, errFinanceFault)
	// 単複各8・馬連28・馬単片側28・ワイド28=100券。異なる券種の同じ組を合算しない。
	for _, price := range card.Standard.Prices {
		if price.Kind == racing.TicketWide && price.Key == first.SelectionKey || price.Kind == racing.TicketExacta && price.Selection[0] > price.Selection[1] {
			continue
		}
		bet := quote(user, price)
		if price.Kind == racing.TicketWide {
			slices.Reverse(bet.Selection)
		}
		_, err = finance.PurchaseStandard(ctx, bet)
		mustFinance(t, err)
	}
	_, err = finance.PurchaseStandard(ctx, current)
	expectFinance(t, err, usecase.ErrInvalidBet)
	view, err = read.TicketManagement(ctx, user, card.ID)
	mustFinance(t, err)
	if view.Total != 1000 || len(view.Tickets) != 100 || view.Account.Balance != (fgb.Balances{Held: 1000}) {
		t.Fatalf("上限または改券の部分適用 %+v", view.Account.Balance)
	}
	audit, err := finance.Audit(ctx)
	mustFinance(t, err)
	if audit.OpenTickets != 100 {
		t.Fatal(audit)
	}
	// 締切前に取消を開始し、別の金融取引がロックを保持したまま締切に進める。
	// 受付時刻ではなく、待機が解けてから読んだDB時刻で判定されること。
	clock.set(card.Cutoff.Add(-time.Microsecond))
	cancelled := make(chan error, 1)
	cancelID := req()
	mustFinance(t, store.Transact(ctx, func(usecase.RacingFinanceTx) error {
		go func() {
			_, e := finance.CancelStandard(ctx, card.ID, user, cancelID, first.ID)
			cancelled <- e
		}()
		until := time.Now().Add(3 * time.Second)
		for db.Stats().InUse < 2 {
			if time.Now().After(until) {
				return fmt.Errorf("取消処理が金融ロックの待機に入らない")
			}
			time.Sleep(time.Millisecond)
		}
		clock.set(card.Cutoff)
		return nil
	}))
	expectFinance(t, <-cancelled, usecase.ErrBettingClosed)
	_, err = finance.ChangeStandard(ctx, current)
	expectFinance(t, err, usecase.ErrBettingClosed)
	_, err = finance.Close(ctx, card.ID)
	mustFinance(t, err)
	clock.set(card.Scheduled)
	_, err = finance.Start(ctx, card.ID)
	mustFinance(t, err)
	result, err := finance.ConfirmResult(ctx, card.ID)
	mustFinance(t, err)
	broken = usecase.NewRacingFinance(interruptedFinanceStore{RacingFinanceStore: store, failKind: "settlement"})
	_, err = broken.SettleRace(ctx, card.ID)
	expectFinance(t, err, errFinanceFault)
	unchanged, err := finance.Audit(ctx)
	mustFinance(t, err)
	if !reflect.DeepEqual(audit, unchanged) {
		t.Fatal("精算途中で台帳が変化", audit, unchanged)
	}
	done := make(chan error, 2)
	for range 2 {
		go func(raceID string) { _, e := finance.SettleRace(ctx, raceID); done <- e }(card.ID)
	}
	for range 2 {
		mustFinance(t, <-done)
	}
	settled, err := read.SettlementForRace(ctx, card.ID)
	mustFinance(t, err)
	if len(settled.Owners) != 1 || len(settled.Owners[0].Tickets) != 100 || settled.Owners[0].Stake != 1000 {
		t.Fatal("最終100券の集計不一致")
	}
	rank := map[int]int{}
	for _, f := range result.Result.Finish {
		rank[f.HorseID] = f.Rank
	}
	wins := map[racing.StandardKind]int{}
	var gross, wideGross int64
	for _, ticket := range settled.Owners[0].Tickets {
		if ticket.Kind == racing.TicketWide {
			hit := rank[ticket.Selection[0]] <= 3 && rank[ticket.Selection[1]] <= 3
			if hit != (ticket.Status == usecase.TicketWon) {
				t.Fatal("ワイドの的中着順不一致", ticket)
			}
			wideGross += ticket.Payout
		}
		if ticket.Status == usecase.TicketWon {
			wins[ticket.Kind]++
			if ticket.Payout != int64(ticket.OddsTenths)*ticket.Stake/10 {
				t.Fatal("元本込み払戻不一致", ticket)
			}
			gross += ticket.Payout
		} else if ticket.Status != usecase.TicketLost || ticket.Payout != 0 {
			t.Fatal("外れに払戻", ticket)
		}
	}
	a, err := finance.Account(ctx, user)
	mustFinance(t, err)
	if wins[racing.TicketWide] != 3 || wins[racing.TicketQuinella] != 1 || wins[racing.TicketPlace] != 3 || a.Balance != (fgb.Balances{Available: gross}) || settled.Owners[0].Payout != gross {
		t.Fatalf("同時的中 %v %+v", wins, a.Balance)
	}

	// 次の競走では同一組の正逆を競合させ、取消・全取消後に残った最終券だけを中止返還。
	card, err = finance.Open(ctx, "2027-01-04/02")
	mustFinance(t, err)
	var choices []racing.StandardPrice
	for _, p := range card.Standard.Prices {
		if p.Kind == racing.TicketWide {
			choices = append(choices, p)
		}
	}
	if len(choices) < 3 {
		t.Fatal("ワイド非発売")
	}
	for i := range 2 {
		bet := quote(other, choices[0])
		if i == 1 {
			slices.Reverse(bet.Selection)
		}
		go func() { _, e := finance.PurchaseStandard(ctx, bet); done <- e }()
	}
	e1, e2 := <-done, <-done
	if e1 == nil {
		e1, e2 = e2, e1
	}
	mustFinance(t, e2)
	expectFinance(t, e1, usecase.ErrFinanceConflict)
	v, err := read.TicketManagement(ctx, other, card.ID)
	mustFinance(t, err)
	if v.Total != 10 || len(v.Tickets) != 1 {
		t.Fatal("初回の競合で重複")
	}
	x := v.Tickets[0].ID
	_, err = finance.CancelStandard(ctx, card.ID, user, req(), x)
	expectFinance(t, err, usecase.ErrFinanceConflict)
	_, err = finance.CancelStandard(ctx, card.ID, other, req(), x)
	mustFinance(t, err)
	buy := func(i int) int64 {
		t.Helper()
		r, e := finance.PurchaseStandard(ctx, quote(other, choices[i]))
		mustFinance(t, e)
		return r.Ticket.ID
	}
	y, z := buy(0), buy(1)
	_, err = finance.CancelAll(ctx, card.ID, other, req(), []int64{x, z})
	expectFinance(t, err, usecase.ErrFinanceConflict)
	_, err = finance.CancelAll(ctx, card.ID, other, req(), []int64{y, z})
	mustFinance(t, err)
	buy(0)
	buy(1)
	buy(2)
	_, err = finance.CancelRace(ctx, card.ID, "ワイドの中止試験")
	mustFinance(t, err)
	for range 2 {
		_, err = finance.SettleRace(ctx, card.ID)
		mustFinance(t, err)
	}
	refund, err := read.SettlementForRace(ctx, card.ID)
	mustFinance(t, err)
	b, err := finance.Account(ctx, other)
	mustFinance(t, err)
	if len(refund.Owners) != 1 || len(refund.Owners[0].Tickets) != 3 || refund.Owners[0].Net != 0 || refund.Owners[0].Payout != 30 || b.Balance != (fgb.Balances{Available: 1000}) {
		t.Fatal("返還券の重複", refund.Owners, b.Balance)
	}
	ranks, err := read.FGRanking(ctx, true)
	mustFinance(t, err)
	if len(ranks) != 1 || ranks[0].Rank != 1 {
		t.Fatal("ROI", ranks)
	}
	clock.set(week.AddDate(0, 0, 7))
	weekly, err := read.Weekly(ctx, user)
	mustFinance(t, err)
	if f := weekly.OwnFinance; f == nil || f.Stake != 1000 || f.Payout != gross || f.Races != 1 || f.Bets != 100 {
		t.Fatal("週次成立券", f)
	}
	audit, err = finance.Audit(ctx)
	mustFinance(t, err)
	if audit.OpenTickets != 0 {
		t.Fatal("未精算", audit)
	}
	t.Logf("ワイド3組の払戻 %d F$、100券払戻計 %d F$、次走3枚返還30 F$。監査: %+v", wideGross, gross, audit)
}
