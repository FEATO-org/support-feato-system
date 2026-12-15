package infrastructure

import (
	"context"
	"fmt"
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

// 通信だけを差し替え、画面が返した操作IDで実際のハンドラを呼び出す。
// 確認token・馬券・残高・受領証は同じ隔離DBを使う。
type exactaClient struct {
	private bool
	text    string
	rows    []discordgo.MessageComponent
}

func (c *exactaClient) Acknowledge(_ context.Context, _ *discordgo.Interaction, private bool) error {
	c.private = private
	return nil
}
func (c *exactaClient) AcknowledgeUpdate(_ context.Context, i *discordgo.Interaction) error {
	c.private = i.Message != nil && i.Message.Flags&discordgo.MessageFlagsEphemeral != 0
	return nil
}
func (c *exactaClient) Edit(_ context.Context, _ *discordgo.Interaction, text string, rows []discordgo.MessageComponent) error {
	c.text, c.rows = text, rows
	return nil
}

func (c *exactaClient) control(t *testing.T, label, value string) discordgo.MessageComponentInteractionData {
	t.Helper()
	for _, r := range c.rows {
		for _, part := range r.(discordgo.ActionsRow).Components {
			switch k := part.(type) {
			case discordgo.Button:
				if k.Label == label && !k.Disabled {
					return discordgo.MessageComponentInteractionData{ComponentType: discordgo.ButtonComponent, CustomID: k.CustomID}
				}
			case discordgo.SelectMenu:
				if k.Placeholder == label && !k.Disabled && slices.ContainsFunc(k.Options, func(o discordgo.SelectMenuOption) bool { return o.Value == value }) {
					return discordgo.MessageComponentInteractionData{ComponentType: discordgo.SelectMenuComponent, CustomID: k.CustomID, Values: []string{value}}
				}
			}
		}
	}
	t.Fatalf("操作 %s %s がありません: %s", label, value, c.text)
	return discordgo.MessageComponentInteractionData{}
}

func TestRacingExactaDiscordMariaDB(t *testing.T) {
	db := p5Database(t, "SFS_RACING_EXACTA_TEST_DSN")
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
	const user = "911"
	mustFinance(t, finance.Join(ctx, user, "87000", usecase.FGBConsentVersion))
	plan, err := store.PreviewStandardAdmin(ctx, "999", "enable")
	mustFinance(t, err)
	if plan.Before.Exacta || plan.ApprovedForGuild || !plan.After.Exacta || plan.After.Profile != "r4x1-b-v1" {
		t.Fatalf("初期設定・試験運用版: %+v", plan)
	}
	_, err = store.ApplyStandardAdmin(ctx, plan, usecase.RacingAdminActor{GuildID: "999", UserID: "912", InteractionID: "87001"})
	mustFinance(t, err)
	card, err := finance.Open(ctx, "2027-01-04/01")
	mustFinance(t, err)
	if len(card.Entries) != 8 || card.Standard == nil || card.PurchaseLimit() != 1000 {
		t.Fatal("8頭の形式3競走が必要")
	}
	discord := interfaces.NewRacingDiscord(read, finance, "999")
	discord.SetPromptDB(db)
	client := new(exactaClient)
	serial := 87002
	request := func() string { serial++; return strconv.Itoa(serial) }
	send := func(actor, req string, data discordgo.InteractionData) {
		t.Helper()
		i := &discordgo.Interaction{ID: req, GuildID: "999", ChannelID: "200", Member: &discordgo.Member{User: &discordgo.User{ID: actor}}, Type: data.Type(), Data: data}
		if d, ok := data.(discordgo.MessageComponentInteractionData); ok && !strings.HasPrefix(d.CustomID, "sfs-race-public:") {
			i.Message = &discordgo.Message{Flags: discordgo.MessageFlagsEphemeral}
		}
		*client = exactaClient{}
		ok, err := discord.Handle(ctx, client, &discordgo.InteractionCreate{Interaction: i})
		if !ok || err != nil || !client.private || len(client.rows) > 5 || len(utf16.Encode([]rune(client.text))) > 1990 {
			t.Fatalf("本人操作 %t %v: %s", ok, err, client.text)
		}
	}
	command := func(name string) {
		t.Helper()
		send(user, request(), discordgo.ApplicationCommandInteractionData{Name: "race", Options: []*discordgo.ApplicationCommandInteractionDataOption{{Type: discordgo.ApplicationCommandOptionSubCommand, Name: name}}})
	}
	act := func(label, value string) {
		t.Helper()
		send(user, request(), client.control(t, label, value))
	}
	want := func(text string) {
		t.Helper()
		if !strings.Contains(client.text, text) {
			t.Fatalf("%q がありません: %s", text, client.text)
		}
	}
	names := map[int]string{}
	for _, e := range card.Entries {
		names[e.Number] = fmt.Sprintf("%d番 %s", e.Number, e.Name)
	}
	forward, reverse := names[8]+"→"+names[1], names[1]+"→"+names[8]
	preview := func(first, second, amount int) discordgo.MessageComponentInteractionData {
		t.Helper()
		act("馬単", "")
		want("1着→2着")
		act("1着馬", strconv.Itoa(first))
		want("1着：" + names[first])
		act("2着馬・組み合わせオッズ", strconv.Itoa(second))
		act("購入金額", strconv.Itoa(amount))
		act("購入内容を確認", "")
		want(names[first] + "→" + names[second])
		want("逆順は別の買い目です")
		return client.control(t, "確認して実行", "")
	}
	// 片側だけの取消と、残りの全取消の後に同じ買い目を再購入できる。
	command("bet")
	send(user, request(), preview(8, 1, 10))
	act("購入", "")
	send(user, request(), preview(1, 8, 10))
	before, err := read.TicketManagement(ctx, user, card.ID)
	mustFinance(t, err)
	if len(before.Tickets) != 2 {
		t.Fatal("両順序を購入できない")
	}
	act("変更・取消する券", strconv.FormatInt(before.Tickets[0].ID, 10))
	act("操作を選択", "cancel")
	act("取消を確定", "")
	one, err := read.TicketManagement(ctx, user, card.ID)
	mustFinance(t, err)
	if len(one.Tickets) != 1 || one.Tickets[0].ID != before.Tickets[1].ID || one.Total != 10 {
		t.Fatal("指定した券だけを取消できない")
	}
	act("全取消", "")
	act("全券を取消", "")
	want("1枚の馬券を取り消し、10 F$を返還")
	command("bet")
	confirm := preview(8, 1, 100)
	send("912", request(), confirm)
	want("本人")
	req := request()
	for range 2 {
		send(user, req, confirm)
		want(forward + "を100 F$購入しました")
	}
	client.rows = interfaces.RacingPublicButtons(card.ID)
	act("馬券購入・変更・取消", "")
	other := preview(1, 8, 50)
	want("既存 0 F$")
	send(user, request(), other)
	want(reverse + "を50 F$購入しました")
	view, err := read.TicketManagement(ctx, user, card.ID)
	mustFinance(t, err)
	if len(view.Tickets) != 2 || view.Total != 150 || view.Tickets[0].SelectionKey == view.Tickets[1].SelectionKey {
		t.Fatalf("両順序の独立性: %+v", view.Tickets)
	}
	a, b := view.Tickets[0], view.Tickets[1]
	if a.Stake != 100 {
		a, b = b, a
	}
	// 逆順を同じ操作IDで再送しても、元の受領証を返したり増額したりしない。
	bet := usecase.FinanceBet{RaceID: card.ID, User: user, Interaction: req, Kind: b.Kind, Selection: b.Selection, Stake: 100,
		ExpectedOddsTenths: b.OddsTenths, ExpectedOddsVersion: b.OddsVersion, ExpectedRuleVersion: b.RuleVersion}
	_, err = finance.PurchaseStandard(ctx, bet)
	expectFinance(t, err, usecase.ErrFinanceConflict)
	bet.Interaction, bet.ExpectedTicketID = request(), a.ID
	_, err = finance.ChangeStandard(ctx, bet)
	expectFinance(t, err, usecase.ErrFinanceConflict)
	command("bet")
	add := preview(8, 1, 50)
	want(fmt.Sprintf("同じ順の券%dを増額", a.ID))
	send(user, request(), add)
	want(forward + "を50 F$追加購入")
	act("変更・取消する券", strconv.FormatInt(b.ID, 10))
	act("操作を選択", "change")
	want(reverse)
	act("金額", "100")
	want(reverse)
	act("確認して実行", "")
	want(reverse + "の購入額を50 → 100 F$に変更")
	command("tickets")
	want(forward + "｜150 F$")
	want(reverse + "｜100 F$")
	want("改券前")

	// 締切直前に確認を開いても締切後の確定は拒否。両方向の最終券だけを返還する。
	command("bet")
	late := preview(8, 1, 10)
	clock.set(card.Cutoff)
	send(user, request(), late)
	want("締切済み")
	view, err = read.TicketManagement(ctx, user, card.ID)
	mustFinance(t, err)
	if len(view.Tickets) != 2 || view.Total != 250 || view.Account.Balance != (fgb.Balances{Available: 750, Held: 250}) {
		t.Fatalf("締切後の拘束: %+v", view.Account.Balance)
	}
	_, err = finance.CancelRace(ctx, card.ID, "試験中止")
	mustFinance(t, err)
	for range 2 {
		_, err = finance.SettleRace(ctx, card.ID)
		mustFinance(t, err)
	}
	s, err := read.SettlementForRace(ctx, card.ID)
	mustFinance(t, err)
	if len(s.Owners) != 1 || len(s.Owners[0].Tickets) != 2 || s.Owners[0].Net != 0 || s.Owners[0].Payout != 250 {
		t.Fatalf("両順序の返還: %+v", s.Owners)
	}
	account, err := finance.Account(ctx, user)
	mustFinance(t, err)
	audit, err := finance.Audit(ctx)
	mustFinance(t, err)
	if account.Balance != (fgb.Balances{Available: fgb.InitialGrant().Available}) || audit.OpenTickets != 0 {
		t.Fatalf("残高・監査: %+v %+v", account.Balance, audit)
	}
	t.Logf("両順序の2券・中止返還250 F$、再精算後の監査: %+v", audit)
}
