//go:build racing_ticket_integration

package infrastructure

import (
	"fmt"
	"os"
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

// #89 と #78 を合わせたツリーだけで実行する。対象DBと再現手順は
// docs/racing/validation/ticket-integration.md。試験の明示指定時は無実行を成功にしない。
func TestRacingTicketIntegrationMariaDB(t *testing.T) {
	modes := []string{"EPIC_SETTLE", "EPIC_REFUND"}
	for _, mode := range modes {
		if key := "SFS_RACING_WIN5_" + mode + "_TEST_DSN"; os.Getenv(key) == "" {
			t.Fatalf("%s に専用の空のローカルDBが必要です", key)
		}
	}
	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			d := newTicketDesk(t, mode)
			d.checkCancellationAndFunds()
			issued := d.issueAndClose()
			d.checkSettlement(issued, mode == "EPIC_REFUND")
		})
	}
}

type ticketDesk struct {
	*win5Test
	bot    *interfaces.RacingDiscord
	client exactaClient
	card   usecase.PublicFinanceRace
	line   racing.Win5Line
}

func newTicketDesk(t *testing.T, mode string) *ticketDesk {
	t.Helper()
	// 第9枠で先にWIN5を固定。第10枠から同じ口座に通常7券種を提示する。
	x := newWin5Test(t, mode, 9, 1, true, false)
	d := &ticketDesk{win5Test: x, bot: interfaces.NewRacingDiscord(x.read, x.f, "901")}
	d.bot.SetPromptDB(x.db)
	d.bot.SetModeReader(x.repo.RacingMode)
	event := x.view("101")
	const profile racing.StandardProfile = "r4x1-b-u1000-v1"
	const digest = "ee842846c3855aff08e1c8de4cbd9c78303b4a0a7d7942dbcef5b29cc5eb1ed8"
	proposal := StandardProfileApproval{Profile: profile, Digest: digest}
	expectFinance(t, x.repo.ApproveStandardProfile(x.ctx, proposal, x.admin()), usecase.ErrFinanceState)
	// 差し替えるのは専用テストDBのリポジトリだけ。正式レジストリや通常起動に登録しない。
	x.repo.standardManifest = []racing.StandardRelease{{Profile: profile, Digest: digest, State: racing.StandardApproved,
		Place: true, Exacta: true, Quinella: true, Trifecta: true, Wide: true, Trio: true}}
	mustFinance(t, x.repo.ApproveStandardProfile(x.ctx, proposal, x.admin()))
	for _, kind := range []racing.StandardKind{
		racing.TicketWin, racing.TicketPlace, racing.TicketQuinella, racing.TicketExacta,
		racing.TicketTrifecta, racing.TicketWide, racing.TicketTrio,
	} {
		mustFinance(t, x.repo.ChangeStandardSale(x.ctx, StandardSaleChange{Market: kind, Enabled: true, Profile: profile, ProfileDigest: digest}, x.admin()))
	}
	d.finish(9)
	card, err := x.f.Open(x.ctx, x.id(0))
	mustFinance(t, err)
	d.card = card
	if card.Standard == nil || len(card.Standard.Rules) != 7 || len(card.Standard.Prices) != 520 || card.PurchaseLimit() != 1000 ||
		event.Limit != 100 || event.Legs[0].RaceID != card.ID || !event.Cutoff.Equal(card.Cutoff) ||
		x.view("101").ContractSHA != event.ContractSHA {
		t.Fatal("通常券の設定で独立開催の契約が変化、または両市場の発売条件不一致")
	}
	// この固定番組だけの勝馬。実エンジンの全5戦と凍結価格どおりの払戻を後で照合する。
	d.command("win5")
	d.want("1人1点・10〜100 F$")
	d.act("5頭を選ぶ", "")
	for _, n := range []string{"7", "6", "5", "3", "3"} {
		d.act("馬番を選択", n)
	}
	d.act("購入額を選択", "50")
	d.want("50 F$・WIN5専用固定")
	d.act("この内容で購入", "")
	d.want("購入しました")
	w := x.view("101").Ticket
	if w.ID != 1 || w.Stake != 50 {
		t.Fatal(w)
	}
	d.line = w.Line
	return d
}

