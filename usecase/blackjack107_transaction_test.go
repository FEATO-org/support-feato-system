package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/bwmarrin/discordgo"
)

// ロック、台帳、receipt、commitは実アダプタ。暦と受付状態をテスト用に固定する。
type bj107Store struct {
	RacingFinanceStore
	at     time.Time
	paused bool
}
type bj107Tx struct {
	RacingFinanceTx
	at     time.Time
	paused bool
}

func (s *bj107Store) Transact(ctx context.Context, work func(RacingFinanceTx) error) error {
	return s.RacingFinanceStore.Transact(ctx, func(tx RacingFinanceTx) error {
		if tx.Now().IsZero() {
			return bj107Invalid
		}
		return work(bj107Tx{tx, s.at, s.paused})
	})
}

func (tx bj107Tx) Now() time.Time { return tx.at }
func (tx bj107Tx) RacingPermission() (RacingPermission, error) {
	if tx.paused {
		return RacingPermission{Mode: RacingSuspended}, nil
	}
	return RacingPermission{Mode: RacingActive}, nil
}

func bj107Parallel(fns ...func() error) []error {
	var wg sync.WaitGroup
	gate := make(chan struct{})
	out := make([]error, len(fns))
	for i, fn := range fns {
		wg.Go(func() { <-gate; out[i] = fn() })
	}
	close(gate)
	wg.Wait()
	return out
}

