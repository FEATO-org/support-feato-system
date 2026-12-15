package infrastructure

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

type win5Test struct {
	t        *testing.T
	ctx      context.Context
	db       *sql.DB
	clock    *p5Clock
	week     string
	schedule racing.Schedule
	repo     *RacingFinanceRepository
	f        *usecase.RacingFinance
	read     *usecase.RacingRead
	seq      int
}

func (x *win5Test) token() string { x.seq++; return strconv.Itoa(x.seq) }
func (x *win5Test) admin() usecase.RacingAdminActor {
	return usecase.RacingAdminActor{GuildID: "901", UserID: "902", InteractionID: x.token()}
}

// 運用版には発売登録の注入経路を設けない。隔離テストだけで読取にも同じ提案を与える。
type win5ReadFixture struct {
	store *RacingReadRepository
	repo  *RacingFinanceRepository
}

func (f win5ReadFixture) View(ctx context.Context, work func(usecase.RacingReadSnapshot) error) error {
	return f.store.View(ctx, func(tx usecase.RacingReadSnapshot) error {
		tx.(*racingFinanceTx).win5Approval = f.repo.win5Approval
		return work(tx)
	})
}

func newWin5Test(t *testing.T, mode string, slot, n int, bonus, notify bool) *win5Test {
	t.Helper()
	db := p5Database(t, "SFS_RACING_WIN5_"+mode+"_TEST_DSN")
	ctx := t.Context()
	start := racing.WeekStart(time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC))
	x := &win5Test{t: t, ctx: ctx, db: db, clock: &p5Clock{}, week: start.Format(racingDate), repo: NewRacingFinanceRepository(db), seq: 10000}
	x.repo.clock = x.clock.now
	x.clock.set(start.Add(-time.Hour))
	rr := NewRacingReadRepository(db)
	rr.clock = x.clock.now
	x.read = usecase.NewRacingRead(win5ReadFixture{rr, x.repo})
	x.f = usecase.NewRacingFinanceWithSeedSource(x.repo, true, func() (int64, error) { return 555, nil })
	mustFinance(t, x.repo.SaveRacingSettings(ctx, usecase.RacingSettings{GuildID: "901", ChannelID: "903", Notifications: notify}, x.admin()))
	base := NewRacingRepository(db)
	m, err := racing.GenerateMasterVersion(7301, racing.V9MasterVersion)
	mustFinance(t, err)
	mustFinance(t, base.Initialize(ctx, m))
	x.schedule, err = racing.GenerateScheduleVersion(ctx, m, start, 105, nil, racing.SlotScheduleVersion, nil)
	mustFinance(t, err)
	mustFinance(t, base.Confirm(ctx, x.schedule, time.Time{}))
	if bonus {
		mustFinance(t, x.f.PlanWeeklyBonus(ctx, x.week, usecase.WeeklyBonusReviewSHA, x.admin()))
	}
	for i := 1; i <= n; i++ {
		mustFinance(t, x.f.Join(ctx, strconv.Itoa(100+i), x.token(), usecase.FGBConsentVersion))
	}
	if mode != "CONTROL" {
		x.repo.win5Approval = &usecase.Win5Approval{FromWeek: x.week, GuildID: "901", RuleVersion: racing.Win5RuleVersion, PriceVersion: racing.Win5PriceVersion, NotifyDM: notify}
	}
	x.clock.set(x.schedule.Races[slot-1].Start.Add(-10 * time.Minute))
	preview, err := x.repo.PreviewRacingActivation(ctx)
	mustFinance(t, err)
	if preview.Slot != slot {
		t.Fatal(preview)
	}
	mustFinance(t, x.repo.ConfirmRacingActivation(ctx, preview, x.admin()))
	now := time.Now()
	_, err = usecase.NewRacingOperations(x.repo, x.f).Reconcile(ctx, true)
	mustFinance(t, err)
	t.Logf("initial ordinary+WIN5 reconcile %s, contract bytes=%d", time.Since(now), p5Count(t, db, "SELECT COALESCE(MAX(OCTET_LENGTH(contract)),0) FROM racing_win5_events"))
	if mode == "CONTROL" || slot > 10 {
		if p5Count(t, db, "SELECT COUNT(*) FROM racing_win5_events") != 0 {
			t.Fatal("unexpected sale")
		}
	} else if p5Count(t, db, "SELECT COUNT(*) FROM racing_win5_legs") != 5 || p5Count(t, db, "SELECT COUNT(*) FROM racing_finance_races WHERE slot>? AND frozen IS NOT NULL", slot) != 0 {
		t.Fatal("missing event or future ordinary inputs were frozen")
	}
	return x
}