// Discordの通信だけを置換し、確認トークンは両画面ともMariaDBに保存する。
func (d *ticketDesk) send(data discordgo.InteractionData) string {
	d.t.Helper()
	i := &discordgo.Interaction{
		ID: d.token(), GuildID: "901", ChannelID: "903",
		Member: &discordgo.Member{User: &discordgo.User{ID: "101"}}, Type: data.Type(), Data: data,
	}
	if i.Type == discordgo.InteractionMessageComponent {
		i.Message = &discordgo.Message{Flags: discordgo.MessageFlagsEphemeral}
	}
	d.client = exactaClient{}
	ok, err := d.bot.Handle(d.ctx, &d.client, &discordgo.InteractionCreate{Interaction: i})
	if !ok || err != nil || !d.client.private || len(d.client.rows) > 5 || len(utf16.Encode([]rune(d.client.text))) > 1990 {
		d.t.Fatalf("本人操作 %v: %v %s", ok, err, d.client.text)
	}
	return i.ID
}

func (d *ticketDesk) command(name string) {
	d.t.Helper()
	d.send(discordgo.ApplicationCommandInteractionData{Name: "race",
		Options: []*discordgo.ApplicationCommandInteractionDataOption{{Name: name, Type: discordgo.ApplicationCommandOptionSubCommand}},
	})
}

func (d *ticketDesk) act(label, value string) string {
	d.t.Helper()
	return d.send(d.client.control(d.t, label, value))
}

func (d *ticketDesk) want(text string) {
	d.t.Helper()
	if !strings.Contains(d.client.text, text) {
		d.t.Fatalf("%q がありません: %s", text, d.client.text)
	}
}

func (d *ticketDesk) buy(kind, amount string, choices ...string) string {
	d.t.Helper()
	if len(choices)%2 != 0 {
		d.t.Fatal("選択肢はメニュー名と馬番を対で指定")
	}
	d.command("bet")
	d.act("券種", kind)
	for i := 0; i < len(choices); i += 2 {
		d.act(choices[i], choices[i+1])
	}
	d.act("購入金額", amount)
	d.act("購入内容を確認", "")
	d.want("的中時払戻")
	id := d.act("確認して実行", "")
	d.want(amount + " F$購入しました")
	return id
}

func (d *ticketDesk) balance(available, held, debt, open int64) {
	d.t.Helper()
	account, err := d.f.Account(d.ctx, "101")
	mustFinance(d.t, err)
	audit, err := d.f.Audit(d.ctx)
	mustFinance(d.t, err)
	if account.Balance != (fgb.Balances{Available: available, Held: held, Debt: debt}) || audit.OpenTickets != open {
		d.t.Fatalf("残高 %+v / 監査 %+v、期待 利用可能%d 拘束%d 債務%d 未精算%d", account.Balance, audit, available, held, debt, open)
	}
}

// 金融ロックの内側で両接続が取引を開始するのを待つ。スケジューラの実行順に依存しない。
func (d *ticketDesk) compete(standard func() error, order usecase.Win5Order, at time.Time) (error, error) {
	d.t.Helper()
	ordinary, event := make(chan error, 1), make(chan error, 1)
	req := d.token()
	mustFinance(d.t, d.repo.Transact(d.ctx, func(usecase.RacingFinanceTx) error {
		go func() { ordinary <- standard() }()
		go func() { _, err := d.f.WriteWin5(d.ctx, order, req); event <- err }()
		until := time.Now().Add(5 * time.Second)
		for d.db.Stats().InUse < 3 {
			if time.Now().After(until) {
				return fmt.Errorf("両市場の接続が揃わない")
			}
			time.Sleep(time.Millisecond)
		}
		if !at.IsZero() {
			d.clock.set(at)
		}
		return nil
	}))
	return <-ordinary, <-event
}

