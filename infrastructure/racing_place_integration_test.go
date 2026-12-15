package infrastructure

import (
	"strconv"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

// 空のローカルDBだけを使用し、試験運用版の承認・発売確認から金融監査までを通す。
func TestRacingPlaceMariaDB(t *testing.T) {
	db := p5Database(t, "SFS_RACING_PLACE_TEST_DSN")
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
	schedule, err := racing.GenerateScheduleVersion(ctx, master, week, 105, nil, racing.OptimizedScheduleVersion, nil)
	mustFinance(t, err)
	mustFinance(t, repo.Confirm(ctx, schedule, time.Time{}))
	_, err = db.ExecContext(ctx, `INSERT INTO racing_settings
		(id,guild_id,channel_id,role_id,notifications,role_sync,revision,updated_us) VALUES (1,'999','','',0,0,1,1)`)
	mustFinance(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO racing_operations(id,first_week,activated_us) VALUES (1,?,?)`, week.Format("2006-01-02"), week.UnixMicro())
	mustFinance(t, err)
	const user = "911"
	mustFinance(t, finance.Join(ctx, user, "801", usecase.FGBConsentVersion))
	plan, err := store.PreviewStandardAdmin(ctx, "999", "enable")
	mustFinance(t, err)
	if plan.Before.Place || plan.ApprovedForGuild || !plan.After.Place || plan.After.Profile != "r4x1-b-v1" {
		t.Fatalf("複勝の初期状態と承認対象: %+v", plan)
	}
	_, err = store.ApplyStandardAdmin(ctx, plan, usecase.RacingAdminActor{GuildID: "999", UserID: "912", InteractionID: "802"})
	mustFinance(t, err)
	card, err := finance.Open(ctx, "2027-01-04/01")
	mustFinance(t, err)
	if len(card.Entries) != 8 || card.Standard == nil || card.PurchaseLimit() != 1000 {
		t.Fatal("8頭の形式3競走が必要")
	}
	serial := 900
	request := func() string { serial++; return strconv.Itoa(serial) }
	place := func(horse int, stake, previous int64) usecase.FinanceBet {
		t.Helper()
		for _, p := range card.Standard.Prices {
			if p.Kind == racing.TicketPlace && p.Selection[0] == horse {
				return usecase.FinanceBet{User: user, RaceID: card.ID, Interaction: request(), Kind: p.Kind, Selection: []int{horse}, Stake: stake, ExpectedTicketID: previous,
					ExpectedOddsTenths: p.Tenths, ExpectedOddsVersion: racing.CertifiedModelVersion, ExpectedRuleVersion: racing.CertifiedRuleVersion}
			}
		}
		t.Fatalf("複勝価格なし: 馬ID %d", horse)
		return usecase.FinanceBet{}
	}

	// 旧コマンドの単勝と同じ馬の複勝を増額・減額する。改券前のIDでは再購入できない。
	horse := card.Entries[0].HorseID
	_, err = finance.Purchase(ctx, usecase.FinanceBet{User: user, RaceID: card.ID, Interaction: request(), HorseID: horse, Stake: 200})
	mustFinance(t, err)
	stale := place(horse, 50, 0)
	stale.ExpectedRuleVersion = "unknown"
	_, err = finance.PurchaseStandard(ctx, stale)
	expectFinance(t, err, usecase.ErrFinanceConflict)
	absent := place(horse, 50, 0)
	absent.Selection = []int{999}
	_, err = finance.PurchaseStandard(ctx, absent)
	expectFinance(t, err, usecase.ErrInvalidBet)
	first, err := finance.PurchaseStandard(ctx, place(horse, 50, 0))
	mustFinance(t, err)
	add := place(horse, 100, first.Ticket.ID)
	increased, err := finance.PurchaseStandard(ctx, add)
	mustFinance(t, err)
	retry, err := finance.PurchaseStandard(ctx, add)
	mustFinance(t, err)
	if !retry.Replay || retry.Ticket.ID != increased.Ticket.ID || retry.Ticket.Stake != 150 {
		t.Fatalf("増額再送: %+v", retry)
	}
	_, err = finance.PurchaseStandard(ctx, place(horse, 10, first.Ticket.ID))
	expectFinance(t, err, usecase.ErrFinanceConflict)
	active, err := finance.ChangeStandard(ctx, place(horse, 100, increased.Ticket.ID))
	mustFinance(t, err)
	// 着順を事前に参照せず全頭へ100ずつ。単勝を含めて上限ちょうど。
	for _, entry := range card.Entries[1:] {
		_, err = finance.PurchaseStandard(ctx, place(entry.HorseID, 100, 0))
		mustFinance(t, err)
	}
	_, err = finance.PurchaseStandard(ctx, place(horse, 10, active.Ticket.ID))
	expectFinance(t, err, usecase.ErrInvalidBet)
	before, err := finance.Audit(ctx)
	mustFinance(t, err)
	if before.OpenTickets != 9 {
		t.Fatalf("改券後の拘束: %+v", before)
	}
	clock.set(card.Cutoff)
	_, err = finance.CancelStandard(ctx, card.ID, user, request(), active.Ticket.ID)
	expectFinance(t, err, usecase.ErrBettingClosed)
	_, err = finance.Close(ctx, card.ID)
	mustFinance(t, err)
	clock.set(card.Scheduled)
	_, err = finance.Start(ctx, card.ID)
	mustFinance(t, err)
	result, err := finance.ConfirmResult(ctx, card.ID)
	mustFinance(t, err)

	// 2つの処理が同時に精算を試みても、各最終券には終端仕訳が1件ずつだけ残る。
	done, start := make(chan error, 2), make(chan struct{})
	for range 2 {
		go func(id string) {
			<-start
			_, err := finance.SettleRace(ctx, id)
			done <- err
		}(card.ID)
	}
	close(start)
	a, b := <-done, <-done
	mustFinance(t, a)
	mustFinance(t, b)
	settled, err := read.SettlementForRace(ctx, card.ID)
	mustFinance(t, err)
	if len(settled.Owners) != 1 || len(settled.Owners[0].Tickets) != 9 || settled.Owners[0].Stake != 1000 {
		t.Fatalf("精算対象: %+v", settled.Owners)
	}
	var gross int64
	places := 0
	for _, ticket := range settled.Owners[0].Tickets {
		won := result.Result.Finish[0].HorseID == ticket.HorseID
		if ticket.Kind == racing.TicketPlace {
			won = won || result.Result.Finish[1].HorseID == ticket.HorseID || result.Result.Finish[2].HorseID == ticket.HorseID
			if won {
				places++
			}
		}
		if won {
			gross += ticket.Stake * int64(ticket.OddsTenths) / 10
			if ticket.Status != usecase.TicketWon {
				t.Fatalf("的中: %+v", ticket)
			}
		} else if ticket.Status != usecase.TicketLost || ticket.Payout != 0 {
			t.Fatalf("失券: %+v", ticket)
		}
	}
	account, err := finance.Account(ctx, user)
	mustFinance(t, err)
	if places != 3 || gross != settled.Owners[0].Payout || account.Balance != (fgb.Balances{Available: gross}) {
		t.Fatalf("複勝的中%d枚、払戻%d、残高%+v", places, gross, account.Balance)
	}

	card, err = finance.Open(ctx, "2027-01-04/02")
	mustFinance(t, err)
	buy := func(i int) int64 {
		t.Helper()
		x, err := finance.PurchaseStandard(ctx, place(card.Entries[i].HorseID, 20, 0))
		mustFinance(t, err)
		return x.Ticket.ID
	}
	one, two := buy(0), buy(1)
	_, err = finance.CancelStandard(ctx, card.ID, user, request(), one)
	mustFinance(t, err)
	three := buy(0)
	_, err = finance.CancelAll(ctx, card.ID, user, request(), []int64{two, three})
	mustFinance(t, err)
	buy(0)
	buy(1)
	_, err = finance.CancelRace(ctx, card.ID, "試験中止")
	mustFinance(t, err)
	_, err = finance.SettleRace(ctx, card.ID)
	mustFinance(t, err)
	refund, err := read.SettlementForRace(ctx, card.ID)
	mustFinance(t, err)
	if len(refund.Owners) != 1 || len(refund.Owners[0].Tickets) != 2 || refund.Owners[0].Payout != 40 || refund.Owners[0].Net != 0 {
		t.Fatalf("手動取消を含めず、中止時の全有効券だけを返還: %+v", refund.Owners)
	}
	for _, ticket := range refund.Owners[0].Tickets {
		if ticket.Status != usecase.TicketRefunded {
			t.Fatalf("中止を的中扱い: %+v", ticket)
		}
	}
	after, err := finance.Account(ctx, user)
	mustFinance(t, err)
	audit, err := finance.Audit(ctx)
	mustFinance(t, err)
	if after.Balance != account.Balance || audit.OpenTickets != 0 {
		t.Fatalf("中止返還後: %+v %+v", after.Balance, audit)
	}
	clock.set(week.AddDate(0, 0, 7))
	summary, err := read.Weekly(ctx, user)
	mustFinance(t, err)
	if own := summary.OwnFinance; own == nil || own.Races != 1 || own.Bets != 9 || own.Stake != 1000 || own.Payout != gross {
		t.Fatalf("取消・改券前・中止返還は週報の成立券に含めない: %+v", own)
	}
	t.Logf("複勝3/8枚的中、単勝と合算 %d F$払戻、中止返還40 F$。監査: %+v", gross, audit)
}