func (x *win5Test) id(i int) string { return usecase.FinanceRaceID(x.week, i+10) }

func (x *win5Test) view(user string) usecase.Win5View {
	x.t.Helper()
	v, err := x.read.Win5(x.ctx, "901", user, "")
	mustFinance(x.t, err)
	return v
}

func (x *win5Test) line() racing.Win5Line {
	var picks racing.Win5Line
	for i, l := range x.view("101").Legs {
		picks[i] = racing.Win5Pick{RaceID: l.RaceID, HorseID: l.Entries[0].HorseID}
	}
	return picks
}

func (x *win5Test) order(user string, line racing.Win5Line, stake int64) usecase.Win5Order {
	x.t.Helper()
	v := x.view(user)
	o, err := x.read.PreviewWin5(x.ctx, usecase.Win5Order{GuildID: "901", User: user, EventID: v.ID, ContractSHA: v.ContractSHA, PriceVersion: v.PriceVersion,
		RuleVersion: v.RuleVersion, Line: line, Stake: stake, ExpectedTicketID: v.Ticket.ID, Cancel: stake == 0})
	mustFinance(x.t, err)
	return o
}

func (x *win5Test) write(o usecase.Win5Order) usecase.Win5Ticket {
	x.t.Helper()
	r, err := x.f.WriteWin5(x.ctx, o, x.token())
	mustFinance(x.t, err)
	return r.Ticket
}

func (x *win5Test) run(i int, late bool) (int, string) {
	x.t.Helper()
	id := x.id(i)
	r := x.schedule.Races[9+i]
	x.clock.set(r.Start.Add(-10 * time.Minute))
	card, err := x.f.Open(x.ctx, id)
	mustFinance(x.t, err)
	if i < 4 {
		_, err = x.f.Purchase(x.ctx, usecase.FinanceBet{RaceID: id, User: "101", HorseID: card.Entries[0].HorseID, Stake: 10, Interaction: x.token()})
		mustFinance(x.t, err)
	}
	x.clock.set(r.Start.Add(time.Minute))
	_, err = x.f.Close(x.ctx, id)
	mustFinance(x.t, err)
	_, err = x.f.Start(x.ctx, id)
	mustFinance(x.t, err)
	_, err = x.f.ConfirmResult(x.ctx, id)
	mustFinance(x.t, err)
	if late {
		x.clock.set(r.Start.Add(4 * time.Hour))
	}
	_, err = x.f.SettleRace(x.ctx, id)
	mustFinance(x.t, err)
	var winner int
	var digest string
	mustFinance(x.t, x.db.QueryRowContext(x.ctx, "SELECT JSON_EXTRACT(result,'$.Finish[0].HorseID'),SHA2(CONCAT(frozen,result),256) FROM racing_finance_races WHERE id=?", id).Scan(&winner, &digest))
	return winner, digest
}