func (d *ticketDesk) winBet() usecase.FinanceBet {
	d.t.Helper()
	v, err := d.read.TicketManagement(d.ctx, "101", d.card.ID)
	mustFinance(d.t, err)
	for _, t := range v.Tickets {
		if t.Kind == racing.TicketWin {
			return usecase.FinanceBet{User: "101", RaceID: d.card.ID, Kind: t.Kind, Selection: t.Selection, Stake: t.Stake,
				ExpectedTicketID: t.ID, ExpectedOddsTenths: t.OddsTenths, ExpectedOddsVersion: t.OddsVersion, ExpectedRuleVersion: t.RuleVersion}
		}
	}
	d.t.Fatal("単勝券なし")
	return usecase.FinanceBet{}
}

func (d *ticketDesk) checkCancellationAndFunds() {
	t, ctx := d.t, d.ctx
	d.buy("win", "500", "馬番・固定オッズ", "7")
	d.buy("place", "100", "馬番・固定オッズ", "3")
	d.balance(350, 650, 0, 3)
	if p5Count(t, d.db, "SELECT COUNT(*) FROM fgb_ledger WHERE kind='reserve' AND reference_id IN ('1','win5:1')") != 2 {
		t.Fatal("同じ数値IDの通常券とWIN5の拘束が衝突")
	}
	// 一方の改券で、もう一方の全取消の確認済み集合を壊さない。
	d.act("全取消", "")
	d.want("2券を全取消し、600 F$")
	changed := d.write(d.order("101", d.line, 100))
	d.act("全券を取消", "")
	d.want("2枚の馬券を取り消し、600 F$")
	if d.view("101").Ticket.ID != changed.ID {
		t.Fatal("通常券全取消がWIN5に波及")
	}
	d.balance(900, 100, 0, 1)
	d.buy("win", "100", "馬番・固定オッズ", "7")
	d.command("win5")
	d.act("この券の取消", "")
	d.act("取消を確定", "")
	d.want("拘束を解除")
	d.balance(900, 100, 0, 1)

	// 既存100への買い足し900とWIN5新規100。残り900なので一方しか買えない。
	bet := d.winBet()
	bet.Interaction, bet.Stake = d.token(), 900
	a, b := d.compete(func() error { _, err := d.f.PurchaseStandard(ctx, bet); return err }, d.order("101", d.line, 100), time.Time{})
	if a == nil {
		expectFinance(t, b, usecase.ErrInsufficientFunds)
		d.balance(0, 1000, 0, 1)
	} else {
		expectFinance(t, a, usecase.ErrInsufficientFunds)
		mustFinance(t, b)
		d.balance(800, 200, 0, 2)
		if d.winBet().ExpectedTicketID != bet.ExpectedTicketID {
			t.Fatal("残高不足で旧券が消失")
		}
		d.write(d.order("101", d.line, 0))
	}
	_, err := d.f.CancelStandard(ctx, d.card.ID, "101", d.token(), d.winBet().ExpectedTicketID)
	mustFinance(t, err)
	d.balance(1000, 0, 0, 0)
}

func (d *ticketDesk) finish(slot int) {
	d.t.Helper()
	id := usecase.FinanceRaceID(d.week, slot)
	d.clock.set(d.schedule.Races[slot-1].Start)
	_, err := d.f.Close(d.ctx, id)
	mustFinance(d.t, err)
	_, err = d.f.Start(d.ctx, id)
	mustFinance(d.t, err)
	_, err = d.f.ConfirmResult(d.ctx, id)
	mustFinance(d.t, err)
	_, err = d.f.SettleRace(d.ctx, id)
	mustFinance(d.t, err)
}

