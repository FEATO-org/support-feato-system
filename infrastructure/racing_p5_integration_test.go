package infrastructure

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/go-sql-driver/mysql"
)

// Each fixture requires a separate, pre-migrated, empty local schema. The
// tests never create, drop, or reset a schema supplied by the operator.
func p5Database(t *testing.T, variable string) *sql.DB {
	t.Helper()
	dsn := os.Getenv(variable)
	if dsn == "" {
		t.Skipf("set %s to an empty local P5 test schema", variable)
	}
	parsed, err := mysql.ParseDSN(dsn)
	if err != nil || parsed.Net != "tcp" || !strings.HasPrefix(parsed.DBName, "sfs_racing_p5_") {
		t.Fatal("P5 test DSN must point to a local sfs_racing_p5_ schema")
	}
	host, _, err := net.SplitHostPort(parsed.Addr)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("P5 test DSN must use a loopback IP address")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal("invalid P5 test DSN")
	}
	db.SetMaxOpenConns(8)
	t.Cleanup(func() { _ = db.Close() })
	var existing int
	if err := db.QueryRowContext(t.Context(), "SELECT (SELECT COUNT(*) FROM racing_master) + (SELECT COUNT(*) FROM racing_schedules) + (SELECT COUNT(*) FROM racing_finance_races) + (SELECT COUNT(*) FROM racing_tickets) + (SELECT COUNT(*) FROM fgb_accounts) + (SELECT COUNT(*) FROM fgb_ledger) + (SELECT COUNT(*) FROM fgb_receipts) + (SELECT COUNT(*) FROM fgb_ranking_consents) + (SELECT COUNT(*) FROM racing_operations) + (SELECT COUNT(*) FROM racing_delivery_jobs)").Scan(&existing); err != nil {
		t.Fatalf("inspect P5 fixture: %v", err)
	}
	if existing != 0 {
		t.Fatal("P5 test schema must be empty")
	}
	return db
}

type p5Clock struct{ micros atomic.Int64 }

func (c *p5Clock) set(at time.Time) { c.micros.Store(at.UnixMicro()) }

func (c *p5Clock) now(_ context.Context, _ *sql.Tx) (time.Time, error) {
	return time.UnixMicro(c.micros.Load()).UTC(), nil
}

var errP5Injected = errors.New("P5 injected transaction failure")

type p5InterruptedStore struct {
	usecase.RacingFinanceStore
	failOnce atomic.Bool
}

func (s *p5InterruptedStore) Transact(ctx context.Context, operation func(usecase.RacingFinanceTx) error) error {
	return s.RacingFinanceStore.Transact(ctx, func(tx usecase.RacingFinanceTx) error {
		return operation(&p5InterruptedTx{RacingFinanceTx: tx, store: s})
	})
}

type p5InterruptedTx struct {
	usecase.RacingFinanceTx
	store *p5InterruptedStore
}

func (tx *p5InterruptedTx) AppendLedger(entry usecase.FinanceLedgerEntry) error {
	if (entry.Kind == "payout" || entry.Kind == "loss") && tx.store.failOnce.CompareAndSwap(true, false) {
		return errP5Injected
	}
	return tx.RacingFinanceTx.AppendLedger(entry)
}

func p5Count(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var result int
	if err := db.QueryRowContext(t.Context(), query, args...).Scan(&result); err != nil {
		t.Fatal(err)
	}
	return result
}