// ExerciseBlackjack107 は外部テストパッケージから隔離ストアを注入するためだけの入口。
func ExerciseBlackjack107(t *testing.T, real RacingFinanceStore, s racing.Schedule) {
	ctx := t.Context()
	store := &bj107Store{real, s.Week.Add(time.Hour), false}
	service := NewRacingFinanceWithSeedSource(store, true, func() (int64, error) { return 107, nil })
	for j, user := range []string{"1071", "1072"} {
		bj107Check(t, service.Join(ctx, user, fmt.Sprint(200+j), FGBConsentVersion))
		bj107Check(t, service.Correct(ctx, FinanceCorrection{User: user, Actor: "700", Request: fmt.Sprint(210 + j), Reason: "synthetic opening deficit", Available: -900}))
	}
	week := s.Week.Format(financeDate)
	first := FinanceRaceID(week, 1)
	race, err := service.Open(ctx, first)
	bj107Check(t, err)
	purchase := func(user, id string, stake int64) func() error {
		return func() error {
			_, err := service.Purchase(ctx, FinanceBet{User: user, Interaction: id, RaceID: first, HorseID: race.Entries[0].HorseID, Stake: stake})
			return err
		}
	}
	call := func(q bj107Request, cards []byte) func() error {
		return func() error { _, err := bj107Apply(ctx, store, q, cards, false); return err }
	}
	check := func(user string, b fgb.Balances) FinanceAccount {
		t.Helper()
		a, err := service.Account(ctx, user)
		bj107Check(t, err)
		if a.Balance != b {
			t.Fatalf("balance %+v want %+v", a.Balance, b)
		}
		return a
	}
	// 競馬60＋手札40は両方成立する。総額100がラウンドごとの根拠と合致。
	open := bj107Request{"1071", "300", "open", 0, 40}
	for _, err := range bj107Parallel(purchase("1071", "301", 60), call(open, []byte{10, 10, 6, 7, 5})) {
		bj107Check(t, err)
	}
	purchased := check("1071", fgb.Balances{Held: 100}).LastPurchase
	bj107Check(t, store.Transact(ctx, func(tx RacingFinanceTx) error {
		report, err := tx.Audit()
		if err != nil {
			return err
		}
		tickets, err := tx.CurrentTickets(first, "1071")
		if err != nil {
			return err
		}
		saved, err := tx.Receipt("lab107:1071:1")
		if err != nil {
			return err
		}
		var record bj107State
		if err = json.Unmarshal(saved.Response, &record); err != nil {
			return err
		}
		// 必須の移行ゲート。現行の競馬専用二経路はこの正当な合算拘束を拒否する。
		if len(tickets) != 1 || record.Held != 40 || tickets[0].Stake+record.Held != 100 || report.BalanceMismatches != 0 ||
			report.HeldMismatches != 1 || !errors.Is(tx.ValidateSettlementLedger(first), ErrFinanceInvariant) {
			return fmt.Errorf("revisit adoption gate: %+v", report)
		}
		return nil
	}))
	// 異なるゲームで80ずつは片方だけ。分岐に関係なく元本を戻す。
	q := bj107Request{"1072", "302", "open", 0, 80}
	errs := bj107Parallel(purchase("1072", "303", 80), call(q, []byte{10, 10, 8, 8}))
	check("1072", fgb.Balances{Available: 20, Held: 80})
	rev2 := 0
	switch {
	case errs[0] == nil && errors.Is(errs[1], ErrInsufficientFunds):
		_, err = service.CancelTicket(ctx, first, "1072", "304")
		bj107Check(t, err)
	case errs[1] == nil && errors.Is(errs[0], ErrInsufficientFunds):
		bj107Check(t, call(bj107Request{"1072", "305", "stand", 1, 0}, nil)())
		rev2 = 2
	default:
		t.Fatal(errs)
	}
	check("1072", fgb.Balances{Available: 100})

	// 再起動後に期限ちょうどで自動Stand。commit直前に全変更を破棄し、
	// 再試行は元の16対17を使う。追加の5を引き直して勝ちにはできない。
	store = &bj107Store{real, store.at.Add(time.Minute), true}
	service = NewRacingFinance(store)
	expire := bj107Request{"1071", "306", "expire", 1, 0}
	_, err = bj107Apply(ctx, store, expire, nil, true)
	if !errors.Is(err, bj107Interrupted) {
		t.Fatal(err)
	}
	check("1071", fgb.Balances{Held: 100})
	for _, err := range bj107Parallel(call(expire, nil), call(expire, nil)) {
		bj107Check(t, err)
	}
	check("1071", fgb.Balances{Held: 60})
	if err := call(bj107Request{"1071", "307", "open", 2, 0}, []byte{9, 10, 10, 10})(); !errors.Is(err, ErrFinanceState) {
		t.Fatal("accepted while stopped", err)
	}
	store.paused = false
	if _, err = service.Audit(ctx); err != nil {
		t.Fatal(err)
	}
	cancel := func(slot int) {
		t.Helper()
		store.at = s.Races[slot-1].Start
		id := FinanceRaceID(week, slot)
		_, err := service.CancelRace(ctx, id, "synthetic cancellation")
		bj107Check(t, err)
		_, err = service.SettleRace(ctx, id)
		bj107Check(t, err)
	}
	cancel(1)
	cancel(2)
	check("1071", fgb.Balances{Available: 60})

	// 無料二勝。結果編集だけが落ちた場合のリトライと古い操作を区別する。
	win := []byte{10, 9, 10, 9}
	for n := range 2 {
		start := bj107Request{"1071", fmt.Sprint(310 + 2*n), "open", 2 + n*2, 0}
		bj107Check(t, call(start, win)())
		stop := bj107Request{"1071", fmt.Sprint(311 + 2*n), "stand", 3 + n*2, 0}
		msg := discordgo.Interaction{GuildID: "107", ID: stop.ID, Member: &discordgo.Member{User: &discordgo.User{ID: stop.Owner}}}
		d := bj107FakeDiscord{editFails: true}
		run := func() (bj107State, error) { return bj107Apply(ctx, store, stop, nil, false) }
		if !errors.Is(d.handle(msg, stop, run), bj107Interrupted) {
			t.Fatal("edit failure not observed")
		}
		state, err := run()
		bj107Check(t, err)
		if state.Book.pending() != int64((n+1)*5) || state.Book.Profit != -40+state.Book.pending() {
			t.Fatal(state.Book)
		}
	}
	if err := call(bj107Request{"1071", "314", "open", 0, 0}, win)(); !errors.Is(err, ErrFinanceConflict) {
		t.Fatal("stale button", err)
	}
	store.at = s.Week.AddDate(0, 0, 1).Add(time.Hour)
	// 日次は午前0時の保有60を使う。異なる要求IDの二重請求は一方だけを受理。
	claim1 := bj107Request{"1071", "320", "claim", 6, 0}
	claim2 := bj107Request{"1071", "321", "claim", 6, 0}
	_, err = bj107Apply(ctx, store, claim1, nil, true)
	if !errors.Is(err, bj107Interrupted) {
		t.Fatal("partial claim", err)
	}
	check("1071", fgb.Balances{Available: 60})
	errs = bj107Parallel(call(claim1, nil), call(claim2, nil), func() error { return service.DailyLoans(ctx, store.at.Format(financeDate)) })
	bj107Check(t, errs[2])
	if errs[0] != nil {
		claim1 = claim2
		errs[0], errs[1] = errs[1], errs[0]
	}
	if errs[0] != nil || !errors.Is(errs[1], ErrFinanceConflict) {
		t.Fatal(errs)
	}
	receipt, err := bj107Apply(ctx, store, claim1, nil, false)
	bj107Check(t, err)
	if receipt.Claimed != 10 || receipt.Book.Profit != -30 || receipt.Book.pending() != 0 {
		t.Fatal(receipt)
	}
	claim1.Action = "open"
	if err := call(claim1, win)(); !errors.Is(err, ErrFinanceConflict) {
		t.Fatal("fingerprint conflict", err)
	}
	check("1071", fgb.Balances{Available: 110, Debt: 40})

	for slot := 3; slot <= 13; slot++ {
		cancel(slot)
	}
	store.at = s.Races[13].Start.Add(-30 * time.Second)
	bj107Check(t, call(bj107Request{"1071", "330", "open", 7, 10}, win)())
	cancel(14)
	stand := bj107Request{"1071", "331", "stand", 8, 0}
	errs = bj107Parallel(call(stand, nil), func() error { return service.WeeklySettlement(ctx, week) })
	bj107Check(t, errs[1])
	if errs[0] != nil && !errors.Is(errs[0], ErrFinanceState) {
		t.Fatal(errs)
	}
	bj107Check(t, call(stand, nil)())
	a := check("1071", fgb.Balances{Available: 80})
	if a.Role.Desired || !a.LastPurchase.Equal(purchased) || a.LastSettlementWeek != week {
		t.Fatal("changed racing activity or role")
	}

	// 週境界の直前に開始し、離脱済みでも拘束を取り消さずに精算。
	next := s.Week.AddDate(0, 0, 7)
	store.at = next.Add(-time.Microsecond)
	bj107Check(t, call(bj107Request{"1071", "340", "open", 9, 10}, win)())
	bj107Check(t, service.Leave(ctx, "1071", "341"))
	store.at = next.Add(time.Minute)
	finished, err := bj107Apply(ctx, store, bj107Request{"1071", "342", "expire", 10, 0}, nil, false)
	bj107Check(t, err)
	if finished.Book.Profit != 10 || finished.Book.Week != next.Unix() {
		t.Fatal(finished.Book)
	}
	if check("1071", fgb.Balances{Available: 90}).Joined {
		t.Fatal("unintended rejoin")
	}
	// 28日ちょうどの休眠口座は、この検証案では無料開始でも復帰しない。
	store.at = s.Week.Add(28*24*time.Hour + time.Hour)
	if err := call(bj107Request{"1072", "350", "open", rev2, 0}, win)(); !errors.Is(err, bj107Invalid) {
		t.Fatal("dormant activity", err)
	}
	if check("1072", fgb.Balances{Available: 100}).Active(store.at) {
		t.Fatal("dormancy reset")
	}
	audit, err := service.Audit(ctx)
	bj107Check(t, err)
	t.Logf("after all fixture settlements: %+v", audit)
}