func TestWin5MariaDBSettlement(t *testing.T) {
	// 同じ通常競走を先に別の隔離スキーマで最後まで実行。比較用に全勝・1脚違いを確定しておく。
	control := newWin5Test(t, "CONTROL", 10, 2, false, false)
	var picks racing.Win5Line
	var digests [5]string
	for i := range picks {
		picks[i].RaceID = control.id(i)
		picks[i].HorseID, digests[i] = control.run(i, i == 4)
	}
	mustFinance(t, control.f.WeeklySettlement(t.Context(), control.week))
	x := newWin5Test(t, "FULL", 10, 5, true, false)
	ctx := x.ctx
	o := x.order("101", picks, 100)
	if o.Gross <= 6000 {
		t.Fatalf("fixture requires top tier, got %d", o.Gross)
	}
	losing := picks
	for _, e := range x.view("101").Legs[0].Entries {
		if e.HorseID != picks[0].HorseID {
			losing[0].HorseID = e.HorseID
			break
		}
	}
	lost := usecase.NewRacingFinance(lostCommitResponse{x.repo})
	token := x.token()
	_, err := lost.WriteWin5(ctx, o, token)
	expectFinance(t, err, errFinanceFault)
	retry, err := x.f.WriteWin5(ctx, o, token)
	mustFinance(t, err)
	if !retry.Replay || retry.Ticket.ID != 1 {
		t.Fatal(retry)
	}
	other := o
	other.User = "102"
	_, err = x.f.WriteWin5(ctx, other, token)
	expectFinance(t, err, usecase.ErrFinanceConflict)
	for i := 102; i <= 105; i++ {
		x.write(x.order(strconv.Itoa(i), losing, 10))
	}
	mustFinance(t, x.f.Correct(ctx, usecase.FinanceCorrection{User: "101", Actor: "902", Request: x.token(), Reason: "synthetic debt", Debt: o.Gross + 1200}))
	for i := range picks {
		_, digest := x.run(i, i == 4)
		if digest != digests[i] {
			t.Fatalf("changed ordinary calculation for %d", i)
		}
		if i == 4 {
			break
		}
		mustFinance(t, x.f.ReconcileWin5(ctx, x.week, false))
		v := x.view("102")
		if v.Legs[i].WinnerID != picks[i].HorseID || v.Final || v.Ticket.Status != usecase.TicketOpen {
			t.Fatal("leaked or missing progress", v)
		}
		a, err := x.f.Account(ctx, "102")
		mustFinance(t, err)
		if a.Balance.Held != 10 {
			t.Fatal(a)
		}
	}
	expectFinance(t, x.f.WeeklySettlement(ctx, x.week), usecase.ErrFinanceState)
	expectFinance(t, x.f.Leave(ctx, "102", x.token()), usecase.ErrFinanceState)
	_, err = x.f.Open(ctx, "2027-01-11/01")
	expectFinance(t, err, usecase.ErrFinanceState)
	fault := usecase.NewRacingFinance(interruptedFinanceStore{RacingFinanceStore: x.repo, failKind: "settlement"})
	expectFinance(t, fault.ReconcileWin5(ctx, x.week, false), errFinanceFault)
	if p5Count(t, x.db, "SELECT COUNT(*) FROM racing_win5_tickets WHERE active=1") != 5 ||
		p5Count(t, x.db, "SELECT COUNT(*) FROM fgb_ledger WHERE kind IN ('weekly_bonus','repayment')") != 0 ||
		p5Count(t, x.db, "SELECT COUNT(*) FROM racing_finance_races WHERE state='Settled'") != 5 {
		t.Fatal("partial rollback")
	}
	expectFinance(t, lost.ReconcileWin5(ctx, x.week, false), errFinanceFault)
	// 再起動後は採用情報がなくても既に成立した契約を復旧できる。
	store := NewRacingFinanceRepository(x.db)
	store.clock = x.clock.now
	restart := usecase.NewRacingFinance(store)
	mustFinance(t, restart.ReconcileWin5(ctx, x.week, false))
	mustFinance(t, restart.Leave(ctx, "102", x.token()))
	mustFinance(t, restart.WeeklySettlement(ctx, x.week))
	if v := x.view("101"); !v.Final || v.Ticket.Status != usecase.TicketWon || v.Ticket.Payout != o.Gross {
		t.Fatal("win", v)
	}
	if v := x.view("102"); v.Ticket.Status != usecase.TicketLost || v.Ticket.Payout != 0 {
		t.Fatal("loss", v)
	}
	result, err := x.read.Weekly(ctx, "101")
	mustFinance(t, err)
	if result.OwnBonus == nil || result.OwnBonus.Amount != 1500 || result.OwnFinance.Bets != 5 || result.OwnFinance.Races != 4 ||
		result.OwnFinance.Stake != 140 || result.OwnBonus.Profit != result.OwnFinance.Payout-140 {
		t.Fatal("wrong event unit", result)
	}
	a, err := x.f.Account(ctx, "101")
	mustFinance(t, err)
	if a.Balance.Debt != 0 || a.Balance.Held != 0 || a.Role.Desired {
		t.Fatal(a)
	}
	ranks, err := x.read.FGRanking(ctx, true)
	mustFinance(t, err)
	if len(ranks) != 1 || ranks[0].Tickets != 5 || ranks[0].User != "101" {
		t.Fatal(ranks)
	}
	week, err := x.read.WeeklyFor(ctx, x.week)
	mustFinance(t, err)
	if week.PublicFinance == nil || week.PublicFinance.Bets != 9 || week.PublicFinance.Races != 4 {
		t.Fatal(week.PublicFinance)
	}
	report, err := x.f.Audit(ctx)
	mustFinance(t, err)
	if report.OpenTickets != 0 {
		t.Fatal(report)
	}
	if p5Count(t, x.db, "SELECT COUNT(*) FROM fgb_ledger WHERE reference_id='win5:1' AND kind='payout'") != 1 {
		t.Fatal("duplicate payout")
	}
	// 確定後の結果改変は黙って再計算しない。
	_, err = x.db.ExecContext(ctx, "UPDATE racing_win5_legs SET winner_id=999 WHERE ordinal=1")
	mustFinance(t, err)
	expectFinance(t, x.f.ReconcileWin5(ctx, x.week, false), usecase.ErrFinanceInvariant)
}

