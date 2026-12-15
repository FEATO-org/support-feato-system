package infrastructure

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

// 合成番組で全組を個別に購入し、着順を事前に使わず順不同と着順指定を比較する。
func TestRacingQuinellaMariaDB(t *testing.T) {
	db := p5Database(t, "SFS_RACING_QUINELLA_TEST_DSN")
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
	serial := 86000
	request := func() string { serial++; return strconv.Itoa(serial) }
	const user = "911"
	mustFinance(t, finance.Join(ctx, user, request(), usecase.FGBConsentVersion))
	// 旧同意行が残る参加口座。公開名の扱いに依存せず、順位と本人の成立券集計を照合する。
	_, err = db.ExecContext(ctx, "INSERT INTO fgb_ranking_consents(discord_id,alias,granted_us) VALUES (?,?,?)", user, "試験参加", week.UnixMicro())
	mustFinance(t, err)
	plan, err := store.PreviewStandardAdmin(ctx, "999", "enable")
	mustFinance(t, err)
	if plan.Before.Quinella || plan.ApprovedForGuild || !plan.After.Quinella || plan.After.Profile != "r4x1-b-v1" {
		t.Fatalf("初期設定・試験運用版: %+v", plan)
	}
	_, err = store.ApplyStandardAdmin(ctx, plan, usecase.RacingAdminActor{GuildID: "999", UserID: "912", InteractionID: request()})
	mustFinance(t, err)
	card, err := finance.Open(ctx, "2027-01-04/01")
	mustFinance(t, err)
	if card.Standard == nil || card.PurchaseLimit() != 1000 {
		t.Fatal("形式3で発売されていない")
	}
	quote := func(price racing.StandardPrice) usecase.FinanceBet {
		t.Helper()
		for _, rule := range card.Standard.Rules {
			if rule.Kind == price.Kind {
				return usecase.FinanceBet{RaceID: card.ID, User: user, Interaction: request(), Kind: price.Kind, Selection: slices.Clone(price.Selection), Stake: 10,
					ExpectedOddsVersion: rule.ModelVersion, ExpectedRuleVersion: rule.Version, ExpectedOddsTenths: price.Tenths}
			}
		}
		t.Fatal("券種ルール欠損")
		return usecase.FinanceBet{}
	}
	var first usecase.FinanceBet
	var firstID int64
	pairs, ordered := 0, 0
	for _, price := range card.Standard.Prices {
		if price.Kind != racing.TicketQuinella && price.Kind != racing.TicketExacta {
			continue
		}
		bet := quote(price)
		if bet.Kind == racing.TicketQuinella {
			slices.Reverse(bet.Selection)
			pairs++
		} else {
			ordered++
		}
		receipt, err := finance.PurchaseStandard(ctx, bet)
		mustFinance(t, err)
		if receipt.Ticket.SelectionKey != price.Key || receipt.Ticket.OddsTenths != price.Tenths {
			t.Fatal("正規化または発券価格が不一致")
		}
		if firstID == 0 && bet.Kind == racing.TicketQuinella {
			first, firstID = bet, receipt.Ticket.ID
			// 応答を紛失し同じ操作IDで正順を再送。逆順と同じ受領証であること。
			slices.Reverse(first.Selection)
			replay, err := finance.PurchaseStandard(ctx, first)
			mustFinance(t, err)
			if !replay.Replay || !reflect.DeepEqual(replay.Ticket, receipt.Ticket) {
				t.Fatal("逆順を別券として再処理")
			}
		}
	}
	n := len(card.Entries)
	if n != 8 || pairs != n*(n-1)/2 || ordered != 2*pairs {
		t.Fatalf("発売数: 馬連%d 馬単%d", pairs, ordered)
	}
	first.ExpectedTicketID = firstID
	for _, invalid := range []func(*usecase.FinanceBet){
		func(b *usecase.FinanceBet) { b.ExpectedOddsTenths++ },
		func(b *usecase.FinanceBet) { b.ExpectedOddsVersion = "unknown" },
		func(b *usecase.FinanceBet) { b.ExpectedRuleVersion = "unknown" },
	} {
		b := first
		b.Interaction = request()
		invalid(&b)
		_, err := finance.PurchaseStandard(ctx, b)
		expectFinance(t, err, usecase.ErrFinanceConflict)
	}
	for _, bad := range [][]int{{1, 1}, {1, 999}, {2}, {1, 2, 3}} {
		b := first
		b.ExpectedTicketID, b.Interaction, b.Selection = 0, request(), bad
		_, err := finance.PurchaseStandard(ctx, b)
		expectFinance(t, err, usecase.ErrInvalidBet)
	}
	first.Interaction, first.Stake = request(), 100
	broken := usecase.NewRacingFinance(interruptedFinanceStore{RacingFinanceStore: store, failKind: "reserve"})
	_, err = broken.PurchaseStandard(ctx, first)
	expectFinance(t, err, errFinanceFault)
	increased, err := finance.PurchaseStandard(ctx, first)
	mustFinance(t, err)
	if increased.Ticket.ID == firstID || increased.Ticket.Stake != 110 {
		t.Fatal("増額失敗")
	}
	first.Interaction, first.Stake, first.ExpectedTicketID = request(), 10, increased.Ticket.ID
	reduced, err := finance.ChangeStandard(ctx, first)
	mustFinance(t, err)
	first.Interaction, first.Stake, first.ExpectedTicketID = request(), 1000-10*int64(pairs+ordered), reduced.Ticket.ID
	increased, err = finance.PurchaseStandard(ctx, first)
	mustFinance(t, err)
	first.Interaction, first.Stake, first.ExpectedTicketID = request(), 10, increased.Ticket.ID
	_, err = finance.PurchaseStandard(ctx, first)
	expectFinance(t, err, usecase.ErrInvalidBet)
	a, err := finance.Account(ctx, user)
	mustFinance(t, err)
	if a.Balance != (fgb.Balances{Held: 1000}) {
		t.Fatalf("拘束: %+v", a.Balance)
	}
	before, err := finance.Audit(ctx)
	mustFinance(t, err)
	if before.OpenTickets != int64(pairs+ordered) {
		t.Fatalf("改券の二重計上: %+v", before)
	}
	history, err := read.Tickets(ctx, user, 0)
	mustFinance(t, err)
	var selected []usecase.PublicFinanceEntry
	for _, e := range card.Entries {
		if slices.Contains(first.Selection, e.HorseID) {
			selected = append(selected, e)
		}
	}
	slices.SortFunc(selected, func(a, b usecase.PublicFinanceEntry) int { return a.Number - b.Number })
	want := fmt.Sprintf("%d番 %s－%d番 %s", selected[0].Number, selected[0].Name, selected[1].Number, selected[1].Name)
	if history.Rows[0].Horse != want || history.Rows[0].ID != increased.Ticket.ID || history.Rows[1].Status != usecase.TicketReplaced {
		t.Fatalf("本人履歴 %+v", history.Rows)
	}
	reopened, err := finance.Open(ctx, card.ID)
	mustFinance(t, err)
	if !reflect.DeepEqual(reopened, card) {
		t.Fatal("購入後に凍結表が変化")
	}
	clock.set(card.Cutoff)
	_, err = finance.ChangeStandard(ctx, first)
	expectFinance(t, err, usecase.ErrBettingClosed)
	_, err = finance.Close(ctx, card.ID)
	mustFinance(t, err)
	clock.set(card.Scheduled)
	_, err = finance.Start(ctx, card.ID)
	mustFinance(t, err)
	result, err := finance.ConfirmResult(ctx, card.ID)
	mustFinance(t, err)
	for range 2 {
		_, err = finance.SettleRace(ctx, card.ID)
		mustFinance(t, err)
	}
	settled, err := read.SettlementForRace(ctx, card.ID)
	mustFinance(t, err)
	if len(settled.Owners) != 1 || len(settled.Owners[0].Tickets) != pairs+ordered || settled.Owners[0].Stake != 1000 {
		t.Fatal("確定枚数・購入総額が不一致")
	}
	top := []int{result.Result.Finish[0].HorseID, result.Result.Finish[1].HorseID}
	wins := map[racing.StandardKind]int{}
	var gross int64
	for _, ticket := range settled.Owners[0].Tickets {
		hit := slices.Equal(ticket.Selection, top) || ticket.Kind == racing.TicketQuinella && slices.Equal(ticket.Selection, []int{top[1], top[0]})
		if hit {
			wins[ticket.Kind]++
			if ticket.Status != usecase.TicketWon || ticket.Payout != ticket.Stake*int64(ticket.OddsTenths)/10 {
				t.Fatalf("払戻不一致: %+v", ticket)
			}
			gross += ticket.Payout
		} else if ticket.Status != usecase.TicketLost || ticket.Payout != 0 {
			t.Fatalf("3着以下または馬単逆順で的中: %+v", ticket)
		}
	}
	a, err = finance.Account(ctx, user)
	mustFinance(t, err)
	if wins[racing.TicketQuinella] != 1 || wins[racing.TicketExacta] != 1 || settled.Owners[0].Payout != gross || a.Balance != (fgb.Balances{Available: gross}) {
		t.Fatalf("精算: %v, %+v", wins, a.Balance)
	}

	// 中止時は取消済み・旧券を除いた全券を返還。成立枚数・ROI・週報からは除く。
	card, err = finance.Open(ctx, "2027-01-04/02")
	mustFinance(t, err)
	var choices []racing.StandardPrice
	for _, price := range card.Standard.Prices {
		if price.Kind == racing.TicketQuinella {
			choices = append(choices, price)
		}
	}
	buy := func(i int) int64 {
		t.Helper()
		x, err := finance.PurchaseStandard(ctx, quote(choices[i]))
		mustFinance(t, err)
		return x.Ticket.ID
	}
	x, y := buy(0), buy(1)
	_, err = finance.CancelStandard(ctx, card.ID, user, request(), x)
	mustFinance(t, err)
	z := buy(0)
	_, err = finance.CancelAll(ctx, card.ID, user, request(), []int64{x, y})
	expectFinance(t, err, usecase.ErrFinanceConflict)
	_, err = finance.CancelAll(ctx, card.ID, user, request(), []int64{y, z})
	mustFinance(t, err)
	buy(0)
	buy(1)
	_, err = finance.CancelRace(ctx, card.ID, "試験中止")
	mustFinance(t, err)
	_, err = finance.SettleRace(ctx, card.ID)
	mustFinance(t, err)
	refund, err := read.SettlementForRace(ctx, card.ID)
	mustFinance(t, err)
	if len(refund.Owners) != 1 || len(refund.Owners[0].Tickets) != 2 || refund.Owners[0].Net != 0 || refund.Owners[0].Payout != 20 {
		t.Fatalf("中止返還: %+v", refund.Owners)
	}
	after, err := finance.Account(ctx, user)
	mustFinance(t, err)
	if after.Balance != a.Balance {
		t.Fatalf("中止返還後の残高: %+v", after.Balance)
	}
	ranks, err := read.FGRanking(ctx, true)
	mustFinance(t, err)
	if len(ranks) != 1 || ranks[0].Rank != 1 {
		t.Fatalf("ROI: %+v", ranks)
	}
	clock.set(week.AddDate(0, 0, 7))
	summary, err := read.Weekly(ctx, user)
	mustFinance(t, err)
	if own := summary.OwnFinance; own == nil || own.Bets != int64(pairs+ordered) || own.Races != 1 || own.Stake != 1000 || own.Payout != gross ||
		own.ROI == nil || *own.ROI != float64(gross)/1000 {
		t.Fatalf("週間成立券: %+v", own)
	}
	audit, err := finance.Audit(ctx)
	mustFinance(t, err)
	if audit.OpenTickets != 0 {
		t.Fatal(audit)
	}
	t.Logf("馬連%d組・馬単%d通りで各1枚的中、払戻%d F$、中止返還20 F$。監査 %+v", pairs, ordered, gross, audit)
}
