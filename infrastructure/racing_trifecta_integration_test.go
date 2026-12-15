package infrastructure

import (
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

// 比較候補はこの隔離DB内だけの差し替え。実際の採用レジストリからは承認できない。
func TestRacingTrifectaMariaDB(t *testing.T) {
	db := p5Database(t, "SFS_RACING_TRIFECTA_TEST_DSN")
	ctx := t.Context()
	week := racing.WeekStart(time.Date(2027, 1, 4, 12, 0, 0, 0, time.UTC))
	clock := new(p5Clock)
	clock.set(week)
	store := NewRacingFinanceRepository(db)
	store.clock, store.fixtureUnmanaged = clock.now, true
	reader := NewRacingReadRepository(db)
	reader.clock = clock.now
	read := usecase.NewRacingRead(reader)
	// この固定fixtureの第1競走は1→5→4（馬ID）で、購入上限と最高倍率を同時に通せる。
	draw := 0
	finance := usecase.NewRacingFinanceWithSeedSource(store, true, func() (int64, error) {
		draw++
		if draw == 1 {
			return 50, nil
		}
		return 555, nil
	})
	master, err := racing.GenerateMasterVersion(7301, racing.V9MasterVersion)
	mustFinance(t, err)
	repo := NewRacingRepository(db)
	mustFinance(t, repo.Initialize(ctx, master))
	schedule, err := racing.GenerateScheduleVersion(ctx, master, week, 105, nil, racing.OptimizedScheduleVersion, nil)
	mustFinance(t, err)
	mustFinance(t, repo.Confirm(ctx, schedule, time.Time{}))
	_, err = db.ExecContext(ctx, "INSERT INTO racing_settings(id,guild_id,channel_id,role_id,notifications,role_sync,revision,updated_us) VALUES (1,'999','','',0,0,1,1)")
	mustFinance(t, err)
	_, err = db.ExecContext(ctx, "INSERT INTO racing_operations(id,first_week,activated_us) VALUES (1,?,?)", week.Format("2006-01-02"), week.UnixMicro())
	mustFinance(t, err)
	const user, other = "911", "912"
	serial := 9000
	request := func() string { serial++; return strconv.Itoa(serial) }
	mustFinance(t, finance.Join(ctx, user, request(), usecase.FGBConsentVersion))
	mustFinance(t, finance.Join(ctx, other, request(), usecase.FGBConsentVersion))
	actor := func() usecase.RacingAdminActor {
		return usecase.RacingAdminActor{GuildID: "999", UserID: "913", InteractionID: request()}
	}
	const profile racing.StandardProfile = "r4x1-b-t1000-v1"
	digest := racing.StandardProfileDigest(profile)
	approval := StandardProfileApproval{Profile: profile, Digest: digest}
	change := StandardSaleChange{Market: racing.TicketTrifecta, Enabled: true, Profile: profile, ProfileDigest: digest}
	expectFinance(t, store.ApproveStandardProfile(ctx, approval, actor()), usecase.ErrFinanceState)
	expectFinance(t, store.ChangeStandardSale(ctx, change, actor()), usecase.ErrFinanceState)
	plan, err := store.PreviewStandardAdmin(ctx, "999", "enable")
	mustFinance(t, err)
	if plan.After.Trifecta || !plan.After.Exacta || plan.After.Profile != "r4x1-b-v1" {
		t.Fatal("旧一括設定からの意図しない発売")
	}
	store.standardManifest = []racing.StandardRelease{{Profile: profile, Digest: digest, State: racing.StandardApproved, Place: true, Exacta: true, Quinella: true, Trifecta: true}}
	expectFinance(t, store.ChangeStandardSale(ctx, change, actor()), usecase.ErrFinanceState)
	mustFinance(t, store.ApproveStandardProfile(ctx, approval, actor()))
	enable := func(kind racing.StandardKind, on bool) {
		x := change
		x.Market, x.Enabled = kind, on
		mustFinance(t, store.ChangeStandardSale(ctx, x, actor()))
	}
	for _, kind := range []racing.StandardKind{racing.TicketWin, racing.TicketPlace, racing.TicketQuinella, racing.TicketExacta, racing.TicketTrifecta} {
		enable(kind, true)
	}
	card, err := finance.Open(ctx, "2027-01-04/01")
	mustFinance(t, err)
	if card.Standard == nil || len(card.Standard.Prices) != 436 || card.PurchaseLimit() != 1000 {
		t.Fatal("5券種の凍結表がない")
	}
	enable(racing.TicketTrifecta, false)
	again, err := finance.Open(ctx, card.ID)
	mustFinance(t, err)
	if !reflect.DeepEqual(card, again) {
		t.Fatal("設定解除が既発売の競走に波及")
	}
	enable(racing.TicketTrifecta, true)
	bet := func(player string, kind racing.StandardKind, amount int64, ids ...int) usecase.FinanceBet {
		t.Helper()
		for _, price := range card.Standard.Prices {
			if price.Kind != kind || !slices.Equal(price.Selection, ids) {
				continue
			}
			for _, rule := range card.Standard.Rules {
				if rule.Kind == kind {
					return usecase.FinanceBet{User: player, RaceID: card.ID, Interaction: request(), Kind: kind, Stake: amount, Selection: ids, ExpectedOddsVersion: rule.ModelVersion, ExpectedRuleVersion: rule.Version, ExpectedOddsTenths: price.Tenths}
				}
			}
		}
		t.Fatalf("価格がない %s %v", kind, ids)
		return usecase.FinanceBet{}
	}
	tri := func(amount int64) usecase.FinanceBet { return bet(user, racing.TicketTrifecta, amount, 1, 5, 4) }
	for _, invalid := range [][]int{{1, 1, 4}, {1, 5}, {1, 5, 999}, {1, 5, 4, 15}} {
		b := tri(10)
		b.Selection = invalid
		_, err = finance.PurchaseStandard(ctx, b)
		expectFinance(t, err, usecase.ErrInvalidBet)
	}
	stale := tri(10)
	stale.ExpectedOddsVersion = "r4x1-b-t100-v1"
	_, err = finance.PurchaseStandard(ctx, stale)
	expectFinance(t, err, usecase.ErrFinanceConflict)

	// 単勝は旧コマンドで購入し、同一人物の単勝・複勝・三連単2点を同居させる。
	_, err = finance.Purchase(ctx, usecase.FinanceBet{User: user, RaceID: card.ID, Interaction: request(), HorseID: 1, Stake: 100})
	mustFinance(t, err)
	place, err := finance.PurchaseStandard(ctx, bet(user, racing.TicketPlace, 100, 5))
	mustFinance(t, err)
	initial := tri(100)
	_, err = usecase.NewRacingFinance(lostCommitResponse{store}).PurchaseStandard(ctx, initial)
	expectFinance(t, err, errFinanceFault)
	first, err := finance.PurchaseStandard(ctx, initial)
	mustFinance(t, err)
	if !first.Replay || first.Ticket.HorseID != 0 || first.Ticket.SelectionKey != "1:5:4" || first.Ticket.OddsTenths != 10000 {
		t.Fatalf("凍結価格/再送: %+v", first)
	}
	collision := initial
	collision.Selection = []int{5, 1, 4}
	_, err = finance.PurchaseStandard(ctx, collision)
	expectFinance(t, err, usecase.ErrFinanceConflict)
	reverse, err := finance.PurchaseStandard(ctx, bet(user, racing.TicketTrifecta, 100, 5, 1, 4))
	mustFinance(t, err)
	if reverse.Ticket.SelectionKey != "5:1:4" {
		t.Fatal("逆順が同じ買い目になった")
	}

	// 改券の旧券解除後、新券の保存に失敗しても旧券と拘束・台帳を保存する。
	add := tri(500)
	add.ExpectedTicketID = first.Ticket.ID
	_, err = db.ExecContext(ctx, "CREATE TRIGGER fail_trifecta BEFORE INSERT ON racing_tickets FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fixture'")
	mustFinance(t, err)
	if _, err = finance.PurchaseStandard(ctx, add); err == nil {
		t.Fatal("故障時に改券成立")
	}
	_, err = db.ExecContext(ctx, "DROP TRIGGER fail_trifecta")
	mustFinance(t, err)
	view, err := read.TicketManagement(ctx, user, card.ID)
	mustFinance(t, err)
	if view.Total != 400 || view.Account.Balance.Held != 400 || len(view.Tickets) != 4 {
		t.Fatalf("改券の部分適用: %d %+v", view.Total, view.Account.Balance)
	}
	increased, err := finance.PurchaseStandard(ctx, add)
	mustFinance(t, err)
	if increased.Ticket.Stake != 600 || increased.Ticket.ID == first.Ticket.ID {
		t.Fatal("同一順の増額が改券されない")
	}
	update := tri(700)
	update.ExpectedTicketID = increased.Ticket.ID
	active, err := finance.ChangeStandard(ctx, update)
	mustFinance(t, err)
	_, err = finance.PurchaseStandard(ctx, tri(10))
	expectFinance(t, err, usecase.ErrFinanceConflict)
	_, err = finance.PurchaseStandard(ctx, bet(user, racing.TicketTrifecta, 10, 4, 5, 1))
	expectFinance(t, err, usecase.ErrInvalidBet)
	full, err := finance.PurchaseStandard(ctx, bet(other, racing.TicketTrifecta, 1000, 1, 5, 4))
	mustFinance(t, err)
	for _, bad := range []string{"odds_tenths=10001", "ticket_kind='unknown'", "stake=1010"} {
		if _, err = db.ExecContext(ctx, "UPDATE racing_tickets SET "+bad+" WHERE id=?", full.Ticket.ID); err == nil {
			t.Fatalf("SQL上限違反 %s", bad)
		}
	}
	audit, err := finance.Audit(ctx)
	mustFinance(t, err)
	if audit.OpenTickets != 5 {
		t.Fatalf("改券後の有効券: %+v", audit)
	}
	clock.set(card.Cutoff)
	_, err = finance.CancelStandard(ctx, card.ID, user, request(), active.Ticket.ID)
	expectFinance(t, err, usecase.ErrBettingClosed)
	_, err = finance.PurchaseStandard(ctx, bet(other, racing.TicketTrifecta, 10, 4, 5, 1))
	expectFinance(t, err, usecase.ErrBettingClosed)
	_, err = finance.Close(ctx, card.ID)
	mustFinance(t, err)
	clock.set(card.Scheduled)
	_, err = finance.Start(ctx, card.ID)
	mustFinance(t, err)
	result, err := finance.ConfirmResult(ctx, card.ID)
	mustFinance(t, err)
	if result.Result.Finish[0].HorseID != 1 || result.Result.Finish[1].HorseID != 5 || result.Result.Finish[2].HorseID != 4 {
		t.Fatalf("固定fixtureが変化: %+v", result.Result.Finish)
	}
	_, err = db.ExecContext(ctx, "CREATE TRIGGER fail_payout BEFORE UPDATE ON racing_tickets FOR EACH ROW BEGIN IF OLD.id="+strconv.FormatInt(full.Ticket.ID, 10)+" THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fixture'; END IF; END")
	mustFinance(t, err)
	if _, err = finance.SettleRace(ctx, card.ID); err == nil {
		t.Fatal("故障時に全券精算成立")
	}
	_, err = db.ExecContext(ctx, "DROP TRIGGER fail_payout")
	mustFinance(t, err)
	unchanged, err := finance.Audit(ctx)
	mustFinance(t, err)
	if !reflect.DeepEqual(audit, unchanged) {
		t.Fatalf("一部精算: %+v != %+v", audit, unchanged)
	}

	// 2ワーカーが同じ競走を同時精算しても、的中券にだけ一度払戻。
	done, start := make(chan error, 2), make(chan struct{})
	for range 2 {
		go func(id string) { <-start; _, e := finance.SettleRace(ctx, id); done <- e }(card.ID)
	}
	close(start)
	for range 2 {
		mustFinance(t, <-done)
	}
	account, err := finance.Account(ctx, other)
	mustFinance(t, err)
	if account.Balance != (fgb.Balances{Available: 1_000_000}) {
		t.Fatalf("上限払戻: %+v", account.Balance)
	}
	normal, err := finance.Account(ctx, user)
	mustFinance(t, err)
	want := int64(700000 + place.Ticket.OddsTenths*10)
	for _, p := range card.Standard.Prices {
		if p.Kind == racing.TicketWin && p.Selection[0] == 1 {
			want += int64(p.Tenths * 10)
		}
	}
	if normal.Balance != (fgb.Balances{Available: want}) {
		t.Fatalf("混在精算: %+v != %d", normal.Balance, want)
	}
	history, err := read.Tickets(ctx, user, 0)
	mustFinance(t, err)
	if len(history.Rows) < 2 || history.Rows[0].Status != usecase.TicketWon || history.Rows[0].Payout != 700000 || strings.Count(history.Rows[0].Horse, "→") != 2 {
		t.Fatalf("本人履歴: %+v", history.Rows)
	}
	var lost int
	mustFinance(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM racing_tickets WHERE id=? AND ticket_state='lost' AND payout=0", reverse.Ticket.ID).Scan(&lost))
	if lost != 1 {
		t.Fatal("逆順的中")
	}

	card, err = finance.Open(ctx, "2027-01-04/02")
	mustFinance(t, err)
	buy := func(i int) int64 {
		t.Helper()
		x, err := finance.PurchaseStandard(ctx, bet(user, racing.TicketTrifecta, 50, card.Entries[i].HorseID, card.Entries[1].HorseID, card.Entries[2].HorseID))
		mustFinance(t, err)
		return x.Ticket.ID
	}
	one, two := buy(0), buy(3)
	_, err = finance.CancelStandard(ctx, card.ID, other, request(), one)
	expectFinance(t, err, usecase.ErrFinanceConflict)
	_, err = finance.CancelStandard(ctx, card.ID, user, request(), one)
	mustFinance(t, err)
	three := buy(0)
	_, err = finance.CancelAll(ctx, card.ID, user, request(), []int64{one, two})
	expectFinance(t, err, usecase.ErrFinanceConflict)
	req := request()
	_, err = finance.CancelAll(ctx, card.ID, user, req, []int64{two, three})
	mustFinance(t, err)
	cancelled, err := finance.CancelAll(ctx, card.ID, user, req, []int64{two, three})
	mustFinance(t, err)
	if !cancelled.Replay {
		t.Fatal("全取消の二重処理")
	}
	buy(0)
	buy(3)
	_, err = finance.CancelRace(ctx, card.ID, "試験中止")
	mustFinance(t, err)
	for range 2 {
		_, err = finance.SettleRace(ctx, card.ID)
		mustFinance(t, err)
	}
	refunded, err := finance.Account(ctx, user)
	mustFinance(t, err)
	if refunded.Balance != normal.Balance {
		t.Fatal("中止全返還に失敗")
	}
	after, err := finance.Audit(ctx)
	mustFinance(t, err)
	if after.OpenTickets != 0 {
		t.Fatalf("未精算あり: %+v", after)
	}
	clock.set(week.AddDate(0, 0, 7))
	summary, err := read.Weekly(ctx, user)
	mustFinance(t, err)
	if own := summary.OwnFinance; own == nil || own.Races != 1 || own.Bets != 4 || own.Stake != 1000 || own.Payout != want {
		t.Fatalf("成立券以外の重複集計: %+v", own)
	}
	t.Logf("4券混在 %d、上限払戻 1000000、中止返還 100。監査: %+v", want, after)
}