func TestWin5MariaDBTrading(t *testing.T) {
	x := newWin5Test(t, "TRADE", 10, 3, false, false)
	ctx := x.ctx
	line := x.line()
	o := x.order("101", line, 100)
	for _, mutate := range []func(*usecase.Win5Order){
		func(v *usecase.Win5Order) { v.GuildID = "8" }, func(v *usecase.Win5Order) { v.PriceVersion = "old" },
		func(v *usecase.Win5Order) { v.Line[2].RaceID = v.Line[0].RaceID }, func(v *usecase.Win5Order) { v.OddsTenths++ },
		func(v *usecase.Win5Order) { v.Gross++ }, func(v *usecase.Win5Order) { v.Stake = 110 },
		func(v *usecase.Win5Order) { v.ExpiresUS = 1 },
	} {
		bad := o
		mutate(&bad)
		if _, err := x.f.WriteWin5(ctx, bad, x.token()); !errors.Is(err, usecase.ErrFinanceConflict) && !errors.Is(err, usecase.ErrInvalidBet) {
			t.Fatal(err)
		}
	}
	done := make(chan error, 2)
	buy := func(o usecase.Win5Order, id string) { _, err := x.f.WriteWin5(ctx, o, id); done <- err }
	go buy(o, x.token())
	go buy(o, x.token())
	a, b := <-done, <-done
	if b == nil {
		a, b = b, a
	}
	mustFinance(t, a)
	expectFinance(t, b, usecase.ErrFinanceConflict)
	old := x.order("101", line, 0)
	change := x.order("101", line, 50)
	x.write(change)
	_, err := x.f.WriteWin5(ctx, old, x.token())
	expectFinance(t, err, usecase.ErrFinanceConflict)
	// 通常券合計300とWIN5は別枠、ただし共通 available が350を超えない。
	mustFinance(t, x.f.Correct(ctx, usecase.FinanceCorrection{User: "101", Actor: "902", Request: x.token(), Reason: "isolated fixture", Available: -650}))
	ordinary := usecase.FinanceBet{User: "101", RaceID: x.id(0), Interaction: x.token(), HorseID: line[0].HorseID, Stake: 300}
	go buy(x.order("101", line, 100), x.token())
	go func() { _, err := x.f.Purchase(ctx, ordinary); done <- err }()
	a, b = <-done, <-done
	if b == nil {
		a, b = b, a
	}
	mustFinance(t, a)
	expectFinance(t, b, usecase.ErrInsufficientFunds)
	report, err := x.f.Audit(ctx)
	mustFinance(t, err)
	if report.OpenTickets < 1 || report.OpenTickets > 2 {
		t.Fatal(report)
	}
	prepared := x.order("102", line, 100)
	approval := x.repo.win5Approval
	x.repo.win5Approval = nil
	if v := x.view("101"); v.CanBuy || !v.Paused || !v.CanCancel {
		t.Fatal("unauthorized change", v)
	}
	_, err = x.f.WriteWin5(ctx, prepared, x.token())
	expectFinance(t, err, usecase.ErrFinanceState)
	x.repo.win5Approval = approval
	mustFinance(t, x.repo.SetRacingSuspended(ctx, true, x.admin()))
	_, err = x.f.WriteWin5(ctx, prepared, x.token())
	expectFinance(t, err, usecase.ErrFinanceState)
	x.write(x.order("101", line, 0))
	mustFinance(t, x.repo.SetRacingSuspended(ctx, false, x.admin()))
	x.write(x.order("102", line, 100))
	at := x.view("102").Cutoff
	x.clock.set(at.Add(-time.Microsecond))
	cancel := x.order("102", line, 0)
	x.write(x.order("103", line, 10))
	// 排他取得を待っている間に締切になると、取得後のDB時刻が優先される。
	acquired, release := make(chan struct{}), make(chan struct{})
	go func() {
		done <- x.repo.Transact(ctx, func(usecase.RacingFinanceTx) error { close(acquired); <-release; return nil })
	}()
	<-acquired
	start := time.Now()
	go buy(cancel, x.token())
	time.Sleep(25 * time.Millisecond)
	x.clock.set(at)
	close(release)
	a, b = <-done, <-done
	if b == nil {
		a, b = b, a
	}
	mustFinance(t, a)
	expectFinance(t, b, usecase.ErrBettingClosed)
	t.Logf("cutoff competitor incl. 25ms blocker: %s", time.Since(start))
	_, err = x.f.Audit(ctx)
	mustFinance(t, err)
}

