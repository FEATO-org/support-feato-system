package infrastructure

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

func TestRacingP4MariaDB(t *testing.T) {
	dsn := os.Getenv("SFS_RACING_P4_TEST_DSN")
	if dsn == "" {
		t.Skip("set SFS_RACING_P4_TEST_DSN to an empty isolated schema")
	}
	ctx := t.Context()
	db, err := sql.Open("mysql", dsn)
	mustFinance(t, err)
	defer db.Close()
	base := NewRacingRepository(db)
	financeRepo, readRepo := NewRacingFinanceRepository(db), NewRacingReadRepository(db)
	financeRepo.fixtureUnmanaged = true
	week := racing.WeekStart(time.Date(2026, 1, 5, 3, 0, 0, 0, time.UTC))
	now := week
	clock := func(context.Context, *sql.Tx) (time.Time, error) { return now.UTC(), nil }
	financeRepo.clock, readRepo.clock = clock, clock
	f, read := usecase.NewRacingFinance(financeRepo), usecase.NewRacingRead(readRepo)
	master, err := racing.GenerateMasterVersion(7301, racing.V9MasterVersion)
	mustFinance(t, err)
	mustFinance(t, base.Initialize(ctx, master))
	schedule, err := racing.GenerateScheduleVersion(ctx, master, week, 100, nil, racing.OptimizedScheduleVersion, nil)
	mustFinance(t, err)
	mustFinance(t, base.Confirm(ctx, schedule, time.Time{}))
	id := usecase.FinanceRaceID(week.Format("2006-01-02"), 1)
	card, err := read.Next(ctx)
	mustFinance(t, err)
	if card.ID != id || len(card.Entries) < 4 || card.Entries[0].OddsTenths != 0 || card.State != "Scheduled" {
		t.Fatalf("unopened card %+v", card)
	}
	const user1 = "909000001"
	const user2 = "909000002"
	mustFinance(t, f.Join(ctx, user1, "100", usecase.FGBConsentVersion))
	mustFinance(t, f.Join(ctx, user2, "101", usecase.FGBConsentVersion))
	// 旧版で同意済みの1人と撤回済みの1人。版や旧同意表を移行しなくても両者が復帰する。
	_, err = db.ExecContext(ctx, "INSERT INTO fgb_ranking_consents (discord_id,alias,granted_us) VALUES (?, 'HorseFan', ?)", user1, now.UnixMicro())
	mustFinance(t, err)
	_, err = db.ExecContext(ctx, "UPDATE fgb_accounts SET consent_version='2' WHERE discord_id IN (?,?)", user1, user2)
	mustFinance(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO fgb_receipts (operation_key,fingerprint,response,created_us) VALUES
        ('interaction:110',SHA2(CONCAT('ranking:',?,':'),256),'null',?),
        ('interaction:111',SHA2(CONCAT('participation:',?,':true'),256),'null',?)`, user2, now.UnixMicro(), user1, now.UnixMicro())
	mustFinance(t, err)
	expectFinance(t, f.Join(ctx, user2, "110", usecase.FGBConsentVersion), usecase.ErrFinanceConflict)
	expectFinance(t, f.Join(ctx, user1, "111", usecase.FGBConsentVersion), usecase.ErrFinanceConflict)
	expectFinance(t, f.Join(ctx, user1, "121", "2"), usecase.ErrParticipation)
	ranks, err := read.FGRanking(ctx, false)
	mustFinance(t, err)
	if len(ranks) != 2 || ranks[0].User != user1 || ranks[1].User != user2 || ranks[0].Rank != 1 || ranks[1].Rank != 1 || ranks[1].NetWorth != 1000 {
		t.Fatal(ranks)
	}
	opened, err := f.Open(ctx, id)
	mustFinance(t, err)
	card, err = read.Card(ctx, id)
	mustFinance(t, err)
	raw, err := json.Marshal(card)
	mustFinance(t, err)
	for _, field := range []string{"Seed", "Condition", "Rating", "Probability", "Ability", "Challenge"} {
		if strings.Contains(string(raw), field) {
			t.Fatalf("leaked private field %s", field)
		}
	}
	entry := opened.Entries[0]
	_, err = read.BetPreview(ctx, user1, "buy", entry.Number, 30)
	expectFinance(t, err, usecase.ErrParticipation)
	_, err = f.Purchase(ctx, usecase.FinanceBet{User: user1, RaceID: id, HorseID: entry.HorseID, Stake: 30, Interaction: "121"})
	expectFinance(t, err, usecase.ErrParticipation)
	for range 2 {
		mustFinance(t, f.Join(ctx, user1, "122", usecase.FGBConsentVersion))
	}
	current, err := read.Account(ctx, user1)
	mustFinance(t, err)
	if current.ConsentVersion != "3" || current.Balance.Available != 1000 {
		t.Fatalf("unexpected renewal: %+v", current)
	}
	preview, err := read.BetPreview(ctx, user1, "buy", entry.Number, 30)
	mustFinance(t, err)
	if preview.Entry.HorseID != entry.HorseID || preview.Payout != int64(3*entry.OddsTenths) {
		t.Fatal(preview)
	}
	ticket, err := f.Purchase(ctx, usecase.FinanceBet{User: user1, RaceID: id, HorseID: entry.HorseID, Stake: 30, Interaction: "112"})
	mustFinance(t, err)
	change := usecase.FinanceBet{User: user1, RaceID: id, HorseID: opened.Entries[1].HorseID, Stake: 50, Interaction: "113", ExpectedTicketID: ticket.Ticket.ID}
	changed, err := f.Change(ctx, change)
	mustFinance(t, err)
	replay, err := f.Change(ctx, change)
	mustFinance(t, err)
	if !replay.Replay || replay.Ticket.ID != changed.Ticket.ID {
		t.Fatal("incorrect replay")
	}
	// 運用切替時点で発券済み。旧同意のまま変更は不可だが、締切前の取消は維持する。
	_, err = db.ExecContext(ctx, "UPDATE fgb_accounts SET consent_version='2' WHERE discord_id=?", user1)
	mustFinance(t, err)
	change.Interaction, change.ExpectedTicketID = "123", changed.Ticket.ID
	_, err = f.Change(ctx, change)
	expectFinance(t, err, usecase.ErrParticipation)
	_, err = f.CancelConfirmedTicket(ctx, id, user1, "114", ticket.Ticket.ID)
	expectFinance(t, err, usecase.ErrFinanceConflict)
	_, err = f.CancelConfirmedTicket(ctx, id, user1, "115", changed.Ticket.ID)
	mustFinance(t, err)
	mustFinance(t, f.Join(ctx, user1, "124", usecase.FGBConsentVersion))
	_, err = f.Purchase(ctx, usecase.FinanceBet{User: user1, RaceID: id, HorseID: entry.HorseID, Stake: 20, Interaction: "116"})
	mustFinance(t, err)
	history, err := read.Tickets(ctx, user1, 0)
	mustFinance(t, err)
	if len(history.Rows) != 3 || history.Rows[0].Status != usecase.TicketOpen || history.Rows[1].Status != usecase.TicketCancelled || history.Rows[2].Status != usecase.TicketReplaced {
		t.Fatal(history)
	}
	other, err := read.Tickets(ctx, user2, 0)
	mustFinance(t, err)
	if len(other.Rows) != 0 {
		t.Fatal("cross-account ticket disclosure")
	}
	now = opened.Cutoff
	_, err = read.BetPreview(ctx, user1, "buy", entry.Number, 30)
	expectFinance(t, err, usecase.ErrBettingClosed)
	_, err = db.ExecContext(ctx, "UPDATE fgb_accounts SET consent_version='2' WHERE discord_id=?", user1)
	mustFinance(t, err)
	_, err = f.Close(ctx, id)
	mustFinance(t, err)
	now = opened.Scheduled
	_, err = f.Start(ctx, id)
	mustFinance(t, err)
	result, err := f.ConfirmResult(ctx, id)
	mustFinance(t, err)
	trial, err := read.TrialReport(ctx, usecase.RacingPeriod{}, false)
	mustFinance(t, err)
	if trial.Completed != 0 || trial.AwaitingSettlement != 1 || trial.UniformRaceROI != nil {
		t.Fatalf("pending aggregate %+v", trial)
	}
	_, err = f.SettleRace(ctx, id)
	mustFinance(t, err)
	now = now.Add(time.Minute)
	trial, err = read.TrialReport(ctx, usecase.RacingPeriod{}, false)
	mustFinance(t, err)
	winner := result.Result.Finish[0].HorseID
	var winnerOdds int
	for _, e := range opened.Entries {
		if e.HorseID == winner {
			winnerOdds = e.OddsTenths
		}
	}
	wantRandom := float64(winnerOdds) / 10 / float64(len(opened.Entries))
	wantPayout := int64(0)
	if entry.HorseID == winner {
		wantPayout = int64(2 * entry.OddsTenths)
	}
	if trial.Completed != 1 || trial.Starts != len(opened.Entries) || trial.Trading["all"].Bets != 1 ||
		trial.Trading["all"].Stake != 20 || trial.Trading["all"].Payout != wantPayout || trial.UniformRaceROI == nil ||
		math.Abs(*trial.UniformRaceROI-wantRandom) > 1e-12 {
		t.Fatalf("settled aggregate %+v", trial)
	}
	report, err := json.Marshal(&trial)
	mustFinance(t, err)
	if strings.Contains(string(report), user1) || !strings.Contains(string(report), "\"Initial\":2000") {
		t.Fatalf("aggregate JSON %s", report)
	}
	profile, err := read.Profile(ctx, entry.HorseID, false)
	mustFinance(t, err)
	if profile.Total.Starts != 1 || len(profile.Recent) != 1 {
		t.Fatal(profile)
	}
	mustFinance(t, f.Leave(ctx, user1, "117"))
	ranks, err = read.FGRanking(ctx, false)
	mustFinance(t, err)
	if len(ranks) != 1 || ranks[0].User != user2 {
		t.Fatal("left account still visible", ranks)
	}
	mustFinance(t, f.Join(ctx, user1, "118", usecase.FGBConsentVersion))
	ranks, err = read.FGRanking(ctx, false)
	mustFinance(t, err)
	if len(ranks) != 2 {
		t.Fatal("rejoined participant missing", ranks)
	}
	var alias string
	mustFinance(t, db.QueryRowContext(ctx, "SELECT alias FROM fgb_ranking_consents WHERE discord_id=?", user1).Scan(&alias))
	if alias != "HorseFan" {
		t.Fatal("legacy alias was changed")
	}
	now = week.AddDate(0, 0, 7).Add(time.Minute)
	pub, err := read.Weekly(ctx, "")
	mustFinance(t, err)
	if pub.Completed != 1 || pub.PublicFinance != nil || pub.OwnBank != nil {
		t.Fatal("small cohort exposed")
	}
	personal, err := read.Weekly(ctx, user1)
	mustFinance(t, err)
	if personal.OwnFinance == nil || personal.OwnFinance.Bets != 1 || personal.OwnBank == nil || personal.OwnBank.Initial.Int64() != 1000 {
		t.Fatalf("private report %+v", personal)
	}
	now = week.AddDate(0, 0, 30)
	dormant, err := read.Account(ctx, user2)
	mustFinance(t, err)
	ranks, err = read.FGRanking(ctx, false)
	mustFinance(t, err)
	if dormant.Active(now) || dormant.ConsentVersion != "2" || len(ranks) != 2 {
		t.Fatal("dormant account changed or missing", dormant, ranks)
	}
	audit, err := f.Audit(ctx)
	mustFinance(t, err)
	if audit.BalanceMismatches != 0 || audit.HeldMismatches != 0 || audit.SettlementMismatches != 0 {
		t.Fatal(audit)
	}
}