// 第10枠の上位3頭は7→3→2。馬単だけ逆順にし、馬連・三連単・三連複と区別する。
func (d *ticketDesk) seven() (usecase.FinanceBet, int64) {
	t := d.t
	req := d.buy("win", "500", "馬番・固定オッズ", "7")
	d.buy("place", "100", "馬番・固定オッズ", "3")
	d.buy("quinella", "100", "1頭目（順不同）", "3", "相手馬・組み合わせオッズ", "7")
	d.buy("exacta", "100", "1着馬", "3", "2着馬・組み合わせオッズ", "7")
	d.buy("trifecta", "100", "1着馬", "7", "2着馬", "3", "3着馬・組み合わせオッズ", "2")
	d.buy("wide", "50", "1頭目（順不同）", "2", "相手馬・組み合わせオッズ", "7")
	d.buy("trio", "50", "1頭目（順不同）", "2", "2頭目（順不同）", "7", "3頭目・組み合わせオッズ（順不同）", "3")
	d.want("合計 1000 / 1,000 F$")
	v, err := d.read.TicketManagement(d.ctx, "101", d.card.ID)
	mustFinance(t, err)
	if len(v.Tickets) != 7 || v.Total != 1000 || v.Additional != 0 {
		t.Fatal("通常券枠にWIN5が混入")
	}
	var gross int64
	unseen := map[racing.StandardKind]bool{}
	for _, rule := range d.card.Standard.Rules {
		unseen[rule.Kind] = true
	}
	for _, ticket := range v.Tickets {
		if !unseen[ticket.Kind] || ticket.RuleVersion != "2" {
			t.Fatal("券種の重複または発売契約が違う", ticket)
		}
		delete(unseen, ticket.Kind)
		if ticket.Kind != racing.TicketExacta {
			gross += ticket.Stake * int64(ticket.OddsTenths) / 10
		}
	}
	win := d.winBet()
	win.Interaction = req
	return win, gross
}

// 週次確定後に同じ発券要求を再送するため、締切前の要求と券IDを保持する。
type issuedTickets struct {
	win           usecase.FinanceBet
	winID, win5ID int64
	win5          usecase.Win5Order
	win5Request   string
	ordinaryGross int64
}

func (d *ticketDesk) issueAndClose() issuedTickets {
	t, ctx := d.t, d.ctx
	// 残高不足と上限超過を区別するため、試験用訂正で双方の上限を超える残高を作る。
	mustFinance(t, d.f.Correct(ctx, usecase.FinanceCorrection{User: "101", Actor: "902", Request: d.token(), Reason: "隔離試験の残高・週次返済", Available: 120, Debt: 120}))
	order, req := d.order("101", d.line, 100), d.token()
	lost := usecase.NewRacingFinance(lostCommitResponse{d.repo})
	_, err := lost.WriteWin5(ctx, order, req)
	expectFinance(t, err, errFinanceFault)
	w, err := d.f.WriteWin5(ctx, order, req)
	mustFinance(t, err)
	if !w.Replay {
		t.Fatal("WIN5受領証なし")
	}
	win, gross := d.seven()
	d.balance(20, 1100, 120, 8)
	// 受領証の操作IDは共有するが、異なる取引を同じ応答としては扱わない。
	_, err = d.f.WriteWin5(ctx, order, win.Interaction)
	expectFinance(t, err, usecase.ErrFinanceConflict)
	collision := win
	collision.ExpectedTicketID, collision.Interaction = 0, req
	_, err = d.f.PurchaseStandard(ctx, collision)
	expectFinance(t, err, usecase.ErrFinanceConflict)
	extra := win
	extra.Interaction, extra.Stake = d.token(), 10
	_, err = d.f.PurchaseStandard(ctx, extra)
	expectFinance(t, err, usecase.ErrInvalidBet)
	over := order
	over.Stake, over.ExpectedTicketID = 110, w.Ticket.ID
	over.Gross = over.Stake * int64(over.OddsTenths) / 10
	_, err = d.read.PreviewWin5(ctx, over)
	expectFinance(t, err, usecase.ErrInvalidBet)
	_, err = d.f.WriteWin5(ctx, over, d.token())
	expectFinance(t, err, usecase.ErrInvalidBet)
	// 減額自体は両方可能だが、ロック解放が締切ちょうどなら双方とも不成立。
	d.clock.set(d.card.Cutoff.Add(-time.Microsecond))
	extra.Interaction = d.token()
	a, b := d.compete(func() error { _, err := d.f.ChangeStandard(ctx, extra); return err }, d.order("101", d.line, 50), d.card.Cutoff)
	expectFinance(t, a, usecase.ErrBettingClosed)
	expectFinance(t, b, usecase.ErrBettingClosed)
	d.balance(20, 1100, 120, 8)

	issued := issuedTickets{win: win, winID: win.ExpectedTicketID, win5: order, win5ID: w.Ticket.ID, win5Request: req, ordinaryGross: gross}
	issued.win.ExpectedTicketID = 0 // 買い足しではなく、最初の購入要求。
	return issued
}

