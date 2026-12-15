package infrastructure

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

func TestRacingR01MariaDBStartsEverySlot(t *testing.T) {
	for slot := 1; slot <= 15; slot++ {
		t.Run(fmt.Sprintf("slot_%02d", slot), func(t *testing.T) {
			t.Parallel()
			db := p5Database(t, fmt.Sprintf("SFS_RACING_R01_TEST_DSN_%02d", slot))
			ctx := t.Context()
			clock := &p5Clock{}
			monday := racing.WeekStart(time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC))
			clock.set(monday)
			repo, store := NewRacingRepository(db), NewRacingFinanceRepository(db)
			store.clock, repo.clock = clock.now, clock.now
			finance := usecase.NewRacingFinance(store)
			ops := usecase.NewRacingOperations(store, finance)
			actor := usecase.RacingAdminActor{GuildID: "101", UserID: "102", InteractionID: "1001"}
			settings := usecase.RacingSettings{GuildID: actor.GuildID}
			status, err := ops.Status(ctx)
			mustFinance(t, err)
			if status.Mode != usecase.RacingUnconfigured || status.Active {
				t.Fatalf("initial status: %+v", status)
			}
			mustFinance(t, store.SaveRacingSettings(ctx, settings, actor))
			expectFinance(t, finance.Join(ctx, "103", "2000", usecase.FGBConsentVersion), usecase.ErrFinanceState)

			master, err := racing.GenerateMasterVersion(7301+int64(slot%3), racing.V9MasterVersion)
			mustFinance(t, err)
			mustFinance(t, repo.Initialize(ctx, master))
			week, startSlot := monday, slot
			if slot == 15 {
				week, startSlot = week.AddDate(0, 0, 7), 1
			}
			program, err := racing.GenerateScheduleVersion(ctx, master, week, 100, nil, racing.SlotScheduleVersion, nil)
			mustFinance(t, err)
			mustFinance(t, repo.Confirm(ctx, program, time.Time{}))
			status, err = ops.Status(ctx)
			mustFinance(t, err)
			if status.Mode != usecase.RacingReady {
				t.Fatalf("prepared status: %+v", status)
			}
			mustFinance(t, finance.Join(ctx, "103", "2000", usecase.FGBConsentVersion))
			mustFinance(t, finance.Join(ctx, "103", "2001", usecase.FGBConsentVersion))
			_, err = finance.Open(ctx, usecase.FinanceRaceID(week.Format(racingDate), startSlot))
			expectFinance(t, err, usecase.ErrFinanceState)
			expectFinance(t, finance.DailyLoans(ctx, monday.Format(racingDate)), usecase.ErrFinanceState)

			startTime := program.Races[startSlot-1].Start.Add(-10 * time.Minute)
			if slot == 15 {
				startTime = monday.AddDate(0, 0, 6).Add(20*time.Hour + 55*time.Minute)
			}
			clock.set(startTime)
			preview, err := store.PreviewRacingActivation(ctx)
			mustFinance(t, err)
			if preview.Slot != startSlot || preview.Week != week.Format(racingDate) || preview.Skipped != startSlot-1 {
				t.Fatalf("preview: %+v", preview)
			}
			if slot < 14 {
				clock.set(program.Races[startSlot-1].Start.Add(-5 * time.Minute))
				actor.InteractionID = "1003"
				expectFinance(t, store.ConfirmRacingActivation(ctx, preview, actor), usecase.ErrRacingConfirmationChanged)
				if got := p5Count(t, db, "SELECT COUNT(*) FROM racing_operations"); got != 0 {
					t.Fatal("expired confirmation persisted a boundary")
				}
				clock.set(startTime)
			}

			second := NewRacingFinanceRepository(db)
			second.clock = clock.now
			results := make(chan error, 2)
			var wg sync.WaitGroup
			for i, repository := range []*RacingFinanceRepository{store, second} {
				wg.Go(func() {
					operator := actor
					operator.InteractionID = fmt.Sprint(1010 + i)
					results <- repository.ConfirmRacingActivation(ctx, preview, operator)
				})
			}
			wg.Wait()
			close(results)
			var success, conflict int
			for err := range results {
				switch {
				case err == nil:
					success++
				case errors.Is(err, usecase.ErrFinanceConflict):
					conflict++
				default:
					t.Fatal(err)
				}
			}
			if success != 1 || conflict != 1 {
				t.Fatalf("activation outcomes: %d success, %d conflict", success, conflict)
			}
			if got := p5Count(t, db, `SELECT COUNT(*) FROM racing_finance_races WHERE pre_activation_skip
				AND opened_us=0 AND actual_start_us=0 AND frozen IS NULL AND result IS NULL AND result_id IS NULL`); got != startSlot-1 {
				t.Fatalf("clean skipped slots: %d", got)
			}
			if got := p5Count(t, db, "SELECT COUNT(*) FROM fgb_receipts WHERE operation_key LIKE 'daily-skip:%'"); got != 1 {
				t.Fatalf("missing excluded loan date: %d", got)
			}
			status, err = ops.Reconcile(ctx, true)
			mustFinance(t, err)
			if status.Mode != usecase.RacingActive || status.FirstSlot != startSlot || status.LatestRace.State != usecase.BettingOpen {
				t.Fatalf("activated status: %+v", status)
			}

			for offset := 0; offset < 2; offset++ {
				current := program
				if offset != 0 {
					mustFinance(t, store.Transact(ctx, func(tx usecase.RacingFinanceTx) error {
						var err error
						current, err = tx.Schedule(week.AddDate(0, 0, 7).Format(racingDate))
						return err
					}))
				}
				for i, scheduled := range current.Races {
					if offset == 0 && i < startSlot-1 {
						continue
					}
					clock.set(scheduled.Start)
					_, err := ops.Reconcile(ctx, true)
					mustFinance(t, err)
				}
				weekKey := current.Week.Format(racingDate)
				if got := p5Count(t, db, "SELECT COUNT(*) FROM fgb_receipts WHERE operation_key=?", "weekly:"+weekKey); got != 1 {
					t.Fatalf("weekly settlement receipt for %s: %d", weekKey, got)
				}
			}
			audit, err := finance.Audit(ctx)
			mustFinance(t, err)
			if audit.BalanceMismatches != 0 || audit.HeldMismatches != 0 || audit.SettlementMismatches != 0 {
				t.Fatalf("audit: %+v", audit)
			}
			if got := p5Count(t, db, "SELECT COUNT(*) FROM fgb_ledger WHERE kind='grant'"); got != 1 {
				t.Fatalf("initial grants: %d", got)
			}
			if slot == 1 {
				// 金融監査が正常でも、過去週の receipt が異なるキーなら再開できない。
				// 接続の大文字小文字を区別しない照合順序に引きずられないこと。
				actor.InteractionID = "1020"
				mustFinance(t, store.SetRacingSuspended(ctx, true, actor))
				date := week.Format(racingDate)
				const change = "UPDATE fgb_receipts SET operation_key=? WHERE operation_key=?"
				_, err = db.ExecContext(ctx, change, "Weekly:"+date, "weekly:"+date)
				mustFinance(t, err)
				actor.InteractionID = "1021"
				expectFinance(t, store.SetRacingSuspended(ctx, false, actor), usecase.ErrFinanceInvariant)
				_, err = db.ExecContext(ctx, change, "weekly:"+date, "Weekly:"+date)
				mustFinance(t, err)
				mustFinance(t, store.SetRacingSuspended(ctx, false, actor))
			}
		})
	}
}

