package infrastructure

import (
	"maps"
	"os"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

// 09枠の実返還を、WIN5対象の10〜14枠と同じ競走週に置く。
func economyWeek(t *testing.T, key string) *win5Test {
	t.Helper()
	x := newWin5Test(t, "ECONOMY_"+key, 9, 5, key != "CONTROL", false)
	id := usecase.FinanceRaceID(x.week, 9)
	card, err := x.f.Open(x.ctx, id)
	mustFinance(t, err)
	_, err = x.f.Purchase(x.ctx, usecase.FinanceBet{User: "102", RaceID: id, Interaction: x.token(), Stake: 70, HorseID: card.Entries[0].HorseID})
	mustFinance(t, err)
	_, err = x.f.CancelRace(x.ctx, id, "fixture")
	mustFinance(t, err)
	_, err = x.f.SettleRace(x.ctx, id)
	mustFinance(t, err)
	return x
}

// 最終枠のみ通常券を複数券種に切り替える。102は改券前・取消・返還を除き、
// 的中馬単1枚と外れ2枚にWIN5を加えて4枚。回収率ランキングの対象外でも報奨対象。
func economyLastRace(t *testing.T, x *win5Test, fifth bool) (stake, paid int64) {
	t.Helper()
	plan, err := x.repo.PreviewStandardAdmin(x.ctx, "901", "enable")
	mustFinance(t, err)
	_, err = x.repo.ApplyStandardAdmin(x.ctx, plan, x.admin())
	mustFinance(t, err)
	id := x.id(4)
	x.clock.set(x.schedule.Races[13].Start.Add(-10 * time.Minute))
	_, err = x.f.Open(x.ctx, id)
	mustFinance(t, err)
	var r usecase.FinanceRace
	mustFinance(t, x.repo.Transact(x.ctx, func(tx usecase.RacingFinanceTx) error {
		var err error
		r, err = tx.Race(id)
		return err
	}))
	result, err := racing.RunRace(*r.Input)
	mustFinance(t, err)
	first, second, last := result.Finish[0].HorseID, result.Finish[1].HorseID, result.Finish[len(result.Finish)-1].HorseID
	bet := func(user string, kind racing.StandardKind, amount, old int64, ids ...int) usecase.FinanceTicket {
		t.Helper()
		_, key, err := racing.NormalizeStandardSelection(kind, ids)
		mustFinance(t, err)
		rule, price, ok := r.Odds.StandardQuote(kind, key)
		if !ok {
			t.Fatalf("no quote: %s %s", kind, key)
		}
		receipt, err := x.f.PurchaseStandard(x.ctx, usecase.FinanceBet{User: user, RaceID: id, Interaction: x.token(), Kind: kind, Stake: amount, Selection: ids,
			ExpectedTicketID: old, ExpectedOddsTenths: price, ExpectedOddsVersion: rule.ModelVersion, ExpectedRuleVersion: rule.Version})
		mustFinance(t, err)
		return receipt.Ticket
	}
	old := bet("102", racing.TicketExacta, 10, 0, first, second)
	// 同じ買い目の追加購入は10＋70の最終券が1枚。改券前の10は再加算しない。
	final := bet("102", racing.TicketExacta, 70, old.ID, first, second)
	if final.Stake != 80 || final.ID == old.ID {
		t.Fatal("missing replacement", final)
	}
	bet("102", racing.TicketWin, 10, 0, second)
	bet("102", racing.TicketPlace, 10, 0, last)
	cancel := bet("102", racing.TicketWin, 20, 0, first)
	_, err = x.f.CancelStandard(x.ctx, id, "102", x.token(), cancel.ID)
	mustFinance(t, err)
	extra := bet("105", racing.TicketWin, 10, 0, second)
	if !fifth {
		_, err = x.f.CancelStandard(x.ctx, id, "105", x.token(), extra.ID)
		mustFinance(t, err)
	}
	x.run(4, false)
	return final.Stake + 30, final.Stake * int64(old.OddsTenths) / 10
}

type economyAccount struct {
	user                               string
	tickets, races, stake, paid, award int64
}

// 融資・返済は資産と債務が同額変わる。純資産には最終券の損益・報奨・訂正だけを加減する。
func (u economyAccount) netWorth() int64 {
	net := 1000 + u.paid - u.stake + u.award
	switch u.user {
	case "101":
		net += 37
	case "103":
		net -= 940 + 123
	}
	return net
}

func TestEconomyMariaDBReconciliation(t *testing.T) {
	// 対照だけ実行されて4人/5人の境界検査がスキップされるのを防ぐ。
	count := 0
	for _, key := range []string{"CONTROL", "FOUR", "FIVE"} {
		if os.Getenv("SFS_RACING_WIN5_ECONOMY_"+key+"_TEST_DSN") != "" {
			count++
		}
	}
	if count == 0 {
		t.Skip("set SFS_RACING_WIN5_ECONOMY_{CONTROL,FOUR,FIVE}_TEST_DSN to distinct empty local schemas")
	}
	if count != 3 {
		t.Fatal("all three economy fixtures are required")
	}
	// 別DBに同じ合成番組を流し、対照の着順と単勝4枚の口座増減から検算値を作る。
	// 経済シミュレーションではなく、意図的に的中を作る会計試験。
	control := economyWeek(t, "CONTROL")
	var winners racing.Win5Line
	for i := range winners {
		winners[i].RaceID = control.id(i)
		winners[i].HorseID, _ = control.run(i, false)
	}
	mustFinance(t, control.f.ReconcileWin5(control.ctx, control.week, false))
	mustFinance(t, control.f.WeeklySettlement(control.ctx, control.week))
	ordinary, err := control.f.Account(control.ctx, "101")
	mustFinance(t, err)
	legacyPaid := ordinary.Balance.Available - 1000 + 40
	for _, key := range []string{"FOUR", "FIVE"} {
		t.Run(key, func(t *testing.T) {
			x := economyWeek(t, key)
			fifth := key == "FIVE"
			order := x.order("101", winners, 100)
			x.write(order)
			miss := winners
			for _, entry := range x.view("101").Legs[0].Entries {
				if entry.HorseID != winners[0].HorseID {
					miss[0].HorseID = entry.HorseID
					break
				}
			}
			// 103は利用可能50＋拘束10で土曜を迎え、40の融資を受ける。債務は週末にも残る。
			mustFinance(t, x.f.Correct(x.ctx, usecase.FinanceCorrection{User: "103", Actor: "902", Request: x.token(), Reason: "isolated debt", Available: -940, Debt: 123}))
			for _, user := range []string{"102", "103", "104"} {
				x.write(x.order(user, miss, 10))
			}
			x.run(0, false)
			saturday := x.schedule.Week.AddDate(0, 0, 5)
			x.clock.set(saturday.Add(time.Minute))
			mustFinance(t, x.f.DailyLoans(x.ctx, saturday.Format(time.DateOnly)))
			for i := 1; i < 4; i++ {
				x.run(i, false)
			}
			stake, paid := economyLastRace(t, x, fifth)
			if roi, err := x.read.FGRanking(x.ctx, true); err != nil || len(roi) != 0 {
				t.Fatal("pending WIN5 or non-final tickets counted", roi, err)
			}
			// 確定前のWIN5はまだ資産。103は利用可能90＋拘束10−債務163。
			pending, err := x.read.FGRanking(x.ctx, false)
			mustFinance(t, err)
			if len(pending) != 5 || pending[4].User != "103" || pending[4].NetWorth != -63 {
				t.Fatal("held funds missing", pending)
			}
			mustFinance(t, x.f.ReconcileWin5(x.ctx, x.week, false))
			before := fraQuery(t, x.read, "all", true)
			mustFinance(t, x.f.WeeklySettlement(x.ctx, x.week))
			x.clock.set(x.schedule.Week.AddDate(0, 0, 7).Add(time.Hour))
			// 翌週の訂正と離脱で現在の純資産と参加者は変わるが、先週の購入者数は変わらない。
			mustFinance(t, x.f.Correct(x.ctx, usecase.FinanceCorrection{User: "101", Actor: "902", Request: x.token(), Reason: "later fixture", Available: 37}))
			mustFinance(t, x.f.Leave(x.ctx, "104", x.token()))
			state := fraChecksums(t, x.db)
			mustFinance(t, x.f.WeeklySettlement(x.ctx, x.week))
			audit, err := x.f.Audit(x.ctx)
			mustFinance(t, err)
			if audit.OpenTickets != 0 {
				t.Fatal(audit)
			}
			users := []economyAccount{
				{"101", 5, 4, 140, legacyPaid + order.Gross, 1500},
				{"102", 4, 1, stake, paid, 500},
				{"103", 1, 0, 10, 0, 0},
				{"104", 1, 0, 10, 0, 0},
				{"105", 0, 0, 0, 0, 0},
			}
			if fifth {
				users[4] = economyAccount{"105", 1, 1, 10, 0, 0}
			}
			checkEconomy(t, x, users, before, fifth)
			if !maps.Equal(state, fraChecksums(t, x.db)) {
				t.Fatal("replay or read changed financial state")
			}
			checkEconomyDiscord(t, x, users, before.Total.Amounts, fifth)
		})
	}
}

func checkEconomy(t *testing.T, x *win5Test, users []economyAccount, before usecase.FRAReport, fifth bool) {
	t.Helper()
	var tickets, sales, payout, profit int64
	for _, u := range users {
		self, err := x.read.Weekly(x.ctx, u.user)
		mustFinance(t, err)
		a, b, d := self.OwnFinance, self.OwnBonus, self.OwnBank
		if a == nil || b == nil || d == nil || a.Bets != u.tickets || a.Races != u.races || a.Stake != u.stake || a.Payout != u.paid ||
			b.Profit != u.paid-u.stake || b.Amount != u.award || d.Bonus.Int64() != u.award || d.Betting.Int64() != b.Profit {
			t.Fatalf("account %+v: finance=%+v bonus=%+v bank=%+v", u, a, b, d)
		}
		if u.user == "103" && (d.Loan.Int64() != 40 || d.Repayment.Int64() != 90 || d.Correction.Int64() != -1063) {
			t.Fatalf("loan/repayment: %+v", d)
		}
		tickets += u.tickets
		sales += u.stake
		payout += u.paid
		profit += d.Betting.Int64()
	}
	t.Logf("tickets=%d sales=%d payout=%d FRA=%d accounts=%+v", tickets, sales, payout, -profit, users)
	for _, r := range []usecase.FRAReport{before, fraQuery(t, x.read, "last-week", true)} {
		a := r.Total.Amounts
		if r.Total.Completed != 5 || a == nil || a.Refunds == nil || a.Tickets != tickets || a.Sales.Int64() != sales || a.Payout.Int64() != payout ||
			a.Net().Int64() != -profit || a.Refunds.Int64() != 70 {
			t.Fatal("FRA != negative FGB ticket result", r.Total, a)
		}
	}
	roi, err := x.read.FGRanking(x.ctx, true)
	mustFinance(t, err)
	if len(roi) != 1 || roi[0].User != "101" || roi[0].Tickets != 5 || roi[0].ROI == nil || *roi[0].ROI != float64(users[0].paid)/140 {
		t.Fatal(roi)
	}
	net, err := x.read.FGRanking(x.ctx, false)
	mustFinance(t, err)
	if len(net) != 4 {
		t.Fatal(net)
	}
	for i, u := range []economyAccount{users[0], users[1], users[4], users[2]} {
		if net[i].User != u.user || net[i].NetWorth != u.netWorth() || net[i].Rank != i+1 {
			t.Fatal("rank", i+1, net[i], u)
		}
	}
	weekly, err := x.read.Weekly(x.ctx, "")
	mustFinance(t, err)
	pub := fraQuery(t, x.read, "last-week", false)
	if fifth {
		f, b, a := weekly.PublicFinance, weekly.PublicBonus, pub.Total.Amounts
		if f == nil || b == nil || a == nil || f.Bets != tickets || f.Stake != sales || f.Payout != payout || b.Low != 1 || b.High != 1 || b.Total != 2000 ||
			a.Tickets != tickets || a.Net().Int64() != -profit || a.Refunds != nil {
			t.Fatal(f, b, a)
		}
	} else if weekly.PublicFinance != nil || weekly.PublicBonus != nil || pub.Total.Amounts != nil {
		t.Fatal("buyer counted by market rather than distinct participant")
	}
}
