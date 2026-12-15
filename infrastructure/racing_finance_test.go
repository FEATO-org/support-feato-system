package infrastructure

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

func mustFinance(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func expectFinance(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
}

var errFinanceFault = errors.New("injected finance failure")

type interruptedFinanceStore struct {
	usecase.RacingFinanceStore
	failKind string
}

func (s interruptedFinanceStore) Transact(ctx context.Context, operation func(usecase.RacingFinanceTx) error) error {
	return s.RacingFinanceStore.Transact(ctx, func(tx usecase.RacingFinanceTx) error {
		return operation(&interruptedFinanceTx{RacingFinanceTx: tx, kind: s.failKind})
	})
}

type interruptedFinanceTx struct {
	usecase.RacingFinanceTx
	kind        string
	settlements int
}

func (t *interruptedFinanceTx) AppendLedger(l usecase.FinanceLedgerEntry) error {
	if l.Kind == t.kind {
		return errFinanceFault
	}
	if t.kind == "settlement" && (l.Kind == "payout" || l.Kind == "loss") {
		t.settlements++
		if t.settlements == 2 {
			return errFinanceFault
		}
	}
	return t.RacingFinanceTx.AppendLedger(l)
}

func TestRacingFinanceMariaDB(t *testing.T) {
	dsn := os.Getenv("SFS_RACING_FINANCE_TEST_DSN")
	if dsn == "" {
		t.Skip("set SFS_RACING_FINANCE_TEST_DSN to an empty, disposable schema")
	}
	ctx := t.Context()
	db, err := sql.Open("mysql", dsn)
	mustFinance(t, err)
	defer db.Close()
	db.SetMaxOpenConns(12)
	repo := NewRacingRepository(db)
	store := NewRacingFinanceRepository(db)
	store.fixtureUnmanaged = true
	master, err := racing.GenerateMasterVersion(7301, racing.V9MasterVersion)
	mustFinance(t, err)
	mustFinance(t, repo.Initialize(ctx, master))
	week := racing.WeekStart(time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC))
	schedule, err := racing.GenerateScheduleVersion(ctx, master, week, 100, nil, racing.OptimizedScheduleVersion, nil)
	mustFinance(t, err)
	mustFinance(t, repo.Confirm(ctx, schedule, time.Time{}))
	nextSchedule, err := racing.GenerateScheduleVersion(ctx, master, week.AddDate(0, 0, 7), 101, []racing.Schedule{schedule}, racing.V9ScheduleVersion, nil)
	mustFinance(t, err)
	mustFinance(t, repo.Confirm(ctx, nextSchedule, week))

	// Exercise the real UTC clock independently of the synthetic race times.
	mustFinance(t, store.Transact(ctx, func(tx usecase.RacingFinanceTx) error {
		if tx.Now().Location() != time.UTC || time.Since(tx.Now()).Abs() > 2*time.Minute {
			t.Fatalf("unexpected database clock %s", tx.Now())
		}
		return nil
	}))
	var now atomic.Int64
	setTime := func(at time.Time) { now.Store(at.UnixMicro()) }
	store.clock = func(context.Context, *sql.Tx) (time.Time, error) { return time.UnixMicro(now.Load()).UTC(), nil }
	service := usecase.NewRacingFinance(store)
	verifyAudit := func(wantOpen int64) usecase.FinanceAudit {
		t.Helper()
		a, err := service.Audit(ctx)
		mustFinance(t, err)
		if a.BalanceMismatches != 0 || a.HeldMismatches != 0 || a.SettlementMismatches != 0 || a.OpenTickets != wantOpen {
			t.Fatalf("unexpected ledger audit %+v", a)
		}
		return a
	}
	auditAccount := func(user string, want fgb.Balances) usecase.FinanceAccount {
		t.Helper()
		a, err := service.Account(ctx, user)
		mustFinance(t, err)
		if a.Balance != want {
			t.Fatalf("balance %+v, want %+v", a.Balance, want)
		}
		return a
	}

	weekID := week.Format("2006-01-02")
	firstRace := usecase.FinanceRaceID(weekID, 1)
	secondRace := usecase.FinanceRaceID(weekID, 2)
	setTime(week.AddDate(0, 0, -29))
	mustFinance(t, service.Join(ctx, "310", "802", usecase.FGBConsentVersion))
	mustFinance(t, service.Correct(ctx, usecase.FinanceCorrection{User: "310", Actor: "777", Request: "803", Reason: "test dormant account", Available: -950, Debt: 120}))
	setTime(week.Add(-time.Hour))
	mustFinance(t, service.Join(ctx, "112", "804", usecase.FGBConsentVersion))
	mustFinance(t, service.Correct(ctx, usecase.FinanceCorrection{User: "112", Actor: "777", Request: "805", Reason: "test weekly role", Available: -990, Debt: 300}))
	_, err = service.Open(ctx, secondRace)
	expectFinance(t, err, usecase.ErrFinanceState)
	expectFinance(t, service.Join(ctx, "111", "901", ""), usecase.ErrParticipation)
	for range 2 {
		mustFinance(t, service.Join(ctx, "111", "901", usecase.FGBConsentVersion))
	}
	auditAccount("111", fgb.Balances{Available: 1000})
	for i := range 10 {
		user := strconv.Itoa(200 + i)
		mustFinance(t, service.Join(ctx, user, strconv.Itoa(9000+i), usecase.FGBConsentVersion))
	}
	open, err := service.Open(ctx, firstRace)
	mustFinance(t, err)
	replayed, err := service.Open(ctx, firstRace)
	mustFinance(t, err)
	if !reflect.DeepEqual(open, replayed) || len(open.Entries) < 4 {
		t.Fatal("odds snapshot changed on replay")
	}
	public, err := json.Marshal(open)
	mustFinance(t, err)
	for _, forbidden := range [][]byte{[]byte("Seed"), []byte("Rating"), []byte("Probability"), []byte("Abilities"), []byte("PreviousStart")} {
		if bytes.Contains(public, forbidden) {
			t.Fatalf("public race exposed %q", forbidden)
		}
	}
	firstHorse, nextHorse := open.Entries[0].HorseID, open.Entries[1].HorseID
	bet := usecase.FinanceBet{User: "111", RaceID: firstRace, Interaction: "1001", HorseID: firstHorse, Stake: 100}
	_, err = service.Purchase(ctx, usecase.FinanceBet{User: "1234", RaceID: firstRace, Interaction: "1000", HorseID: firstHorse, Stake: 100})
	expectFinance(t, err, usecase.ErrParticipation)
	invalid := bet
	invalid.HorseID = 1000
	_, err = service.Purchase(ctx, invalid)
	expectFinance(t, err, usecase.ErrInvalidBet)
	first, err := service.Purchase(ctx, bet)
	mustFinance(t, err)
	if first.Replay || first.Ticket.OddsTenths != open.Entries[0].OddsTenths {
		t.Fatal("missing fixed odds")
	}
	again, err := service.Purchase(ctx, bet)
	mustFinance(t, err)
	if !again.Replay || !reflect.DeepEqual(again.Ticket, first.Ticket) {
		t.Fatal("idempotency receipt changed")
	}
	conflicting := bet
	conflicting.Stake = 20
	_, err = service.Purchase(ctx, conflicting)
	expectFinance(t, err, usecase.ErrFinanceConflict)
	mustFinance(t, service.Correct(ctx, usecase.FinanceCorrection{User: "111", Actor: "777", Request: "1002", Reason: "test reconciliation", Available: -870}))
	change := usecase.FinanceBet{User: "111", RaceID: firstRace, Interaction: "1003", HorseID: nextHorse, Stake: 140}
	_, err = service.Change(ctx, change)
	expectFinance(t, err, usecase.ErrInsufficientFunds)
	auditAccount("111", fgb.Balances{Available: 30, Held: 100})
	change.Stake = 120
	broken := usecase.NewRacingFinance(interruptedFinanceStore{store, "reserve"})
	_, err = broken.Change(ctx, change)
	expectFinance(t, err, errFinanceFault)
	auditAccount("111", fgb.Balances{Available: 30, Held: 100})
	changed, err := service.Change(ctx, change)
	mustFinance(t, err)
	if changed.Ticket.ID == first.Ticket.ID || changed.Ticket.HorseID != nextHorse {
		t.Fatal("successful change did not replace ticket")
	}
	_, err = service.CancelTicket(ctx, firstRace, "111", "1004")
	mustFinance(t, err)
	auditAccount("111", fgb.Balances{Available: 130})

	// Competing purchases for one user produce only one active ticket.
	results := make(chan error, 2)
	for i := range 2 {
		go func(i int) {
			_, err := service.Purchase(ctx, usecase.FinanceBet{User: "208", RaceID: firstRace,
				Interaction: strconv.Itoa(1010 + i), HorseID: firstHorse, Stake: 50})
			results <- err
		}(i)
	}
	conflictCount := 0
	for range 2 {
		if err := <-results; errors.Is(err, usecase.ErrFinanceConflict) {
			conflictCount++
		} else {
			mustFinance(t, err)
		}
	}
	if conflictCount != 1 {
		t.Fatal("expected exactly one competing request to win")
	}

	for i, e := range open.Entries {
		_, err := service.Purchase(ctx, usecase.FinanceBet{User: strconv.Itoa(200 + i), RaceID: firstRace,
			Interaction: strconv.Itoa(1100 + i), HorseID: e.HorseID, Stake: 20})
		mustFinance(t, err)
	}
	verifyAudit(int64(len(open.Entries) + 1))
	lock, unlock := make(chan struct{}), make(chan struct{})
	locked := make(chan error, 1)
	go func() {
		locked <- store.Transact(ctx, func(usecase.RacingFinanceTx) error {
			close(lock)
			<-unlock
			return nil
		})
	}()
	select {
	case <-lock:
	case err := <-locked:
		t.Fatal(err)
	}
	cutoff := open.Cutoff
	setTime(cutoff.Add(-time.Microsecond))
	started := make(chan struct{})
	go func() {
		close(started)
		_, err := service.Purchase(ctx, usecase.FinanceBet{User: "209", RaceID: firstRace, Interaction: "1190", HorseID: firstHorse, Stake: 20})
		results <- err
	}()
	<-started
	setTime(cutoff)
	close(unlock)
	mustFinance(t, <-locked)
	expectFinance(t, <-results, usecase.ErrBettingClosed)
	_, err = service.CancelTicket(ctx, firstRace, "208", "1191")
	expectFinance(t, err, usecase.ErrBettingClosed)
	_, err = service.Close(ctx, firstRace)
	mustFinance(t, err)
	setTime(open.Scheduled)
	_, err = service.Start(ctx, firstRace)
	mustFinance(t, err)
	result, err := service.ConfirmResult(ctx, firstRace)
	mustFinance(t, err)
	replayResult, err := service.ConfirmResult(ctx, firstRace)
	mustFinance(t, err)
	if result.Result == nil || !reflect.DeepEqual(result, replayResult) {
		t.Fatal("result replay changed")
	}
	_, err = service.Open(ctx, secondRace)
	expectFinance(t, err, usecase.ErrFinanceState)
	broken = usecase.NewRacingFinance(interruptedFinanceStore{store, "settlement"})
	_, err = broken.SettleRace(ctx, firstRace)
	expectFinance(t, err, errFinanceFault)
	verifyAudit(int64(len(open.Entries) + 1))
	for range 2 {
		go func() {
			_, err := service.SettleRace(ctx, firstRace)
			results <- err
		}()
	}
	for range 2 {
		mustFinance(t, <-results)
	}
	verifyAudit(0)
	for i, e := range open.Entries {
		balance := fgb.Balances{Available: 980}
		if e.HorseID == result.Result.Finish[0].HorseID {
			payout, err := fgb.Payout(20, e.OddsTenths)
			mustFinance(t, err)
			balance.Available += payout
		}
		auditAccount(strconv.Itoa(200+i), balance)
	}

	// Middle-of-week cancellation returns face value and requires settlement.
	// Construct a previously frozen v2 market to preserve the legacy 300 F$
	// contract even though production opening cannot create pl-1 markets.
	_, err = service.Open(ctx, secondRace)
	mustFinance(t, err)
	var stored usecase.FinanceRace
	mustFinance(t, store.Transact(ctx, func(tx usecase.RacingFinanceTx) error {
		var err error
		stored, err = tx.Race(secondRace)
		return err
	}))
	mustFinance(t, racing.FreezeStandardOdds(stored.Odds, racing.StandardSales{
		MultiWin: true, Place: true, Quinella: true, Exacta: true,
	}))
	frozen, err := json.Marshal(financeFrozen{stored.MasterVersion, stored.Input, stored.Conditions, stored.Odds})
	mustFinance(t, err)
	_, err = db.ExecContext(ctx, "UPDATE racing_finance_races SET frozen=? WHERE id=?", frozen, secondRace)
	mustFinance(t, err)
	second, err := service.Race(ctx, secondRace)
	mustFinance(t, err)
	_, err = service.Purchase(ctx, usecase.FinanceBet{User: "111", RaceID: secondRace, Interaction: "1200", HorseID: second.Entries[0].HorseID, Stake: 60})
	mustFinance(t, err)
	mustFinance(t, service.Join(ctx, "114", "820", usecase.FGBConsentVersion))
	var mixedBets []usecase.FinanceBet
	for i, kind := range []racing.StandardKind{racing.TicketWin, racing.TicketExacta, racing.TicketQuinella, racing.TicketPlace} {
		for _, price := range second.Standard.Prices {
			if price.Kind != kind {
				continue
			}
			for _, rule := range second.Standard.Rules {
				if rule.Kind == kind {
					mixedBets = append(mixedBets, usecase.FinanceBet{User: "114", RaceID: secondRace, Interaction: strconv.Itoa(821 + i),
						Kind: kind, Selection: price.Selection, Stake: 10, ExpectedOddsTenths: price.Tenths,
						ExpectedOddsVersion: rule.ModelVersion, ExpectedRuleVersion: rule.Version})
					break
				}
			}
			break
		}
	}
	if len(mixedBets) != 4 {
		t.Fatalf("missing mixed-market quotes: %d", len(mixedBets))
	}
	for _, bet := range mixedBets[:2] {
		go func() {
			_, purchaseErr := service.PurchaseStandard(ctx, bet)
			results <- purchaseErr
		}()
	}
	for range 2 {
		mustFinance(t, <-results)
	}
	mixedBets[2].Stake = 280
	_, err = service.PurchaseStandard(ctx, mixedBets[2])
	mustFinance(t, err)
	_, err = service.PurchaseStandard(ctx, mixedBets[3])
	expectFinance(t, err, usecase.ErrInvalidBet)
	// 移行中の旧同意版でも返還・日次融資・週次返済・離脱を継続する。
	_, err = db.ExecContext(ctx, "UPDATE fgb_accounts SET consent_version='2' WHERE discord_id IN ('111','112','114')")
	mustFinance(t, err)
	_, err = service.CancelRace(ctx, secondRace, "test cancellation")
	mustFinance(t, err)
	_, err = service.CancelRace(ctx, secondRace, "different reason")
	expectFinance(t, err, usecase.ErrFinanceConflict)
	_, err = service.SettleRace(ctx, secondRace)
	mustFinance(t, err)
	settlement, err := usecase.NewRacingRead(NewRacingReadRepository(db)).SettlementForRace(ctx, secondRace)
	mustFinance(t, err)
	var mixedOwner *usecase.RacingSettlementOwner
	for i := range settlement.Owners {
		if settlement.Owners[i].User == "114" {
			mixedOwner = &settlement.Owners[i]
		}
	}
	if mixedOwner == nil || len(mixedOwner.Tickets) != 3 || mixedOwner.Stake != 300 || mixedOwner.Payout != 300 || mixedOwner.Net != 0 {
		t.Fatalf("mixed-ticket refund aggregation: %+v", mixedOwner)
	}
	auditAccount("111", fgb.Balances{Available: 130})

	// Before midnight the deficit is 10. A later withdrawal makes it 60;
	// a same-day retry grants only the deficit that existed at midnight.
	mustFinance(t, service.Correct(ctx, usecase.FinanceCorrection{User: "111", Actor: "777", Request: "1201", Reason: "test opening deficit", Available: -40}))
	mustFinance(t, service.Join(ctx, "113", "810", usecase.FGBConsentVersion))
	mustFinance(t, service.Correct(ctx, usecase.FinanceCorrection{User: "113", Actor: "777", Request: "811", Reason: "test pre-midnight deficit", Available: -950}))
	tuesday := week.AddDate(0, 0, 1)
	setTime(tuesday.Add(time.Hour))
	mustFinance(t, service.Correct(ctx, usecase.FinanceCorrection{User: "111", Actor: "777", Request: "1202", Reason: "test later deficit", Available: -50}))
	mustFinance(t, service.Correct(ctx, usecase.FinanceCorrection{User: "113", Actor: "777", Request: "812", Reason: "test same-day credit", Available: 100}))
	mustFinance(t, service.Leave(ctx, "113", "813"))
	mustFinance(t, service.Join(ctx, "113", "814", usecase.FGBConsentVersion))
	tuesdayID := tuesday.Format("2006-01-02")
	mustFinance(t, service.DailyLoans(ctx, tuesdayID))
	mustFinance(t, service.DailyLoans(ctx, tuesdayID))
	auditAccount("111", fgb.Balances{Available: 50, Debt: 10})
	auditAccount("310", fgb.Balances{Available: 50, Debt: 120})
	auditAccount("113", fgb.Balances{Available: 200, Debt: 50})
	mustFinance(t, service.Leave(ctx, "111", "1203"))
	mustFinance(t, service.Join(ctx, "111", "1204", usecase.FGBConsentVersion))
	auditAccount("111", fgb.Balances{Available: 50, Debt: 10})

	for slot := 3; slot <= 14; slot++ {
		id := usecase.FinanceRaceID(weekID, slot)
		setTime(schedule.Races[slot-1].Start)
		_, err := service.CancelRace(ctx, id, "force cancelled slot in test")
		mustFinance(t, err)
		_, err = service.SettleRace(ctx, id)
		mustFinance(t, err)
	}
	nextID := usecase.FinanceRaceID(nextSchedule.Week.Format("2006-01-02"), 1)
	_, err = service.Open(ctx, nextID)
	expectFinance(t, err, usecase.ErrFinanceState)
	expectFinance(t, service.DailyLoans(ctx, schedule.Races[13].Start.Format("2006-01-02")), usecase.ErrFinanceState)
	setTime(nextSchedule.Week.Add(time.Hour))
	mustFinance(t, service.Leave(ctx, "111", "1205"))
	mustFinance(t, service.WeeklySettlement(ctx, weekID))
	mustFinance(t, service.WeeklySettlement(ctx, weekID))
	auditAccount("111", fgb.Balances{Available: 40})
	dormant := auditAccount("310", fgb.Balances{Available: 50, Debt: 120})
	if dormant.Role.Desired || dormant.LastSettlementWeek != "" {
		t.Fatal("dormant account received weekly status")
	}
	active := auditAccount("112", fgb.Balances{Debt: 290})
	if !active.Role.Desired || active.Role.Granted != 1 || active.Role.Total != 1 || active.Role.Consecutive != 1 {
		t.Fatalf("weekly role state %+v", active.Role)
	}
	mustFinance(t, service.Leave(ctx, "112", "1206"))
	inactive := auditAccount("112", fgb.Balances{Debt: 290})
	if inactive.Role.Desired || inactive.Role.Granted != 1 || inactive.Role.Total != 1 || inactive.Role.Consecutive != 0 {
		t.Fatalf("left account role state %+v", inactive.Role)
	}
	mustFinance(t, service.Join(ctx, "112", "1207", usecase.FGBConsentVersion))
	mustFinance(t, service.Join(ctx, "112", "1207", usecase.FGBConsentVersion))
	auditAccount("112", fgb.Balances{Available: 100, Debt: 390})
	_, err = service.Open(ctx, nextID)
	mustFinance(t, err)
	verifyAudit(0)

	// A journal can still balance after an incorrect ticket reference or
	// amount. Audit must bind reserve and release entries to the ticket too.
	var releaseID int64
	mustFinance(t, db.QueryRowContext(ctx, "SELECT id FROM fgb_ledger WHERE kind='release' ORDER BY id LIMIT 1").Scan(&releaseID))
	_, err = db.ExecContext(ctx, "UPDATE fgb_ledger SET held_delta=held_delta-10 WHERE id=?", releaseID)
	mustFinance(t, err)
	badAudit, err := service.Audit(ctx)
	expectFinance(t, err, usecase.ErrFinanceInvariant)
	if badAudit.SettlementMismatches == 0 {
		t.Fatal("audit accepted a release with the wrong ticket amount")
	}
	_, err = db.ExecContext(ctx, "UPDATE fgb_ledger SET held_delta=held_delta+10 WHERE id=?", releaseID)
	mustFinance(t, err)
	verifyAudit(0)

	got, err := repo.RecentSchedules(ctx)
	mustFinance(t, err)
	assertSame := func(a, b any) {
		t.Helper()
		x, err := json.Marshal(a)
		mustFinance(t, err)
		y, err := json.Marshal(b)
		mustFinance(t, err)
		if !bytes.Equal(x, y) {
			t.Fatal("existing racing snapshot changed")
		}
	}
	if len(got) != 2 {
		t.Fatalf("got %d racing schedules", len(got))
	}
	assertSame(got[0], schedule)
	assertSame(got[1], nextSchedule)
	originalMaster, err := repo.Master(ctx)
	mustFinance(t, err)
	assertSame(originalMaster, master)
}
