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
func TestRacingTrioDiscordMariaDB(t *testing.T) {
	db := p5Database(t, "SFS_RACING_TRIO_TEST_DSN")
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
	serial := 89000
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
	const profile racing.StandardProfile = "r4x1-b-u1000-v1"
	digest := racing.StandardProfileDigest(profile)
	proposal := StandardProfileApproval{Profile: profile, Digest: digest}
	change := StandardSaleChange{Market: racing.TicketTrio, Enabled: true, Profile: profile, ProfileDigest: digest}
	expectFinance(t, store.ApproveStandardProfile(ctx, proposal, actor()), usecase.ErrFinanceState)
	expectFinance(t, store.ChangeStandardSale(ctx, change, actor()), usecase.ErrFinanceState)
	plan, err := store.PreviewStandardAdmin(ctx, "999", "enable")
	mustFinance(t, err)
	if plan.Before.Trio || plan.After.Trio || plan.Before.Wide || plan.After.Wide || plan.After.Trifecta || !plan.After.Exacta || plan.After.Profile != "r4x1-b-v1" {
		t.Fatal("一括操作で未採用の券種を発売")
	}
	store.standardManifest = []racing.StandardRelease{{Profile: profile, Digest: digest, State: racing.StandardApproved, Place: true, Exacta: true, Quinella: true, Trifecta: true, Wide: true, Trio: true}}
	expectFinance(t, store.ChangeStandardSale(ctx, change, actor()), usecase.ErrFinanceState)
	mustFinance(t, store.ApproveStandardProfile(ctx, proposal, actor()))
	// レジストリに対象版があっても、三連複の個別許可と契約の保持が必要。
	store.standardManifest[0].Trio = false
	expectFinance(t, store.ChangeStandardSale(ctx, change, actor()), usecase.ErrFinanceState)
	store.standardManifest[0].Trio = true
	mustFinance(t, store.ChangeStandardSale(ctx, change, actor()))
	expectFinance(t, store.ChangeStandardSale(ctx, StandardSaleChange{Market: StandardContractOnly}, actor()), usecase.ErrFinanceConflict)
	for _, k := range []racing.StandardKind{racing.TicketWin, racing.TicketPlace, racing.TicketQuinella, racing.TicketExacta, racing.TicketTrifecta, racing.TicketWide} {
		x := change
		x.Market = k
		mustFinance(t, store.ChangeStandardSale(ctx, x, actor()))
	}
	card, err := finance.Open(ctx, "2027-01-04/01")
	mustFinance(t, err)
	if card.Standard == nil || len(card.Standard.Prices) != 520 || card.PurchaseLimit() != 1000 || len(card.Entries) != 8 {
		t.Fatal("形式3の7券種の価格表がない")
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

	// 非公開画面を本人の操作で進める。実行結果・旧券・異なる順での増額を履歴と照合する。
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
	// テスト用の固定競走だけを先に再生。上位3頭を共有する5的中と6順列の改券を確実に通す。
	var frozen usecase.FinanceRace
	mustFinance(t, reader.View(ctx, func(tx usecase.RacingReadSnapshot) error {
		var e error
		frozen, e = tx.Race(card.ID)
		return e
	}))
	expected, err := racing.RunRace(*frozen.Input)
	mustFinance(t, err)
	top := []int{expected.Finish[0].HorseID, expected.Finish[1].HorseID, expected.Finish[2].HorseID}
	numbers := []int{expected.Finish[0].Number, expected.Finish[1].Number, expected.Finish[2].Number}
	slices.Sort(numbers)
	a, b, c := numbers[0], numbers[1], numbers[2]
	trio := labels[a] + "－" + labels[b] + "－" + labels[c]
	normalized, key, err := racing.NormalizeStandardSelection(racing.TicketTrio, top)
	mustFinance(t, err)
	for i, order := range [][3]int{{c, b, a}, {a, c, b}, {b, a, c}, {b, c, a}, {c, a, b}, {a, b, c}} {
		if i%2 == 0 {
			command("bet")
		} else {
			client.rows = interfaces.RacingPublicButtons(card.ID)
			act("馬券購入・変更・取消", "")
		}
		act("券種", "trio")
		want("3頭が1〜3着")
		act("1頭目（順不同）", strconv.Itoa(order[0]))
		act("2頭目（順不同）", strconv.Itoa(order[1]))
		want(labels[order[0]])
		act("3頭目・組み合わせオッズ（順不同）", strconv.Itoa(order[2]))
		want(trio)
		amount := "10"
		if i == 0 {
			amount = "100"
		}
		act("購入金額", amount)
		act("購入内容を確認", "")
		want("三連複の確認")
		want(trio)
		confirm := client.control(t, "確認して実行", "")
		if i == 0 {
			send(other, req(), confirm)
			want("本人")
		} else {
			want("選ぶ順が違っても同じ買い目")
		}
		id := req()
		for range 2 {
			send(user, id, confirm)
			want("三連複 " + trio)
		}
		send(user, req(), confirm)
		want("期限切れ")
		v, e := read.TicketManagement(ctx, user, card.ID)
		mustFinance(t, e)
		if len(v.Tickets) != 1 || v.Total != int64(100+i*10) || v.Account.Balance.Held != v.Total ||
			v.Tickets[0].SelectionKey != key || !slices.Equal(v.Tickets[0].Selection, normalized) {
			t.Fatal("異なる入力順で有効券が重複", v.Tickets)
		}
	}
	command("bet")
	act("馬券管理", "")
	before, err := read.TicketManagement(ctx, user, card.ID)
	mustFinance(t, err)
	if before.Total != 150 || len(before.Tickets) != 1 || before.Account.Balance.Held != 150 {
		t.Fatalf("6順列で重複: %+v", before.Tickets)
	}
	act("変更・取消する券", strconv.FormatInt(before.Tickets[0].ID, 10))
	act("操作を選択", "change")
	want("3頭が1〜3着")
	act("金額", "10")
	act("確認して実行", "")
	want("150 → 10 F$")
	command("tickets")
	want("三連複 " + trio)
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
		func(b *usecase.FinanceBet) { b.ExpectedOddsVersion = "r4x1-b-u100-v1" },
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
	for _, bad := range [][]int{{top[1], top[1], top[0]}, {top[0], top[1], 999}, {top[0], top[1]}} {
		x := current
		x.Selection, x.Interaction, x.ExpectedTicketID = bad, req(), 0
		_, err = finance.PurchaseStandard(ctx, x)
		expectFinance(t, err, usecase.ErrInvalidBet)
	}
	// 三連複56・ワイド28・同じ3頭の三連単6・単勝7・複勝/馬連/馬単各1=100枚。
	// 正規化キーが三連複と一致する三連単も別券。全7券種合計で1,000ちょうど。
	remaining := map[racing.StandardKind]int{racing.TicketWin: 7, racing.TicketPlace: 1, racing.TicketQuinella: 1, racing.TicketExacta: 1}
	for _, price := range card.Standard.Prices {
		switch price.Kind {
		case racing.TicketTrio:
			if price.Key == first.SelectionKey {
				continue
			}
		case racing.TicketWide:
		case racing.TicketTrifecta:
			_, k, e := racing.NormalizeStandardSelection(racing.TicketTrio, price.Selection)
			mustFinance(t, e)
			if k != key {
				continue
			}
		default:
			if remaining[price.Kind] == 0 {
				continue
			}
			remaining[price.Kind]--
		}
		bet := quote(user, price)
		if price.Kind == racing.TicketTrio {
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
	for i, id := range top {
		if result.Result.Finish[i].HorseID != id {
			t.Fatal("入力や結果が購入で変化")
		}
	}
	wins := map[racing.StandardKind]int{}
	gross := int64(0)
	prizes := map[racing.StandardKind]int64{}
	for _, ticket := range settled.Owners[0].Tickets {
		if ticket.Kind == racing.TicketTrio && (ticket.SelectionKey == key) != (ticket.Status == usecase.TicketWon) {
			t.Fatal("三連複の的中判定", ticket)
		}
		if ticket.Status == usecase.TicketWon {
			if ticket.Payout != int64(ticket.OddsTenths)*ticket.Stake/10 {
				t.Fatal("払戻額", ticket)
			}
			wins[ticket.Kind]++
			prizes[ticket.Kind] += ticket.Payout
			gross += ticket.Payout
		} else if ticket.Status != usecase.TicketLost || ticket.Payout != 0 {
			t.Fatal("外れに払戻", ticket)
		}
	}
	account, err := finance.Account(ctx, user)
	mustFinance(t, err)
	if wins[racing.TicketTrio] != 1 || wins[racing.TicketTrifecta] != 1 || wins[racing.TicketWide] != 3 ||
		account.Balance != (fgb.Balances{Available: gross}) || settled.Owners[0].Payout != gross {
		t.Fatal("同時払戻", wins, account.Balance)
	}

	// 次の競走では同一組の6順列を競合させ、取消・全取消後に残った最終券だけを中止返還。
	card, err = finance.Open(ctx, "2027-01-04/02")
	mustFinance(t, err)
	var choices []racing.StandardPrice
	for _, p := range card.Standard.Prices {
		if p.Kind == racing.TicketTrio {
			choices = append(choices, p)
		}
	}
	if len(choices) < 3 {
		t.Fatal("三連複非発売")
	}
	h := choices[0].Selection
	orders := [][]int{{h[0], h[1], h[2]}, {h[0], h[2], h[1]}, {h[1], h[0], h[2]}, {h[1], h[2], h[0]}, {h[2], h[0], h[1]}, {h[2], h[1], h[0]}}
	for _, order := range orders {
		bet := quote(other, choices[0])
		bet.Selection = order
		go func() { _, e := finance.PurchaseStandard(ctx, bet); done <- e }()
	}
	accepted := 0
	for range orders {
		if e := <-done; e == nil {
			accepted++
		} else {
			expectFinance(t, e, usecase.ErrFinanceConflict)
		}
	}
	if accepted != 1 {
		t.Fatalf("並行初回購入の成立数 %d", accepted)
	}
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
	_, err = finance.CancelRace(ctx, card.ID, "三連複の中止試験")
	mustFinance(t, err)
	for range 2 {
		_, err = finance.SettleRace(ctx, card.ID)
		mustFinance(t, err)
	}
	refund, err := read.SettlementForRace(ctx, card.ID)
	mustFinance(t, err)
	refunded, err := finance.Account(ctx, other)
	mustFinance(t, err)
	if len(refund.Owners) != 1 || len(refund.Owners[0].Tickets) != 3 || refund.Owners[0].Net != 0 || refund.Owners[0].Payout != 30 || refunded.Balance != (fgb.Balances{Available: 1000}) {
		t.Fatal("返還券の重複", refund.Owners, refunded.Balance)
	}
	// 非発売で開いた競走は後から設定を戻しても三連複を受け付けない。
	change.Enabled = false
	mustFinance(t, store.ChangeStandardSale(ctx, change, actor()))
	noTrio, err := finance.Open(ctx, "2027-01-04/03")
	mustFinance(t, err)
	if noTrio.Standard == nil || slices.ContainsFunc(noTrio.Standard.Rules, func(r racing.StandardRule) bool { return r.Kind == racing.TicketTrio }) {
		t.Fatal("OFFで発売")
	}
	change.Enabled = true
	mustFinance(t, store.ChangeStandardSale(ctx, change, actor()))
	again, err = finance.Open(ctx, noTrio.ID)
	mustFinance(t, err)
	if !reflect.DeepEqual(again, noTrio) {
		t.Fatal("発売中の競走へ券種を追加")
	}
	late := quote(other, choices[0])
	late.RaceID = noTrio.ID
	late.Selection = []int{noTrio.Entries[0].HorseID, noTrio.Entries[1].HorseID, noTrio.Entries[2].HorseID}
	_, err = finance.PurchaseStandard(ctx, late)
	expectFinance(t, err, usecase.ErrInvalidBet)
	_, err = finance.CancelRace(ctx, noTrio.ID, "非発売試験")
	mustFinance(t, err)
	_, err = finance.SettleRace(ctx, noTrio.ID)
	mustFinance(t, err)

	ranks, err := read.FGRanking(ctx, true)
	mustFinance(t, err)
	if len(ranks) != 1 || ranks[0].Rank != 1 {
		t.Fatal("ROI", ranks)
	}
	clock.set(week.AddDate(0, 0, 7))
	weekly, err := read.Weekly(ctx, user)
	mustFinance(t, err)
	if f := weekly.OwnFinance; f == nil || f.Stake != 1000 || f.Payout != gross || f.Races != 1 || f.Bets != 100 || f.ROI == nil || *f.ROI != float64(gross)/1000 {
		t.Fatal("週次成立券", f)
	}
	weekly, err = read.Weekly(ctx, other)
	mustFinance(t, err)
	if f := weekly.OwnFinance; f == nil || f.Stake != 0 || f.Payout != 0 || f.Races != 0 || f.Bets != 0 || f.ROI != nil {
		t.Fatal("返還券が成立額に混入", f)
	}
	audit, err = finance.Audit(ctx)
	mustFinance(t, err)
	if audit.OpenTickets != 0 || audit.BalanceMismatches != 0 || audit.HeldMismatches != 0 || audit.SettlementMismatches != 0 {
		t.Fatal("未精算", audit)
	}
	t.Logf("上位3頭 %v、三連複 %d、三連単 %d、ワイド3組 %d、全100枚払戻計 %d F$、次走3枚返還30 F$。監査: %+v", top, prizes[racing.TicketTrio], prizes[racing.TicketTrifecta], prizes[racing.TicketWide], gross, audit)
}