func (d *ticketDesk) checkSettlement(issued issuedTickets, refund bool) {
	t, ctx := d.t, d.ctx
	gross, eventPaid := issued.ordinaryGross, issued.win5.Gross
	status, kind := usecase.TicketWon, "payout"
	if refund {
		_, err := d.f.CancelRaceAs(ctx, d.card.ID, "隔離試験の初戦中止", d.admin())
		mustFinance(t, err)
		mustFinance(t, d.f.ReconcileWin5(ctx, d.week, false))
		d.balance(20, 1100, 120, 8)
		_, err = d.f.SettleRace(ctx, d.card.ID)
		mustFinance(t, err)
		gross, eventPaid, status, kind = 1000, 100, usecase.TicketRefunded, "refund"
	} else {
		d.finish(10)
	}
	// 通常精算の再送でWIN5の拘束を解放・再拘束しないこと。
	_, err := d.f.SettleRace(ctx, d.card.ID)
	mustFinance(t, err)
	d.balance(20+gross, 100, 120, 1)
	if !refund {
		if p5Count(t, d.db, "SELECT COUNT(*) FROM racing_tickets WHERE ticket_state='won'") != 6 ||
			p5Count(t, d.db, "SELECT COUNT(*) FROM racing_tickets WHERE ticket_kind='exacta' AND ticket_state='lost'") != 1 {
			t.Fatal("順序指定・順不同の同時精算が不一致")
		}
		d.finishRemaining(false)
		expectFinance(t, d.f.WeeklySettlement(ctx, d.week), usecase.ErrFinanceState)
		expectFinance(t, d.f.Leave(ctx, "101", d.token()), usecase.ErrFinanceState)
		_, err := d.f.Open(ctx, "2027-01-11/01")
		expectFinance(t, err, usecase.ErrFinanceState)
	} else if p5Count(t, d.db, "SELECT COUNT(*) FROM racing_tickets WHERE ticket_state='refunded'") != 7 {
		t.Fatal("取消・改券前を除く7枚の返還でない")
	}
	// WIN5の台帳追加失敗なら通常精算は確定済み、開催と週次は未確定。
	broken := usecase.NewRacingFinance(interruptedFinanceStore{RacingFinanceStore: d.repo, failKind: kind})
	expectFinance(t, broken.ReconcileWin5(ctx, d.week, false), errFinanceFault)
	d.balance(20+gross, 100, 120, 1)
	if p5Count(t, d.db, "SELECT COUNT(*) FROM fgb_receipts WHERE operation_key LIKE 'win5:end:%' OR operation_key LIKE 'weekly:%'") != 0 ||
		p5Count(t, d.db, "SELECT COUNT(*) FROM fgb_ledger WHERE kind IN ('weekly_bonus','repayment')") != 0 {
		t.Fatal("週次または開催の部分コミット")
	}
	// コミット後の応答だけを失い、発売許可を持たない別インスタンスから復旧する。
	lost := usecase.NewRacingFinance(lostCommitResponse{d.repo})
	expectFinance(t, lost.ReconcileWin5(ctx, d.week, false), errFinanceFault)
	restart := NewRacingFinanceRepository(d.db)
	restart.clock = d.clock.now
	mustFinance(t, usecase.NewRacingFinance(restart).ReconcileWin5(ctx, d.week, false))
	final := d.view("101")
	if !final.Final || final.Ticket.Status != status || final.Ticket.Payout != eventPaid || final.Ticket.ID != issued.win5ID ||
		final.ContractSHA != issued.win5.ContractSHA || final.Ticket.OddsTenths != issued.win5.OddsTenths {
		t.Fatal("開催の最終券・払戻が不一致", final.Ticket)
	}
	d.command("win5")
	d.want(fmt.Sprintf("払戻・返還 %d F$", eventPaid))
	d.balance(20+gross+eventPaid, 0, 120, 0)
	if refund {
		d.finishRemaining(true)
	}
	d.checkWeekly(issued, gross, eventPaid, refund)
}