func TestWin5MariaDBRefund(t *testing.T) {
	x := newWin5Test(t, "REFUND", 10, 2, false, false)
	ctx := x.ctx
	line := x.line()
	for i := 1; i <= 2; i++ {
		line[0].HorseID = x.view("101").Legs[0].Entries[i-1].HorseID
		x.write(x.order(strconv.Itoa(100+i), line, 50))
	}
	x.run(0, false)
	mustFinance(t, x.f.ReconcileWin5(ctx, x.week, false))
	_, err := x.f.CancelRace(ctx, x.id(1), "fixture")
	mustFinance(t, err)
	mustFinance(t, x.f.ReconcileWin5(ctx, x.week, false))
	if p5Count(t, x.db, "SELECT COUNT(*) FROM racing_win5_tickets WHERE active=1") != 2 {
		t.Fatal("ordinary refund pending")
	}
	_, err = x.f.SettleRace(ctx, x.id(1))
	mustFinance(t, err)
	mustFinance(t, x.f.ReconcileWin5(ctx, x.week, false))
	for i := 1; i <= 2; i++ {
		v := x.view(strconv.Itoa(100 + i))
		if !v.Final || v.Ticket.Status != usecase.TicketRefunded || v.Ticket.Payout != 50 {
			t.Fatal(v)
		}
	}
	for i := 2; i < 5; i++ {
		x.run(i, false)
	}
	mustFinance(t, x.f.WeeklySettlement(ctx, x.week))
	_, err = x.f.Audit(ctx)
	mustFinance(t, err)
	r, err := x.read.WeeklyFor(ctx, x.week)
	mustFinance(t, err)
	if r.Completed != 4 || r.Cancelled != 1 {
		t.Fatal(r)
	}
}

func TestWin5MariaDBShort(t *testing.T) {
	x := newWin5Test(t, "SHORT", 11, 1, false, false)
	mustFinance(t, x.f.ReconcileWin5(x.ctx, x.week, true))
	_, err := x.read.Win5(x.ctx, "901", "101", "")
	expectFinance(t, err, usecase.ErrFinanceMissing)
}