func TestRacingR01StateMariaDB(t *testing.T) {
	db := p5Database(t, "SFS_RACING_R01_STATE_TEST_DSN")
	ctx := t.Context()
	clock := &p5Clock{}
	store, peer := NewRacingFinanceRepository(db), NewRacingFinanceRepository(db)
	store.clock, peer.clock = clock.now, clock.now
	repo, finance, competingFinance := NewRacingRepository(db), usecase.NewRacingFinance(store), usecase.NewRacingFinance(peer)
	repo.clock = clock.now
	ops := usecase.NewRacingOperations(store, finance)
	monday := racing.WeekStart(time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC))
	clock.set(monday.Add(11 * time.Hour))
	master, err := racing.GenerateMasterVersion(7301, racing.V9MasterVersion)
	mustFinance(t, err)
	mustFinance(t, repo.Initialize(ctx, master))
	program, err := racing.GenerateScheduleVersion(ctx, master, monday, 100, nil, racing.SlotScheduleVersion, nil)
	mustFinance(t, err)
	mustFinance(t, repo.Confirm(ctx, program, time.Time{}))

	// A migrated P5 installation still has its original management boundary.
	_, err = db.ExecContext(ctx, "INSERT INTO racing_operations (id,first_week,activated_us) VALUES (1,?,?)", monday.Format(racingDate), monday.UnixMicro())
	mustFinance(t, err)
	status, err := ops.Status(ctx)
	mustFinance(t, err)
	if status.Active || status.Mode != usecase.RacingUnconfigured {
		t.Fatalf("pre-adoption status: %+v", status)
	}

	actor := usecase.RacingAdminActor{GuildID: "101", UserID: "102", InteractionID: "1100"}
	mustFinance(t, store.SaveRacingSettings(ctx, usecase.RacingSettings{GuildID: actor.GuildID}, actor))
	status, err = ops.Status(ctx)
	mustFinance(t, err)
	if status.Mode != usecase.RacingSuspended || status.FirstSlot != 1 || !status.ActivatedAt.Equal(monday) {
		t.Fatalf("legacy adoption: %+v", status)
	}
	expectFinance(t, competingFinance.Join(ctx, "201", "1200", usecase.FGBConsentVersion), usecase.ErrFinanceState)

	actor.InteractionID = "1101"
	mustFinance(t, store.SetRacingSuspended(ctx, false, actor))
	mustFinance(t, finance.Join(ctx, "201", "1200", usecase.FGBConsentVersion))
	mustFinance(t, finance.Join(ctx, "202", "1201", usecase.FGBConsentVersion))
	status, err = ops.Reconcile(ctx, true)
	mustFinance(t, err)
	r := status.LatestRace
	if r.State != usecase.BettingOpen || len(r.Entries) < 2 {
		t.Fatalf("first open: %+v", r)
	}
	expectFinance(t, finance.DailyLoans(ctx, monday.Format(racingDate)), usecase.ErrFinanceState)
	bet := usecase.FinanceBet{User: "201", RaceID: r.ID, Interaction: "1300", HorseID: r.Entries[0].HorseID, Stake: 10, ExpectedOddsTenths: r.Entries[0].OddsTenths}
	receipt, err := finance.Purchase(ctx, bet)
	mustFinance(t, err)

	actor.InteractionID = "1102"
	mustFinance(t, store.SetRacingSuspended(ctx, true, actor))
	replay, err := competingFinance.Purchase(ctx, bet)
	mustFinance(t, err)
	if !replay.Replay || replay.Ticket.ID != receipt.Ticket.ID {
		t.Fatalf("saved receipt lost after suspension: %+v", replay)
	}
	bet.User, bet.Interaction = "202", "1301"
	_, err = competingFinance.Purchase(ctx, bet)
	expectFinance(t, err, usecase.ErrFinanceState)

	// A v1 account can still cancel its existing ticket before cutoff.
	_, err = db.ExecContext(ctx, "UPDATE fgb_accounts SET consent_version='1' WHERE discord_id='201'")
	mustFinance(t, err)
	_, err = competingFinance.CancelConfirmedTicket(ctx, r.ID, "201", "1302", receipt.Ticket.ID)
	mustFinance(t, err)
	clock.set(r.Scheduled)
	status, err = ops.Reconcile(ctx, true)
	mustFinance(t, err)
	if status.LatestRace.State != usecase.Settled {
		t.Fatalf("suspension blocked settlement: %+v", status)
	}

	// An audit failure survives the request and is visible to the other replica.
	_, err = db.ExecContext(ctx, "UPDATE fgb_accounts SET held=10 WHERE discord_id='201'")
	mustFinance(t, err)
	_, err = finance.Audit(ctx)
	expectFinance(t, err, usecase.ErrFinanceInvariant)
	status, err = peer.OperationsStatus(ctx)
	mustFinance(t, err)
	if status.Mode != usecase.RacingFaulted || status.FaultReason == "" {
		t.Fatalf("durable fault: %+v", status)
	}
	actor.InteractionID = "1103"
	expectFinance(t, store.SetRacingSuspended(ctx, false, actor), usecase.ErrFinanceInvariant)
	_, err = db.ExecContext(ctx, "UPDATE fgb_accounts SET held=0 WHERE discord_id='201'")
	mustFinance(t, err)
	mustFinance(t, store.SetRacingSuspended(ctx, false, actor))
	status, err = peer.OperationsStatus(ctx)
	mustFinance(t, err)
	if status.Mode != usecase.RacingActive || status.FaultReason != "" {
		t.Fatalf("resume: %+v", status)
	}
	audit, err := finance.Audit(ctx)
	mustFinance(t, err)
	if audit.Accounts != 2 || audit.OpenTickets != 0 {
		t.Fatalf("audit: %+v", audit)
	}
}