func (d *ticketDesk) checkWeekly(issued issuedTickets, gross, eventPaid int64, refund bool) {
	t, ctx := d.t, d.ctx
	var bets, races, stake, bonus int64 = 8, 1, 1100, 1500
	paid := gross + eventPaid
	if refund {
		bets, races, stake, bonus, paid = 0, 0, 0, 0, 0
	}
	for range 2 {
		mustFinance(t, d.f.WeeklySettlement(ctx, d.week))
	}
	d.clock.set(d.schedule.Week.AddDate(0, 0, 7))
	// 締切・精算・週次を跨いだ再送は、元の発券結果だけを再生する。
	s, err := d.f.PurchaseStandard(ctx, issued.win)
	mustFinance(t, err)
	again, err := d.f.WriteWin5(ctx, issued.win5, issued.win5Request)
	mustFinance(t, err)
	if !s.Replay || s.Ticket.ID != issued.winID || s.Ticket.Status != usecase.TicketOpen ||
		!again.Replay || again.Ticket.ID != issued.win5ID || again.Ticket.Status != usecase.TicketOpen {
		t.Fatal("発券の重複")
	}
	d.balance(20+gross+eventPaid+bonus-120, 0, 0, 0)
	if p5Count(t, d.db, "SELECT COUNT(*) FROM fgb_receipts WHERE operation_key IN (?, ?, ?, ?)",
		"interaction:"+issued.win.Interaction, "interaction:"+issued.win5Request, "win5:end:"+d.week, "weekly:"+d.week) != 4 {
		t.Fatal("通常・WIN5の購入、開催精算、週次の受領証が揃わない")
	}
	weekly, err := d.read.Weekly(ctx, "101")
	mustFinance(t, err)
	f, r := weekly.OwnFinance, weekly.OwnBonus
	if f == nil || f.Bets != bets || f.Races != races || f.Stake != stake || f.Payout != paid || r == nil || r.Profit != paid-stake || r.Amount != bonus {
		t.Fatalf("開催1枚・返還除外・週次純益の不一致 %+v / %+v", f, r)
	}
	ranks, err := d.read.FGRanking(ctx, true)
	mustFinance(t, err)
	if refund {
		if len(ranks) != 0 || f.ROI != nil {
			t.Fatal("返還券が回収率に混入", ranks)
		}
	} else if len(ranks) != 1 || ranks[0].Tickets != bets || ranks[0].ROI == nil ||
		f.ROI == nil || *ranks[0].ROI != *f.ROI || *f.ROI != float64(paid)/float64(stake) {
		t.Fatal("週間集計と通算回収率の不一致", ranks)
	}
	t.Logf("通常 %d、WIN5 %d、週次成立 %d枚 %d F$、報奨 %d F$、返済120 F$", gross, eventPaid, f.Bets, f.Stake, r.Amount)
}

func (d *ticketDesk) finishRemaining(refunded bool) {
	d.t.Helper()
	for slot := 11; slot <= 14; slot++ {
		mustFinance(d.t, d.f.ReconcileWin5(d.ctx, d.week, false))
		v := d.view("101")
		previous := slot - 11
		if v.Final != refunded || (!refunded && (v.Ticket.Status != usecase.TicketOpen ||
			v.Legs[previous].WinnerID != d.line[previous].HorseID)) {
			d.t.Fatalf("第%d枠の前にWIN5が想定外の状態: %+v", slot, v.Ticket)
		}
		_, err := d.f.Open(d.ctx, usecase.FinanceRaceID(d.week, slot))
		mustFinance(d.t, err)
		d.finish(slot)
	}
}
