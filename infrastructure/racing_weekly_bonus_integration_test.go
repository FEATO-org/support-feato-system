package infrastructure

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

// 実際の取引を完了直前で打ち切る。エラー応答だけを返す lostCommitResponse と区別する。
type abortBonusCommit struct{ *RacingFinanceRepository }

func (s abortBonusCommit) Transact(ctx context.Context, work func(usecase.RacingFinanceTx) error) error {
	return s.RacingFinanceRepository.Transact(ctx, func(tx usecase.RacingFinanceTx) error {
		if err := work(tx); err != nil {
			return err
		}
		return tx.(*racingFinanceTx).tx.Rollback()
	})
}

func TestWeeklyBonusMariaDB(t *testing.T) {
	for _, mode := range []string{"BONUS", "BONUS_PENDING", "BONUS_LATER", "BONUS_OFF"} {
		t.Run(mode, func(t *testing.T) {
			db := p5Database(t, "SFS_RACING_"+mode+"_TEST_DSN")
			ctx := t.Context()
			clock := &p5Clock{}
			start := racing.WeekStart(time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC))
			week := start.Format(racingDate)
			clock.set(start.AddDate(0, 0, -30))
			repo, store := NewRacingRepository(db), NewRacingFinanceRepository(db)
			store.clock = clock.now
			service := usecase.NewRacingFinanceWithSeedSource(store, true, func() (int64, error) { return 555, nil })
			readRepo := NewRacingReadRepository(db)
			readRepo.clock = clock.now
			read := usecase.NewRacingRead(readRepo)
			id := 2000
			token := func() string { id++; return strconv.Itoa(id) }
			admin := func() usecase.RacingAdminActor {
				return usecase.RacingAdminActor{UserID: "900", GuildID: "901", InteractionID: token()}
			}
			mustFinance(t, store.SaveRacingSettings(ctx, usecase.RacingSettings{GuildID: "901"}, admin()))
			m, err := racing.GenerateMasterVersion(7301, racing.V9MasterVersion)
			mustFinance(t, err)
			mustFinance(t, repo.Initialize(ctx, m))
			schedule, err := racing.GenerateScheduleVersion(ctx, m, start, 105, nil, racing.SlotScheduleVersion, nil)
			mustFinance(t, err)
			mustFinance(t, repo.Confirm(ctx, schedule, time.Time{}))
			mustFinance(t, service.Join(ctx, "107", token(), usecase.FGBConsentVersion)) // 休眠
			clock.set(start.Add(-time.Hour))
			active := mode == "BONUS" || mode == "BONUS_PENDING"
			plan := week
			if mode == "BONUS_LATER" {
				plan = start.AddDate(0, 0, 7).Format(racingDate)
			}
			actor := admin()
			expectFinance(t, service.PlanWeeklyBonus(ctx, week, "not-reviewed", actor), usecase.ErrFinanceState)
			expectFinance(t, service.PlanWeeklyBonus(ctx, "2026-12-28", usecase.WeeklyBonusReviewSHA, actor), usecase.ErrFinanceState)
			wrong := actor
			wrong.GuildID = "902"
			expectFinance(t, service.PlanWeeklyBonus(ctx, week, usecase.WeeklyBonusReviewSHA, wrong), usecase.ErrFinanceState)
			if mode != "BONUS_OFF" {
				mustFinance(t, service.PlanWeeklyBonus(ctx, plan, usecase.WeeklyBonusReviewSHA, actor))
				mustFinance(t, service.PlanWeeklyBonus(ctx, plan, usecase.WeeklyBonusReviewSHA, actor))
				expectFinance(t, service.PlanWeeklyBonus(ctx, "2027-01-18", usecase.WeeklyBonusReviewSHA, actor), usecase.ErrFinanceConflict)
				expectFinance(t, service.PlanWeeklyBonus(ctx, plan, usecase.WeeklyBonusReviewSHA, admin()), usecase.ErrFinanceConflict)
			}
			for user := 101; user <= 106; user++ {
				mustFinance(t, service.Join(ctx, strconv.Itoa(user), token(), usecase.FGBConsentVersion))
			}
			profile := racing.StandardProfile("r4x1-b-v1")
			digest := racing.StandardProfileDigest(profile)
			mustFinance(t, store.ApproveStandardProfile(ctx, StandardProfileApproval{Profile: profile, Digest: digest}, admin()))
			for _, market := range []racing.StandardKind{racing.TicketWin, racing.TicketPlace, racing.TicketQuinella, racing.TicketExacta} {
				mustFinance(t, store.ChangeStandardSale(ctx, StandardSaleChange{Market: market, Enabled: true, Profile: profile, ProfileDigest: digest}, admin()))
			}
			// 初週01〜12は開始前未開催、13は購入後の中止返還、14だけ成立。
			clock.set(schedule.Races[12].Start.Add(-10 * time.Minute))
			preview, err := store.PreviewRacingActivation(ctx)
			mustFinance(t, err)
			if preview.Slot != 13 {
				t.Fatal(preview)
			}
			mustFinance(t, store.ConfirmRacingActivation(ctx, preview, admin()))
			first := usecase.FinanceRaceID(week, 13)
			card, err := service.Open(ctx, first)
			mustFinance(t, err)
			_, err = service.Purchase(ctx, usecase.FinanceBet{User: "101", RaceID: first, Interaction: token(), HorseID: card.Entries[0].HorseID, Stake: 1000})
			mustFinance(t, err)
			_, err = service.CancelRace(ctx, first, "isolated cancellation")
			mustFinance(t, err)
			_, err = service.SettleRace(ctx, first)
			mustFinance(t, err)

			final := usecase.FinanceRaceID(week, 14)
			clock.set(schedule.Races[13].Start.Add(-10 * time.Minute))
			_, err = service.Open(ctx, final)
			mustFinance(t, err)
			var r usecase.FinanceRace
			mustFinance(t, store.Transact(ctx, func(tx usecase.RacingFinanceTx) error { var err error; r, err = tx.Race(final); return err }))
			simulation, err := racing.RunRace(*r.Input)
			mustFinance(t, err)
			win, second := simulation.Finish[0].HorseID, simulation.Finish[1].HorseID
			bet := func(user string, k racing.StandardKind, amount, old int64, ids ...int) usecase.FinanceTicket {
				t.Helper()
				_, key, err := racing.NormalizeStandardSelection(k, ids)
				mustFinance(t, err)
				rule, price, ok := r.Odds.StandardQuote(k, key)
				if !ok {
					t.Fatalf("missing quote %s %s", k, key)
				}
				out, err := service.PurchaseStandard(ctx, usecase.FinanceBet{User: user, RaceID: final, Interaction: token(), Kind: k, Selection: ids,
					Stake: amount, ExpectedTicketID: old, ExpectedOddsTenths: price, ExpectedOddsVersion: rule.ModelVersion, ExpectedRuleVersion: rule.Version})
				mustFinance(t, err)
				return out.Ticket
			}
			old := bet("101", racing.TicketWin, 10, 0, win)
			cancelled := bet("101", racing.TicketWin, 100, 0, second)
			_, err = service.CancelStandard(ctx, final, "101", token(), cancelled.ID)
			mustFinance(t, err)
			mixed := []usecase.FinanceTicket{
				bet("101", racing.TicketWin, 190, old.ID, win),
				bet("101", racing.TicketPlace, 100, 0, win),
				bet("101", racing.TicketQuinella, 200, 0, win, second),
				bet("101", racing.TicketExacta, 300, 0, win, second),
			}
			bet("101", racing.TicketExacta, 200, 0, second, win)
			var gross int64
			for _, ticket := range mixed {
				gross += ticket.Stake * int64(ticket.OddsTenths) / 10
			}
			award := fgb.WeeklyBonus(gross - 1000)
			if award == 0 {
				t.Fatalf("test requires qualifying profit, got %d", gross-1000)
			}
			top := bet("102", racing.TicketExacta, 1000, 0, win, second)
			if top.OddsTenths < 60 {
				t.Fatalf("test requires high tier: gross=%d exacta=%d", gross, top.OddsTenths)
			}
			bet("103", racing.TicketExacta, 1000, 0, win, second)
			mustFinance(t, service.Leave(ctx, "103", token()))
			// 単券の購入でも下位段階の敷居を越えれば1回付与。
			units := int64((1000 + top.OddsTenths - 11) / (top.OddsTenths - 10))
			bet("104", racing.TicketExacta, units*10, 0, win, second)
			if mode != "BONUS_PENDING" {
				bet("105", racing.TicketWin, 10, 0, second)
			}
			// 過去のロール履歴を持つ合成口座。報奨抜きで100不足、報奨込みなら完済。
			_, err = db.ExecContext(ctx, "UPDATE fgb_accounts SET desired_role=1,consecutive_weeks=1,maximum_weeks=1,total_weeks=1,granted_count=1,last_settlement_week='2026-12-28' WHERE discord_id='101'")
			mustFinance(t, err)
			mustFinance(t, service.Correct(ctx, usecase.FinanceCorrection{User: "101", Request: token(), Actor: "900", Reason: "synthetic debt", Debt: gross + 100}))
			clock.set(schedule.Races[13].Start)
			_, err = service.Close(ctx, final)
			mustFinance(t, err)
			_, err = service.Start(ctx, final)
			mustFinance(t, err)
			_, err = service.ConfirmResult(ctx, final)
			mustFinance(t, err)
			expectFinance(t, service.WeeklySettlement(ctx, week), usecase.ErrFinanceState)
			// 日曜の最後の出走が未精算の段階では、口座集計を作成できない。
			mustFinance(t, store.Transact(ctx, func(tx usecase.RacingFinanceTx) error {
				_, err := tx.WeeklyBonusTickets(week)
				expectFinance(t, err, usecase.ErrFinanceInvariant)
				return nil
			}))
			// 翌週に遅延した払戻。週の帰属は引き続き前週。
			clock.set(start.AddDate(0, 0, 7).Add(time.Hour))
			_, err = service.SettleRace(ctx, final)
			mustFinance(t, err)
			before, err := service.Account(ctx, "101")
			mustFinance(t, err)
			if before.Balance.Available != gross || before.Balance.Debt != gross+100 {
				t.Fatal(before)
			}
			if active {
				// 報奨付与後・返済に到達してから失敗しても仕訳も口座も残さない。
				interrupted := usecase.NewRacingFinance(interruptedFinanceStore{RacingFinanceStore: store, failKind: "repayment"})
				expectFinance(t, interrupted.WeeklySettlement(ctx, week), errFinanceFault)
				aborted := usecase.NewRacingFinance(abortBonusCommit{store})
				expectFinance(t, aborted.WeeklySettlement(ctx, week), sql.ErrTxDone)
				after, err := service.Account(ctx, "101")
				mustFinance(t, err)
				if before != after || p5Count(t, db, "SELECT COUNT(*) FROM fgb_ledger WHERE kind IN ('weekly_bonus','repayment')") != 0 ||
					p5Count(t, db, "SELECT COUNT(*) FROM fgb_receipts WHERE operation_key LIKE 'weekly:%'") != 0 ||
					p5Count(t, db, "SELECT COUNT(*) FROM racing_weekly_role_transitions WHERE week_start=?", week) != 0 {
					t.Fatal("partial settlement survived rollback")
				}
			}
			secondStore := NewRacingFinanceRepository(db)
			secondStore.clock = clock.now
			restarted := usecase.NewRacingFinance(secondStore)
			switch mode {
			case "BONUS_PENDING":
				// 境界後に離脱しても、先に精算する。離脱済み口座の再加入はその後。
				mustFinance(t, service.Leave(ctx, "102", token()))
			case "BONUS":
				lost := usecase.NewRacingFinance(lostCommitResponse{store})
				gate, done := make(chan struct{}), make(chan error, 2)
				for _, s := range []*usecase.RacingFinance{lost, restarted} {
					go func() { <-gate; done <- s.WeeklySettlement(ctx, week) }()
				}
				close(gate)
				a, b := <-done, <-done
				if a != nil {
					a, b = b, a
				}
				mustFinance(t, a)
				expectFinance(t, b, errFinanceFault)
			default:
				mustFinance(t, service.WeeklySettlement(ctx, week))
			}
			mustFinance(t, restarted.Join(ctx, "103", token(), usecase.FGBConsentVersion))
			mustFinance(t, restarted.WeeklySettlement(ctx, week))
			after, err := restarted.Account(ctx, "101")
			mustFinance(t, err)
			if active {
				if after.Balance != (fgb.Balances{Available: award - 100}) || after.Role.Desired || after.Role.Escaped != 1 {
					t.Fatal(after)
				}
			} else if after.Balance != (fgb.Balances{Debt: 100}) || !after.Role.Desired {
				t.Fatal(after)
			}
			wantCount := 0
			if active {
				wantCount = 3
			}
			if p5Count(t, db, "SELECT COUNT(*) FROM fgb_ledger WHERE kind='weekly_bonus'") != wantCount ||
				p5Count(t, db, "SELECT COUNT(*) FROM fgb_receipts WHERE operation_key=?", "weekly:"+week) != 1 ||
				p5Count(t, db, "SELECT COUNT(*) FROM fgb_ledger WHERE kind='grant' AND discord_id='103'") != 1 ||
				p5Count(t, db, "SELECT COUNT(*) FROM fgb_receipts WHERE operation_key IN (?,?)", "weekly:"+week+":103", "weekly:"+week+":107") != 0 {
				t.Fatal("unexpected grants or eligible accounts")
			}
			if active && p5Count(t, db, "SELECT COUNT(*) FROM racing_weekly_role_transitions WHERE kind='escaped' AND discord_id='101'") != 1 {
				t.Fatal("role escape not saved")
			}
			self, err := read.Weekly(ctx, "101")
			mustFinance(t, err)
			if self.OwnFinance.Bets != 5 || self.OwnFinance.Races != 1 || self.OwnFinance.Stake != 1000 || self.OwnFinance.Payout != gross ||
				self.OwnFinance.ROI == nil || *self.OwnFinance.ROI != float64(gross)/1000 || self.PublicBonus != nil || self.OwnBank.Bonus.Sign() != 0 {
				t.Fatalf("personal report: %+v", self)
			}
			if active && (self.OwnBonus == nil || self.OwnBonus.Week != week || self.OwnBonus.Profit != gross-1000 || self.OwnBonus.Amount != award) ||
				!active && self.OwnBonus != nil {
				t.Fatalf("personal award %+v", self.OwnBonus)
			}
			pub, err := read.WeeklyFor(ctx, week)
			mustFinance(t, err)
			if mode == "BONUS_PENDING" && (pub.PublicFinance != nil || pub.PublicBonus != nil) {
				t.Fatal("4-person disclosure")
			}
			if mode == "BONUS" && (pub.PublicFinance == nil || pub.PublicBonus == nil || pub.PublicBonus.Total != award+2000 ||
				pub.PublicBonus.Low+pub.PublicBonus.High != 3 || pub.PublicBonus.Low < 1 || pub.PublicBonus.High < 1 || pub.OwnBonus != nil) {
				t.Fatalf("public award %+v", pub.PublicBonus)
			}
			if !active && pub.PublicBonus != nil {
				t.Fatal("retroactive award")
			}
			history, err := read.Ledger(ctx, "101", 0)
			mustFinance(t, err)
			if active && (history.Rows[0].Kind != "repayment" || history.Rows[1].Bonus == nil || *history.Rows[1].Bonus != *self.OwnBonus) {
				t.Fatal("incorrect ledger order")
			}
			_, err = restarted.Audit(ctx)
			mustFinance(t, err)
			if mode == "BONUS_PENDING" {
				// 開始週の receipt が消失しても管理監査だけ残っていれば誤って OFF と扱わない。
				_, err = db.ExecContext(ctx, "UPDATE fgb_receipts SET operation_key='invalid-policy' WHERE operation_key='weekly_bonus:policy'")
				mustFinance(t, err)
				_, err = restarted.Audit(ctx)
				expectFinance(t, err, usecase.ErrFinanceInvariant)
			}
			if mode == "BONUS" {
				// 補正仕訳は報奨の再計算を行わない。残高を変えず理由だけ改変しても監査で検出。
				mustFinance(t, restarted.Correct(ctx, usecase.FinanceCorrection{User: "101", Request: token(), Actor: "900", Reason: "synthetic correction", Available: 30}))
				mustFinance(t, restarted.WeeklySettlement(ctx, week))
				own, err := read.Weekly(ctx, "101")
				mustFinance(t, err)
				if own.OwnBonus == nil || *own.OwnBonus != *self.OwnBonus {
					t.Fatalf("changed award %+v", own.OwnBonus)
				}
				_, err = restarted.Audit(ctx)
				mustFinance(t, err)
				_, err = db.ExecContext(ctx, "UPDATE fgb_ledger SET reason=? WHERE kind='weekly_bonus' AND discord_id='102'", fmt.Sprintf("invalid %s", week))
				mustFinance(t, err)
				audit, err := restarted.Audit(ctx)
				expectFinance(t, err, usecase.ErrFinanceInvariant)
				if audit.SettlementMismatches == 0 || audit.BalanceMismatches != 0 {
					t.Fatalf("bad bonus audit %+v", audit)
				}
				// 口座別・全体の確定額だけが壊れた場合も、別の情報で補完して配信しない。
				_, err = db.ExecContext(ctx, "UPDATE fgb_receipts SET response=JSON_SET(response,'$.Amount',1) WHERE operation_key=?", "weekly:"+week+":101")
				mustFinance(t, err)
				_, err = read.Weekly(ctx, "101")
				expectFinance(t, err, usecase.ErrFinanceInvariant)
				_, err = db.ExecContext(ctx, "UPDATE fgb_receipts SET response=JSON_SET(response,'$.Total',1) WHERE operation_key=?", "weekly:"+week)
				mustFinance(t, err)
				_, err = read.WeeklyFor(ctx, week)
				expectFinance(t, err, usecase.ErrFinanceInvariant)
			}
		})
	}
}