// Run with four independent pre-migrated schemas. The first three exercise
// normal operation on different V9 masters. The fourth injects a rollback
// after a result is persisted and resumes with a fresh operations instance.
func TestRacingP5MariaDBContinuous(t *testing.T) {
	fixtures := []struct {
		env   string
		seed  int64
		fault bool
	}{
		{"SFS_RACING_P5_TEST_DSN_1", 7301, false},
		{"SFS_RACING_P5_TEST_DSN_2", 7302, false},
		{"SFS_RACING_P5_TEST_DSN_3", 7303, false},
		{"SFS_RACING_P5_TEST_DSN_4", 7301, true},
	}
	var control, interrupted string
	for _, fixture := range fixtures {
		t.Run(fixture.env, func(t *testing.T) {
			snapshot := runP5Continuous(t, p5Database(t, fixture.env), fixture.seed, fixture.fault)
			if fixture.seed == 7301 && fixture.fault {
				interrupted = snapshot
			} else if fixture.seed == 7301 {
				control = snapshot
			}
		})
	}
	if control != "" && interrupted != "" && control != interrupted {
		t.Fatal("the fault and control runs produced different frozen inputs or results")
	}
}

func runP5Continuous(t *testing.T, db *sql.DB, masterSeed int64, injectFault bool) string {
	t.Helper()
	ctx := t.Context()
	clock := &p5Clock{}
	week := racing.WeekStart(time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC))
	clock.set(week.Add(-3*time.Hour + time.Minute))
	master, err := racing.GenerateMasterVersion(masterSeed, racing.V9MasterVersion)
	if err != nil {
		t.Fatal(err)
	}
	repo := NewRacingRepository(db)
	repo.clock = clock.now
	if err := repo.Initialize(ctx, master); err != nil {
		t.Fatal(err)
	}
	initial, err := racing.GenerateScheduleVersion(ctx, master, week, 100, nil, racing.V9ScheduleVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Confirm(ctx, initial, time.Time{}); err != nil {
		t.Fatal(err)
	}
	store1, store2 := NewRacingFinanceRepository(db), NewRacingFinanceRepository(db)
	store1.clock, store2.clock = clock.now, clock.now
	store1.fixtureUnmanaged, store2.fixtureUnmanaged = true, true
	var seedCounter atomic.Int64
	nextSeed := func() (int64, error) { return seedCounter.Add(1), nil }
	finance1 := usecase.NewRacingFinanceWithSeedSource(store1, true, nextSeed)
	finance2 := usecase.NewRacingFinanceWithSeedSource(store2, true, nextSeed)
	ops1 := usecase.NewRacingOperations(store1, finance1)
	ops2 := usecase.NewRacingOperations(store2, finance2)
	if err := ops1.Activate(ctx, week.Format("2006-01-02")); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 7; i++ {
		if err := finance1.Join(ctx, strconv.Itoa(100+i), strconv.Itoa(10000+i), usecase.FGBConsentVersion); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ops1.Reconcile(ctx, true); err != nil {
		t.Fatal(err)
	}

	faultObserved := false
	shortRest := 0
	lastSlot := make(map[int]int)
	for w := 0; w < 8; w++ {
		weekKey := week.AddDate(0, 0, 7*w).Format("2006-01-02")
		var schedule racing.Schedule
		if err := store1.Transact(ctx, func(tx usecase.RacingFinanceTx) error {
			var err error
			schedule, err = tx.Schedule(weekKey)
			return err
		}); err != nil {
			t.Fatalf("week %s: %v", weekKey, err)
		}
		wantVersion := racing.SlotScheduleVersion
		if w == 0 {
			wantVersion = racing.V9ScheduleVersion // Adopt an existing program without changing it.
		}
		if len(schedule.Races) != 14 || schedule.Version != wantVersion {
			t.Fatalf("week %s has wrong program", weekKey)
		}
		for slot, planned := range schedule.Races {
			id := usecase.FinanceRaceID(weekKey, slot+1)
			if planned.Cancelled {
				t.Fatalf("unexpected cancelled normal fixture %s", id)
			}
			if slot%2 == 0 {
				local := planned.Start.In(week.Location())
				clock.set(time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, local.Location()))
				if _, err := ops1.Reconcile(ctx, true); err != nil {
					t.Fatalf("midnight %s: %v", id, err)
				}
			}
			clock.set(planned.Start.Add(-10 * time.Minute))
			if _, err := ops1.Reconcile(ctx, true); err != nil {
				t.Fatalf("open %s: %v", id, err)
			}
			opened, err := finance1.Race(ctx, id)
			if err != nil || opened.State != usecase.BettingOpen || len(opened.Entries) < 4 {
				t.Fatalf("open %s: state=%s err=%v", id, opened.State, err)
			}
			var frozenBefore string
			if err := db.QueryRowContext(ctx, "SELECT frozen FROM racing_finance_races WHERE id=?", id).Scan(&frozenBefore); err != nil {
				t.Fatal(err)
			}
			for user := 0; user < 6; user++ {
				bet := usecase.FinanceBet{User: strconv.Itoa(100 + user), RaceID: id, Interaction: strconv.Itoa(100000 + w*1400 + slot*20 + user), HorseID: opened.Entries[user%len(opened.Entries)].HorseID, Stake: 10}
				if _, err := finance1.Purchase(ctx, bet); err != nil {
					t.Fatalf("purchase %s: %v", id, err)
				}
				if user == 0 {
					bet.Interaction = strconv.Itoa(100000 + w*1400 + slot*20 + 7)
					bet.HorseID = opened.Entries[1].HorseID
					if _, err := finance1.Change(ctx, bet); err != nil {
						t.Fatalf("change %s: %v", id, err)
					}
				}
				if user == 1 {
					if _, err := finance1.CancelTicket(ctx, id, bet.User, strconv.Itoa(100000+w*1400+slot*20+8)); err != nil {
						t.Fatalf("cancel %s: %v", id, err)
					}
				}
			}
			clock.set(planned.Start.Add(-5 * time.Minute))
			late := usecase.FinanceBet{User: "105", RaceID: id, Interaction: strconv.Itoa(100000 + w*1400 + slot*20 + 9), HorseID: opened.Entries[0].HorseID, Stake: 10}
			if _, err := finance1.Change(ctx, late); !errors.Is(err, usecase.ErrBettingClosed) {
				t.Fatalf("cutoff %s accepted: %v", id, err)
			}
			late.User = "106"
			late.Interaction = strconv.Itoa(100000 + w*1400 + slot*20 + 10)
			if _, err := finance1.Purchase(ctx, late); !errors.Is(err, usecase.ErrBettingClosed) {
				t.Fatalf("cutoff purchase %s accepted: %v", id, err)
			}
			if _, err := finance1.CancelTicket(ctx, id, "100", strconv.Itoa(100000+w*1400+slot*20+11)); !errors.Is(err, usecase.ErrBettingClosed) {
				t.Fatalf("cutoff cancellation %s accepted: %v", id, err)
			}
			if _, err := ops1.Reconcile(ctx, true); err != nil {
				t.Fatalf("close %s: %v", id, err)
			}
			clock.set(planned.Start.Add(time.Duration(5-slot/2%4) * time.Second))
			var confirmedResult string
			if injectFault && !faultObserved {
				brokenStore := &p5InterruptedStore{RacingFinanceStore: store1}
				brokenStore.failOnce.Store(true)
				broken := usecase.NewRacingOperations(store1, usecase.NewRacingFinanceWithSeedSource(brokenStore, true, nextSeed))
				if _, err := broken.Reconcile(ctx, true); !errors.Is(err, errP5Injected) {
					t.Fatalf("settlement fault %s: %v", id, err)
				}
				if r, err := finance2.Race(ctx, id); err != nil || r.State != usecase.ResultConfirmed {
					t.Fatalf("result not durable after fault: %s %v", r.State, err)
				}
				if err := db.QueryRowContext(ctx, "SELECT result FROM racing_finance_races WHERE id=?", id).Scan(&confirmedResult); err != nil {
					t.Fatal(err)
				}
				faultObserved = true
			}
			// Two independent repositories race for the same persisted state.
			results := make(chan error, 2)
			for _, operations := range []*usecase.RacingOperations{ops1, ops2} {
				go func(operations *usecase.RacingOperations) { _, err := operations.Reconcile(ctx, true); results <- err }(operations)
			}
			for i := 0; i < 2; i++ {
				if err := <-results; err != nil {
					t.Fatalf("reconcile %s: %v", id, err)
				}
			}
			finished, err := finance1.Race(ctx, id)
			if err != nil || finished.State != usecase.Settled || finished.Result == nil {
				t.Fatalf("finish %s: state=%s err=%v", id, finished.State, err)
			}
			if n := p5Count(t, db, "SELECT COUNT(*) FROM racing_tickets WHERE race_id=? AND active=1", id); n != 0 {
				t.Fatalf("%s has %d held tickets", id, n)
			}
			var frozenAfter, resultAfter string
			if err := db.QueryRowContext(ctx, "SELECT frozen,result FROM racing_finance_races WHERE id=?", id).Scan(&frozenAfter, &resultAfter); err != nil {
				t.Fatal(err)
			}
			if frozenBefore != frozenAfter || confirmedResult != "" && confirmedResult != resultAfter {
				t.Fatalf("%s changed frozen input or recomputed its confirmed result", id)
			}
			if err := store1.Transact(ctx, func(tx usecase.RacingFinanceTx) error {
				stored, err := tx.Race(id)
				if err != nil {
					return err
				}
				for _, condition := range stored.Conditions {
					prior := condition.PreviousStart
					if !prior.IsZero() {
						if stored.ActualStart.In(week.Location()).Format("2006-01-02") == prior.In(week.Location()).Format("2006-01-02") {
							return errors.New("multiple actual starts on a JST day")
						}
						if stored.ActualStart.Sub(prior) < 24*time.Hour {
							shortRest++
						}
					}
					currentSlot := 1 + w*14 + slot
					if previousSlot, ok := lastSlot[condition.HorseID]; ok && currentSlot-previousSlot == 1 {
						return errors.New("horse appeared in adjacent slots")
					}
					lastSlot[condition.HorseID] = currentSlot
				}
				return nil
			}); err != nil {
				t.Fatalf("%s: %v", id, err)
			}
		}
		if n := p5Count(t, db, "SELECT COUNT(*) FROM fgb_receipts WHERE operation_key=?", "weekly:"+weekKey); n != 1 {
			t.Fatalf("week %s has %d receipts", weekKey, n)
		}
	}
	if shortRest == 0 {
		t.Fatal("fixture did not exercise a lawful rest interval below 24 hours")
	}
	if injectFault && !faultObserved {
		t.Fatal("settlement fault did not execute")
	}
	if n := p5Count(t, db, "SELECT COUNT(*) FROM racing_finance_races WHERE state='Settled'"); n != 112 {
		t.Fatalf("got %d settled races, expected 112", n)
	}
	audit, err := finance1.Audit(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if audit.BalanceMismatches != 0 || audit.HeldMismatches != 0 || audit.SettlementMismatches != 0 || audit.OpenTickets != 0 {
		t.Fatalf("ledger audit: %+v", audit)
	}
	t.Logf("master=%d weeks=8 settled=112 accounts=%d entries=%d fault=%v short_rest=%d", masterSeed, audit.Accounts, audit.Entries, injectFault, shortRest)
	rows, err := db.QueryContext(ctx, "SELECT id,frozen,result FROM racing_finance_races WHERE state='Settled' ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	hash := sha256.New()
	for rows.Next() {
		var id, frozen, result string
		if err := rows.Scan(&id, &frozen, &result); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(hash, "%d:%s%d:%s%d:%s", len(id), id, len(frozen), frozen, len(result), result)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}

func TestRacingP5MariaDBCatchup(t *testing.T) {
	db := p5Database(t, "SFS_RACING_P5_CATCHUP_TEST_DSN")
	ctx := t.Context()
	clock := &p5Clock{}
	week := racing.WeekStart(time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC))
	clock.set(week.Add(-3*time.Hour + time.Minute))
	master, err := racing.GenerateMasterVersion(7301, racing.V9MasterVersion)
	if err != nil {
		t.Fatal(err)
	}
	repo := NewRacingRepository(db)
	repo.clock = clock.now
	if err := repo.Initialize(ctx, master); err != nil {
		t.Fatal(err)
	}
	schedule, err := racing.GenerateScheduleVersion(ctx, master, week, 100, nil, racing.V9ScheduleVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Confirm(ctx, schedule, time.Time{}); err != nil {
		t.Fatal(err)
	}
	store := NewRacingFinanceRepository(db)
	store.clock = clock.now
	store.fixtureUnmanaged = true
	finance := usecase.NewRacingFinance(store)
	operations := usecase.NewRacingOperations(store, finance)
	if err := operations.Activate(ctx, week.Format("2006-01-02")); err != nil {
		t.Fatal(err)
	}
	if err := finance.Join(ctx, "100", "10000", usecase.FGBConsentVersion); err != nil {
		t.Fatal(err)
	}
	if err := finance.Join(ctx, "101", "10002", usecase.FGBConsentVersion); err != nil {
		t.Fatal(err)
	}
	if _, err := operations.Reconcile(ctx, true); err != nil {
		t.Fatal(err)
	}
	firstID := usecase.FinanceRaceID(week.Format("2006-01-02"), 1)
	first, err := finance.Race(ctx, firstID)
	if err != nil || first.State != usecase.BettingOpen || len(first.Entries) == 0 {
		t.Fatalf("first race: %v %s", err, first.State)
	}
	if _, err := finance.Purchase(ctx, usecase.FinanceBet{User: "100", RaceID: firstID, Interaction: "10001", HorseID: first.Entries[0].HorseID, Stake: 10}); err != nil {
		t.Fatal(err)
	}

	// A waiting buyer must be checked against the database clock captured after
	// the lock becomes available, even when the request began before cutoff.
	locked, release, finished := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		finished <- store.Transact(ctx, func(usecase.RacingFinanceTx) error {
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked
	clock.set(first.Cutoff.Add(-time.Microsecond))
	started, purchased := make(chan struct{}), make(chan error, 1)
	go func() {
		close(started)
		_, err := finance.Purchase(ctx, usecase.FinanceBet{User: "101", RaceID: firstID, Interaction: "10003", HorseID: first.Entries[0].HorseID, Stake: 10})
		purchased <- err
	}()
	<-started
	clock.set(first.Cutoff)
	close(release)
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if err := <-purchased; !errors.Is(err, usecase.ErrBettingClosed) {
		t.Fatalf("waiting buyer at cutoff: %v", err)
	}

	// Restart more than two weeks later, before the first current-day cutoff.
	// Every missed scheduled race must be refunded, including the issued ticket.
	clock.set(week.AddDate(0, 0, 14).Add(10 * time.Hour))
	for i := 0; i < 4; i++ {
		if _, err := operations.Reconcile(ctx, true); err != nil {
			t.Fatalf("reconcile pass %d: %v", i, err)
		}
	}
	if n := p5Count(t, db, "SELECT COUNT(*) FROM racing_finance_races WHERE state='Refunded'"); n != 28 {
		t.Fatalf("missed slots refunded=%d, want 28", n)
	}
	if n := p5Count(t, db, "SELECT COUNT(*) FROM racing_finance_races WHERE state='Settled' OR actual_start_us<>0"); n != 0 {
		t.Fatalf("missed slots incorrectly started=%d", n)
	}
	if n := p5Count(t, db, "SELECT COUNT(*) FROM racing_tickets WHERE race_id=? AND ticket_state='refunded'", firstID); n != 1 {
		t.Fatalf("first race refunds=%d", n)
	}
	if n := p5Count(t, db, "SELECT COUNT(*) FROM fgb_receipts WHERE operation_key LIKE 'weekly:%' AND operation_key NOT LIKE 'weekly:%:%'"); n != 2 {
		t.Fatalf("weekly receipts=%d, want 2", n)
	}
	if n := p5Count(t, db, "SELECT COUNT(*) FROM fgb_receipts WHERE operation_key LIKE 'daily:%' AND operation_key NOT LIKE 'daily:%:%' AND operation_key<>?", "daily:"+week.AddDate(0, 0, 14).Format("2006-01-02")); n != 0 {
		t.Fatalf("unexpected historical daily receipts=%d", n)
	}
	if n := p5Count(t, db, "SELECT COUNT(*) FROM fgb_receipts WHERE operation_key=?", "daily:"+week.AddDate(0, 0, 14).Format("2006-01-02")); n != 1 {
		t.Fatalf("current daily receipts=%d, want 1", n)
	}
	currentID := usecase.FinanceRaceID(week.AddDate(0, 0, 14).Format("2006-01-02"), 1)
	current, err := finance.Race(ctx, currentID)
	if err != nil || current.State != usecase.BettingOpen {
		t.Fatalf("current race %s: %s %v", currentID, current.State, err)
	}
	audit, err := finance.Audit(ctx)
	if err != nil || audit.BalanceMismatches != 0 || audit.HeldMismatches != 0 || audit.SettlementMismatches != 0 || audit.OpenTickets != 0 {
		t.Fatalf("audit %+v: %v", audit, err)
	}
}

func TestRacingP5MariaDBSundayActualStart(t *testing.T) {
	db := p5Database(t, "SFS_RACING_P5_SUNDAY_TEST_DSN")
	ctx := t.Context()
	clock := &p5Clock{}
	week := racing.WeekStart(time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC))
	clock.set(week.Add(-time.Hour))
	repo := NewRacingRepository(db)
	repo.clock = clock.now
	master, err := racing.GenerateMasterVersion(7301, racing.V9MasterVersion)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Initialize(ctx, master); err != nil {
		t.Fatal(err)
	}
	schedule, err := racing.GenerateScheduleVersion(ctx, master, week, 100, nil, racing.V9ScheduleVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Confirm(ctx, schedule, time.Time{}); err != nil {
		t.Fatal(err)
	}
	store := NewRacingFinanceRepository(db)
	store.clock = clock.now
	store.fixtureUnmanaged = true
	finance := usecase.NewRacingFinance(store)
	ops := usecase.NewRacingOperations(store, finance)
	if err := ops.Activate(ctx, week.Format("2006-01-02")); err != nil {
		t.Fatal(err)
	}
	if _, err := ops.Reconcile(ctx, true); err != nil {
		t.Fatal(err)
	}
	var actual time.Time
	for i, planned := range schedule.Races {
		actual = planned.Start
		if i == 13 {
			actual = actual.Add(4 * time.Hour)
		}
		clock.set(actual)
		if _, err := ops.Reconcile(ctx, true); err != nil {
			t.Fatalf("slot %d: %v", i+1, err)
		}
	}
	id := usecase.FinanceRaceID(week.Format("2006-01-02"), 14)
	final, err := finance.Race(ctx, id)
	if err != nil || final.State != usecase.Settled || !final.ActualStart.Equal(actual) {
		t.Fatalf("Sunday final state=%s actual=%s err=%v", final.State, final.ActualStart, err)
	}
	horses := make(map[int]bool)
	for _, entry := range final.Entries {
		horses[entry.HorseID] = true
	}
	next := week.AddDate(0, 0, 7).Format("2006-01-02")
	if err := store.Transact(ctx, func(tx usecase.RacingFinanceTx) error {
		schedule, err := tx.Schedule(next)
		if err != nil {
			return err
		}
		if schedule.Version != racing.SlotScheduleVersion {
			return fmt.Errorf("next week version = %s", schedule.Version)
		}
		for _, race := range schedule.Races[:2] {
			for _, entry := range race.Entries {
				if horses[entry.HorseID] {
					return errors.New("Sunday's delayed starters were scheduled again on the same JST day")
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	first, err := finance.Race(ctx, usecase.FinanceRaceID(next, 1))
	if err != nil || first.State != usecase.BettingOpen {
		t.Fatalf("Monday first state=%s err=%v", first.State, err)
	}
}