func TestWin5MariaDBLoad(t *testing.T) {
	x := newWin5Test(t, "LOAD", 10, 100, true, false)
	ctx := x.ctx
	line := x.line()
	for i := 101; i <= 200; i++ {
		x.write(x.order(strconv.Itoa(i), line, 100))
	}
	for i := range line {
		x.run(i, false)
	}
	start := time.Now()
	mustFinance(t, x.f.ReconcileWin5(ctx, x.week, false))
	t.Logf("100 WIN5 tickets settlement %s", time.Since(start))
	start = time.Now()
	_, err := usecase.NewRacingOperations(x.repo, x.f).Reconcile(ctx, true)
	mustFinance(t, err)
	t.Logf("weekly bonus, repayments, roles and successor reconcile %s", time.Since(start))
	if p5Count(t, x.db, "SELECT COUNT(*) FROM fgb_receipts WHERE operation_key=CONCAT('weekly:',?)", x.week) == 0 {
		t.Fatal("weekly blocked")
	}
	audit, err := x.f.Audit(ctx)
	mustFinance(t, err)
	if audit.OpenTickets != 0 {
		t.Fatal(audit)
	}
}

func TestWin5MariaDBAutoWithoutBonus(t *testing.T) {
	x := newWin5Test(t, "AUTO", 10, 3, false, false)
	ctx := x.ctx
	line := x.line()
	x.write(x.order("102", line, 100))
	for i := range line {
		x.run(i, false)
	}
	expectFinance(t, x.f.WeeklySettlement(ctx, x.week), usecase.ErrFinanceState)
	expectFinance(t, x.f.Leave(ctx, "103", x.token()), usecase.ErrFinanceState)
	if p5Count(t, x.db, "SELECT COUNT(*) FROM fgb_receipts WHERE operation_key LIKE 'weekly:%'") != 0 {
		t.Fatal("premature weekly receipt")
	}
	// 回収時は既存の採用登録も報奨planも不要。
	x.repo.win5Approval = nil
	_, err := usecase.NewRacingOperations(x.repo, x.f).Reconcile(ctx, true)
	mustFinance(t, err)
	if !x.view("102").Final || p5Count(t, x.db, "SELECT COUNT(*) FROM fgb_receipts WHERE operation_key=CONCAT('weekly:',?)", x.week) != 1 {
		t.Fatal("waiting for disabled bonus")
	}
	mustFinance(t, x.f.WeeklySettlement(ctx, x.week))
}

func TestWin5MariaDBLedgerGuard(t *testing.T) {
	x := newWin5Test(t, "GUARD", 10, 2, true, false)
	ctx := x.ctx
	line := x.line()
	x.write(x.order("102", line, 100))
	for i := range line {
		x.run(i, false)
	}
	mustFinance(t, x.f.ReconcileWin5(ctx, x.week, false))
	_, err := x.db.ExecContext(ctx, "UPDATE fgb_ledger SET reason='damaged' WHERE reference_id='win5:1' AND kind='reserve'")
	mustFinance(t, err)
	expectFinance(t, x.f.WeeklySettlement(ctx, x.week), usecase.ErrFinanceInvariant)
	if p5Count(t, x.db, "SELECT COUNT(*) FROM fgb_receipts WHERE operation_key LIKE 'weekly:%'") != 0 ||
		p5Count(t, x.db, "SELECT COUNT(*) FROM fgb_ledger WHERE kind IN ('weekly_bonus','repayment')") != 0 ||
		p5Count(t, x.db, "SELECT COUNT(*) FROM racing_operations WHERE fault_reason<>''") != 1 {
		t.Fatal("corruption did not stop before weekly")
	}
}

func TestWin5MariaDBReceiptGuard(t *testing.T) {
	x := newWin5Test(t, "BIND", 1, 2, false, false)
	ctx := x.ctx
	line := x.line()
	v := x.write(x.order("102", line, 100))
	if p5Count(t, x.db, "SELECT COUNT(*) FROM racing_finance_races WHERE slot>=10") != 0 {
		t.Fatal("created future finance rows")
	}
	_, err := x.f.Audit(ctx)
	mustFinance(t, err)
	_, err = x.db.ExecContext(ctx, "UPDATE fgb_receipts SET response=JSON_SET(response,'$.Line[0].HorseID',91234) WHERE operation_key=CONCAT('interaction:',?)", v.PurchaseID)
	mustFinance(t, err)
	_, err = x.f.Audit(ctx)
	expectFinance(t, err, usecase.ErrFinanceInvariant)
}
