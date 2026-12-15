package infrastructure

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"net"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/go-sql-driver/mysql"
)

type lostCommitResponse struct {
	usecase.RacingFinanceStore
}

func (s lostCommitResponse) Transact(ctx context.Context, work func(usecase.RacingFinanceTx) error) error {
	if err := s.RacingFinanceStore.Transact(ctx, work); err != nil {
		return err
	}
	return errFinanceFault
}

func TestStandardRacingSettlementMariaDB(t *testing.T) {
	dsn := os.Getenv("SFS_RACING_STANDARD_TEST_DSN")
	if dsn == "" {
		t.Skip("set SFS_RACING_STANDARD_TEST_DSN to an empty, disposable schema")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal("invalid isolated standard test DSN")
	}
	host, _, err := net.SplitHostPort(cfg.Addr)
	if err != nil || (host != "127.0.0.1" && host != "localhost" && host != "::1") ||
		!strings.HasPrefix(cfg.DBName, "sfs_racing_standard_") {
		t.Fatal("standard test DSN must point to a local sfs_racing_standard_ schema")
	}
	ctx := t.Context()
	// MariaDB 11.8 の utf8mb4 接続では、無指定の CAST(... AS CHAR) と
	// 台帳の ascii_bin を比較すると Error 1267 になる。既定の照合順序で回帰を検出する。
	mustFinance(t, cfg.Apply(mysql.Charset("utf8mb4", "")))
	db, err := sql.Open("mysql", cfg.FormatDSN())
	mustFinance(t, err)
	defer db.Close()
	base := NewRacingRepository(db)
	store := NewRacingFinanceRepository(db)
	store.fixtureUnmanaged = true
	store.standardManifest = []racing.StandardRelease{{Profile: racing.StandardProfileR2C,
		Digest: racing.StandardProfileDigest(racing.StandardProfileR2C), State: racing.StandardApproved,
		Default: true, Place: true, Quinella: true, Exacta: true, PredictionEvidence: "isolated fixture"}}
	now := racing.WeekStart(time.Date(2027, 1, 4, 12, 0, 0, 0, time.UTC))
	store.clock = func(context.Context, *sql.Tx) (time.Time, error) { return now.UTC(), nil }
	readRepo := NewRacingReadRepository(db)
	readRepo.clock = store.clock
	service, read := usecase.NewRacingFinanceWithSeedSource(store, true, func() (int64, error) { return 555, nil }), usecase.NewRacingRead(readRepo)
	master, err := racing.GenerateMasterVersion(7301, racing.V9MasterVersion)
	mustFinance(t, err)
	mustFinance(t, base.Initialize(ctx, master))
	schedule, err := racing.GenerateScheduleVersion(ctx, master, now, 105, nil, racing.OptimizedScheduleVersion, nil)
	mustFinance(t, err)
	mustFinance(t, base.Confirm(ctx, schedule, time.Time{}))
	_, err = db.ExecContext(ctx, `INSERT INTO racing_settings
		(id,guild_id,channel_id,role_id,notifications,role_sync,revision,updated_us) VALUES (1,'999','','',0,0,1,1)`)
	mustFinance(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO racing_operations(id,first_week,activated_us) VALUES (1,?,?)`,
		now.Format("2006-01-02"), now.UnixMicro())
	mustFinance(t, err)
	const user, other = "911", "912"
	mustFinance(t, service.Join(ctx, user, "801", usecase.FGBConsentVersion))
	mustFinance(t, service.Join(ctx, other, "802", usecase.FGBConsentVersion))
	raceID := usecase.FinanceRaceID(now.Format("2006-01-02"), 1)
	_, err = db.ExecContext(ctx, `INSERT INTO racing_standard_sales (id,multi_win,place_enabled,quinella_enabled,exacta_enabled)
		VALUES (1,1,1,1,1)`)
	mustFinance(t, err)
	_, err = service.Open(ctx, raceID)
	expectFinance(t, err, usecase.ErrFinanceState)
	profile := racing.StandardProfileR2C
	digest := racing.StandardProfileDigest(profile)
	_, err = db.ExecContext(ctx, `INSERT INTO racing_standard_profile_approvals
		(profile_id,profile_digest,guild_id,actor_id,interaction_id,approved_us) VALUES (?,?,'999','911','807',?)`,
		profile, digest, now.UnixMicro())
	mustFinance(t, err)
	_, err = db.ExecContext(ctx, `UPDATE racing_standard_sales SET profile_id=?,profile_digest=? WHERE id=1`, profile, digest)
	mustFinance(t, err)
	openStarted := time.Now()
	card, err := service.Open(ctx, raceID)
	mustFinance(t, err)
	t.Logf("freeze and save: %s", time.Since(openStarted))
	if card.Standard == nil || len(card.Standard.Rules) != 4 || !card.Standard.Multi || card.PurchaseLimit() != 1000 {
		t.Fatalf("unexpected frozen sale contract: %+v", card)
	}
	var frozen usecase.FinanceRace
	mustFinance(t, store.Transact(ctx, func(tx usecase.RacingFinanceTx) error {
		var err error
		frozen, err = tx.Race(raceID)
		return err
	}))
	result, err := racing.RunRace(*frozen.Input)
	mustFinance(t, err)
	first, second := result.Finish[0].HorseID, result.Finish[1].HorseID
	_, err = db.ExecContext(ctx, "DELETE FROM racing_standard_sales WHERE id=1")
	mustFinance(t, err)
	reopened, err := service.Open(ctx, raceID)
	mustFinance(t, err)
	if !reflect.DeepEqual(reopened, card) {
		t.Fatal("new sales settings changed the frozen race")
	}
	legacy := usecase.FinanceBet{User: user, RaceID: raceID, Interaction: "803", HorseID: first, Stake: 100}
	legacyFingerprint := sha256.Sum256([]byte(fmt.Sprintf("purchase:%s:%s:%d:100", user, raceID, first)))
	mustFinance(t, store.Transact(ctx, func(tx usecase.RacingFinanceTx) error {
		return tx.InsertReceipt(usecase.FinanceReceipt{Key: "interaction:803", Fingerprint: fmt.Sprintf("%x", legacyFingerprint),
			Response: []byte(fmt.Sprintf(`{"ID":42,"RaceID":%q,"User":%q,"HorseID":%d,"OddsTenths":20,"Stake":100,"Status":"open"}`,
				raceID, user, first)), At: tx.Now()})
	}))
	legacyReplay, err := service.Purchase(ctx, legacy)
	mustFinance(t, err)
	if !legacyReplay.Replay || legacyReplay.Ticket.ID != 42 || legacyReplay.Ticket.Kind != "" {
		t.Fatalf("unexpected legacy receipt: %+v", legacyReplay)
	}
	request := 9000
	bet := func(user string, kind racing.StandardKind, amount int64, ids ...int) usecase.FinanceBet {
		t.Helper()
		_, key, err := racing.NormalizeStandardSelection(kind, ids)
		mustFinance(t, err)
		rule, odds, ok := frozen.Odds.StandardQuote(kind, key)
		if !ok {
			t.Fatalf("could not quote %s %v", kind, ids)
		}
		request++
		return usecase.FinanceBet{User: user, RaceID: raceID, Interaction: strconv.Itoa(request), Stake: amount,
			Kind: kind, Selection: ids, ExpectedOddsVersion: rule.ModelVersion, ExpectedRuleVersion: rule.Version, ExpectedOddsTenths: odds}
	}
	purchaseStarted := time.Now()
	firstBet := bet(user, racing.TicketWin, 100, first)
	lostResponse := usecase.NewRacingFinance(lostCommitResponse{store})
	_, err = lostResponse.PurchaseStandard(ctx, firstBet)
	expectFinance(t, err, errFinanceFault)
	win, err := service.PurchaseStandard(ctx, firstBet)
	mustFinance(t, err)
	t.Logf("purchase including committed retry: %s", time.Since(purchaseStarted))
	if !win.Replay {
		t.Fatal("ticket write was not replayed after a lost commit response")
	}
	_, err = service.Purchase(ctx, usecase.FinanceBet{User: user, RaceID: raceID, Interaction: firstBet.Interaction, HorseID: first, Stake: 100})
	expectFinance(t, err, usecase.ErrFinanceConflict)
	// 同じ馬連を逆順で同時に購入する。初回・増額とも、古い確認からの
	// 2件目は拒否し、後続の全券監査で二重拘束や孤立した仕訳も検出する。
	compete := func(stake, expectedID int64) usecase.FinanceBetReceipt {
		t.Helper()
		type outcome struct {
			receipt usecase.FinanceBetReceipt
			err     error
		}
		start, done := make(chan struct{}), make(chan outcome, 2)
		for _, purchase := range []usecase.FinanceBet{
			bet(user, racing.TicketQuinella, stake, first, second),
			bet(user, racing.TicketQuinella, stake, second, first),
		} {
			purchase.ExpectedTicketID = expectedID
			go func() {
				<-start
				receipt, err := service.PurchaseStandard(ctx, purchase)
				done <- outcome{receipt, err}
			}()
		}
		close(start)
		accepted, rejected := <-done, <-done
		if accepted.err != nil {
			accepted, rejected = rejected, accepted
		}
		mustFinance(t, accepted.err)
		expectFinance(t, rejected.err, usecase.ErrFinanceConflict)
		return accepted.receipt
	}
	pair := compete(100, 0)
	activeIDs := []int64{win.Ticket.ID, pair.Ticket.ID}
	for _, placed := range []usecase.FinanceBet{
		bet(user, racing.TicketPlace, 10, first), bet(user, racing.TicketPlace, 10, second),
		bet(user, racing.TicketExacta, 50, first, second),
	} {
		ticket, err := service.PurchaseStandard(ctx, placed)
		mustFinance(t, err)
		activeIDs = append(activeIDs, ticket.Ticket.ID)
	}
	reverse := bet(user, racing.TicketExacta, 10, second, first)
	reverseTicket, err := service.PurchaseStandard(ctx, reverse)
	mustFinance(t, err)
	_, err = service.CancelAll(ctx, raceID, user, "879", activeIDs)
	expectFinance(t, err, usecase.ErrFinanceConflict)
	_, err = service.CancelStandard(ctx, raceID, other, "880", reverseTicket.Ticket.ID)
	expectFinance(t, err, usecase.ErrFinanceConflict)
	_, err = service.CancelStandard(ctx, raceID, user, "881", reverseTicket.Ticket.ID)
	mustFinance(t, err)
	added := compete(730, pair.Ticket.ID)
	if added.Ticket.Stake != 830 || added.Ticket.ID == pair.Ticket.ID || added.Ticket.HorseID != 0 {
		t.Fatalf("bad replacement: %+v", added)
	}
	_, err = service.CancelAll(ctx, raceID, user, "887", activeIDs)
	expectFinance(t, err, usecase.ErrFinanceConflict)
	_, err = service.PurchaseStandard(ctx, bet(user, racing.TicketExacta, 10, second, first))
	expectFinance(t, err, usecase.ErrInvalidBet)
	_, err = service.CancelTicket(ctx, raceID, user, "882")
	expectFinance(t, err, usecase.ErrFinanceConflict)
	view, err := read.TicketManagement(ctx, user, raceID)
	mustFinance(t, err)
	if len(view.Tickets) != 5 || view.Total != 1000 || view.Additional != 0 {
		t.Fatalf("bad management view: %+v", view)
	}
	_, err = read.TicketForRace(ctx, user, raceID)
	expectFinance(t, err, usecase.ErrFinanceConflict)
	for _, otherBet := range []usecase.FinanceBet{bet(other, racing.TicketWin, 10, first), bet(other, racing.TicketExacta, 10, first, second)} {
		_, err := service.PurchaseStandard(ctx, otherBet)
		mustFinance(t, err)
	}
	otherView, err := read.TicketManagement(ctx, other, raceID)
	mustFinance(t, err)
	cancelIDs := []int64{otherView.Tickets[1].ID, otherView.Tickets[0].ID}
	cancelled, err := service.CancelAll(ctx, raceID, other, "883", cancelIDs)
	mustFinance(t, err)
	replayed, err := service.CancelAll(ctx, raceID, other, "883", []int64{cancelIDs[1], cancelIDs[0]})
	mustFinance(t, err)
	if !replayed.Replay || !reflect.DeepEqual(replayed.Tickets, cancelled.Tickets) {
		t.Fatalf("cancel-all replay: %+v", replayed)
	}
	otherAccount, err := service.Account(ctx, other)
	mustFinance(t, err)
	if otherAccount.Balance != (fgb.Balances{Available: 1000}) {
		t.Fatalf("unexpected account after whole-race cancellation: %+v", otherAccount)
	}

	one, err := service.PurchaseStandard(ctx, bet(other, racing.TicketWin, 1000, first))
	mustFinance(t, err)
	if one.Ticket.Stake != 1000 {
		t.Fatalf("single 1000 F$ ticket: %+v", one)
	}
	_, err = service.PurchaseStandard(ctx, bet(other, racing.TicketWin, 10, second))
	expectFinance(t, err, usecase.ErrInvalidBet)
	_, err = service.CancelStandard(ctx, raceID, other, "886", one.Ticket.ID)
	mustFinance(t, err)

	for _, seats := range []int{1, 5, 20} {
		type operation struct {
			bet    usecase.FinanceBet
			cancel string
		}
		ops := make([]operation, seats)
		for i := range ops {
			player := strconv.Itoa(50000 + 100*seats + i)
			id := strconv.Itoa(60000 + 100*seats + i)
			mustFinance(t, service.Join(ctx, player, id, usecase.FGBConsentVersion))
			ops[i] = operation{bet(player, racing.TicketWin, 10, first), strconv.Itoa(70000 + 100*seats + i)}
		}
		type outcome struct {
			duration time.Duration
			err      error
		}
		start := make(chan struct{})
		outcomes := make(chan outcome, seats)
		for _, job := range ops {
			go func() {
				<-start
				started := time.Now()
				placed, err := service.PurchaseStandard(ctx, job.bet)
				if err == nil {
					_, err = service.CancelStandard(ctx, raceID, job.bet.User, job.cancel, placed.Ticket.ID)
				}
				outcomes <- outcome{time.Since(started), err}
			}()
		}
		elapsed := time.Now()
		close(start)
		durations := make([]time.Duration, 0, seats)
		for range seats {
			result := <-outcomes
			mustFinance(t, result.err)
			durations = append(durations, result.duration)
		}
		slices.Sort(durations)
		t.Logf("parallel purchase+cancel users=%d wall=%s p50=%s p95=%s p99=%s", seats, time.Since(elapsed),
			durations[(seats*50+99)/100-1], durations[(seats*95+99)/100-1], durations[(seats*99+99)/100-1])
	}

	if len(card.Standard.Prices) != 100 {
		t.Fatalf("8 starters should expose 100 combinations, got %d", len(card.Standard.Prices))
	}
	var allIDs []int64
	fillStarted := time.Now()
	purchaseDurations := make([]time.Duration, 0, 100)
	for _, price := range card.Standard.Prices {
		purchaseStarted := time.Now()
		placed, err := service.PurchaseStandard(ctx, bet(other, price.Kind, 10, price.Selection...))
		mustFinance(t, err)
		allIDs = append(allIDs, placed.Ticket.ID)
		purchaseDurations = append(purchaseDurations, time.Since(purchaseStarted))
	}
	t.Logf("100 serial purchases: %s", time.Since(fillStarted))
	slices.Sort(purchaseDurations)
	t.Logf("100 purchases p50/p95/p99: %s / %s / %s", purchaseDurations[49], purchaseDurations[94], purchaseDurations[98])
	listStarted := time.Now()
	full, err := read.TicketManagement(ctx, other, raceID)
	mustFinance(t, err)
	if len(full.Tickets) != 100 || full.Total != 1000 {
		t.Fatalf("100-ticket view: count=%d total=%d", len(full.Tickets), full.Total)
	}
	t.Logf("list 100 tickets: %s", time.Since(listStarted))
	openAudit, err := service.Audit(ctx)
	mustFinance(t, err)
	if openAudit.OpenTickets != 105 {
		t.Fatalf("有効券は100枚と5枚の合計105枚のはず: %+v", openAudit)
	}
	startCancel := time.Now()
	_, err = service.CancelAll(ctx, raceID, other, "885", allIDs)
	mustFinance(t, err)
	t.Logf("cancel 100 tickets: %s", time.Since(startCancel))

	pendingROI, err := read.FGRanking(ctx, true)
	mustFinance(t, err)
	if len(pendingROI) != 0 {
		t.Fatal("unsettled or cancelled bets counted", pendingROI)
	}
	now = card.Cutoff
	_, err = service.CancelStandard(ctx, raceID, user, "884", win.Ticket.ID)
	expectFinance(t, err, usecase.ErrBettingClosed)
	closedView, err := read.TicketManagement(ctx, user, raceID)
	mustFinance(t, err)
	if closedView.Card.State != usecase.BettingClosed {
		t.Fatalf("management shows stale open state: %s", closedView.Card.State)
	}
	_, err = service.Close(ctx, raceID)
	mustFinance(t, err)
	now = card.Scheduled
	_, err = service.Start(ctx, raceID)
	mustFinance(t, err)
	_, err = service.ConfirmResult(ctx, raceID)
	mustFinance(t, err)
	_, err = db.ExecContext(ctx, "UPDATE fgb_accounts SET held=1010 WHERE discord_id=?", user)
	mustFinance(t, err)
	_, err = service.SettleRace(ctx, raceID)
	expectFinance(t, err, usecase.ErrFinanceInvariant)
	unchanged, err := service.Race(ctx, raceID)
	mustFinance(t, err)
	if unchanged.State != usecase.ResultConfirmed {
		t.Fatalf("inconsistent account was marked settled: %s", unchanged.State)
	}
	_, err = db.ExecContext(ctx, "UPDATE fgb_accounts SET held=1000 WHERE discord_id=?", user)
	mustFinance(t, err)
	_, err = db.ExecContext(ctx, "UPDATE fgb_ledger SET available_delta=0 WHERE kind='release' AND reference_id=?", reverseTicket.Ticket.ID)
	mustFinance(t, err)
	_, err = service.SettleRace(ctx, raceID)
	expectFinance(t, err, usecase.ErrFinanceInvariant)
	_, err = db.ExecContext(ctx, "UPDATE fgb_ledger SET available_delta=10 WHERE kind='release' AND reference_id=?", reverseTicket.Ticket.ID)
	mustFinance(t, err)
	broken := usecase.NewRacingFinance(interruptedFinanceStore{RacingFinanceStore: store, failKind: "settlement"})
	_, err = broken.SettleRace(ctx, raceID)
	expectFinance(t, err, errFinanceFault)
	pre, err := service.Account(ctx, user)
	mustFinance(t, err)
	if pre.Balance != (fgb.Balances{Held: 1000}) {
		t.Fatalf("partial settlement committed: %+v", pre)
	}
	settleStarted := time.Now()
	for range 2 {
		_, err = service.SettleRace(ctx, raceID)
		mustFinance(t, err)
	}
	t.Logf("settle five tickets and retry: %s", time.Since(settleStarted))
	settlement, err := read.SettlementForRace(ctx, raceID)
	mustFinance(t, err)
	if len(settlement.Owners) != 1 || len(settlement.Owners[0].Tickets) != 5 || settlement.Owners[0].Stake != 1000 {
		t.Fatalf("bad settlement projection: %+v", settlement)
	}
	var payout int64
	for _, ticket := range settlement.Owners[0].Tickets {
		if ticket.Status != usecase.TicketWon {
			t.Fatalf("expected all five tickets to win: %+v", ticket)
		}
		payout += ticket.Stake * int64(ticket.OddsTenths) / 10
	}
	after, err := service.Account(ctx, user)
	mustFinance(t, err)
	if settlement.Owners[0].Payout != payout || after.Balance != (fgb.Balances{Available: payout}) {
		t.Fatalf("gave wrong payout: settlement %+v, account %+v", settlement.Owners[0], after)
	}
	// 同一競走・4券種の最終5枚。増額前、取消、100枚全取消、冪等再送は数えない。
	ranked, err := read.FGRanking(ctx, true)
	mustFinance(t, err)
	if len(ranked) != 1 || ranked[0].User != user || ranked[0].Tickets != 5 || ranked[0].ROI == nil || *ranked[0].ROI != float64(payout)/1000 {
		t.Fatalf("mixed ROI %+v, payout %d", ranked, payout)
	}
	auditStarted := time.Now()
	audit, err := service.Audit(ctx)
	t.Logf("audit: %s", time.Since(auditStarted))
	if err != nil || audit.OpenTickets != 0 || audit.HeldMismatches != 0 || audit.BalanceMismatches != 0 || audit.SettlementMismatches != 0 {
		t.Fatalf("audit %+v, %v", audit, err)
	}

	// 金額も残高も変更せず、券IDだけを先頭ゼロ付きにする。数値への暗黙変換で
	// 参照を同一視せず、券側の仕訳欠落と台帳側の孤立を両方検知すること。
	for _, tc := range []struct {
		kind string
		id   int64
	}{
		{"reserve", added.Ticket.ID},
		{"release", reverseTicket.Ticket.ID},
		{"payout", added.Ticket.ID},
	} {
		t.Run("audit_reference_"+tc.kind, func(t *testing.T) {
			ref := strconv.FormatInt(tc.id, 10)
			const change = "UPDATE fgb_ledger SET reference_id=? WHERE kind=? AND reference_id=?"
			_, err := db.ExecContext(ctx, change, "0"+ref, tc.kind, ref)
			mustFinance(t, err)
			bad, auditErr := service.Audit(ctx)
			_, err = db.ExecContext(ctx, change, ref, tc.kind, "0"+ref)
			mustFinance(t, err)
			expectFinance(t, auditErr, usecase.ErrFinanceInvariant)
			if bad.SettlementMismatches != 2 || bad.BalanceMismatches != 0 || bad.HeldMismatches != 0 {
				t.Fatalf("誤った券参照の検知: %+v", bad)
			}
		})
	}
	restored, err := service.Audit(ctx)
	mustFinance(t, err)
	if restored != audit {
		t.Fatalf("券参照の復元後に監査結果が変化: %+v, want %+v", restored, audit)
	}
}

var _ usecase.RacingFinanceStore = lostCommitResponse{}
