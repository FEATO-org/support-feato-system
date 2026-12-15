package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

const (
	Win5Open      = "Open"
	Win5Closed    = "Closed"
	Win5Resolving = "Resolving"
	Win5Cancelled = "Cancelled"
	Win5Settled   = "Settled"
	Win5Refunded  = "Refunded"
)

func Win5ID(week string) string { return "W5/" + week }

func Win5Week(id string) (string, error) {
	week, ok := strings.CutPrefix(id, "W5/")
	if _, err := financeWeek(week); !ok || err != nil {
		return "", ErrFinanceState
	}
	return week, nil
}

// 検証用の明示的な採用境界。運用経路の登録は空。版・導入先・開始週・DMを別発売設定から継承しない。
type Win5Approval struct {
	GuildID, FromWeek, RuleVersion, PriceVersion string
	NotifyDM                                     bool
}

type Win5LegResult struct {
	ResultID, SHA string
	WinnerID      int
}

type Win5Event struct {
	ID, GuildID, ContractSHA, State, ResultID string
	Opened, SettledAt                         time.Time
	Book                                      racing.Win5Book
	NotifyDM                                  bool
	Results                                   [5]Win5LegResult
	planned                                   [5]racing.Race // 検証済み番組から復元。実入力を先に作成・永続化しない。
}

type Win5Ticket struct {
	ID                                                                     int64
	EventID, User, PriceVersion, RuleVersion, Status, ResultID, PurchaseID string
	Line                                                                   racing.Win5Line
	Stake, Payout                                                          int64
	OddsTenths                                                             int
	Created                                                                time.Time
}

type Win5Snapshot interface {
	Now() time.Time
	Schedule(string) (racing.Schedule, error)
	Race(string) (FinanceRace, error)
	Receipt(string) (FinanceReceipt, error)
	Win5Event(week string) (Win5Event, error)
	Win5Tickets(eventID, user string) ([]Win5Ticket, error)
	CheckWin5Journal(Win5Event, []Win5Ticket, string) error
}

type Win5Transactions interface {
	Win5Snapshot
	Win5Approval() (Win5Approval, error)
	InsertWin5Event(Win5Event) error
	AdvanceWin5(from, to Win5Event) error
	InsertWin5Ticket(Win5Ticket) (int64, error)
	FinishWin5Ticket(Win5Ticket) error
	CheckWin5Holds(user string) error
}

func win5Hash(value any) string {
	b, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return financeFingerprint(string(b))
}

func (e Win5Event) terminal() bool { return e.State == Win5Settled || e.State == Win5Refunded }

func (e Win5Event) binding() string {
	return win5Hash(struct {
		ID, GuildID string
		Opened      int64
		Book        racing.Win5Book
		DM          bool
	}{e.ID, e.GuildID, e.Opened.UnixMicro(), e.Book, e.NotifyDM})
}

func (e Win5Event) outcome() string {
	return win5Hash(struct {
		Contract, State string
		Results         [5]Win5LegResult
	}{e.ContractSHA, e.State, e.Results})
}

// 発売記録の片側欠落を「開催なし」に読み替えない。週を跨ぐ再試行も現在のマスターで再価格しない。
func loadWin5(tx Win5Snapshot, week string) (Win5Event, error) {
	e, err := tx.Win5Event(week)
	if err != nil && !errors.Is(err, ErrFinanceMissing) {
		return e, err
	}
	r, readErr := tx.Receipt("win5:open:" + week)
	if readErr != nil && !errors.Is(readErr, ErrFinanceMissing) {
		return e, readErr
	}
	if err != nil && readErr != nil {
		if _, endErr := tx.Receipt("win5:end:" + week); !errors.Is(endErr, ErrFinanceMissing) {
			if endErr != nil {
				return e, endErr
			}
			return e, ErrFinanceInvariant
		}
		return e, ErrFinanceMissing
	}
	b := e.Book
	if err != nil || readErr != nil || e.ID != Win5ID(week) || b.Week != week || !snowflake(e.GuildID) ||
		e.Opened.IsZero() || !e.Opened.Before(b.Cutoff()) || !e.Opened.Equal(r.At) || !racing.SupportsMasterVersion(b.MasterVersion) ||
		b.PriceVersion != racing.Win5PriceVersion || b.RuleVersion != racing.Win5RuleVersion || b.Limit != racing.Win5Limit ||
		b.MinTenths != racing.Win5MinTenths || b.MaxTenths != racing.Win5MaxTenths || e.ContractSHA == "" ||
		e.ContractSHA != e.binding() || r.Fingerprint != financeFingerprint(e.ContractSHA) || string(r.Response) != "null" {
		return e, ErrFinanceInvariant
	}
	switch e.State {
	case Win5Open, Win5Closed, Win5Resolving, Win5Cancelled:
		if e.ResultID != "" || !e.SettledAt.IsZero() {
			return e, ErrFinanceInvariant
		}
	case Win5Settled, Win5Refunded:
		if e.ResultID == "" || e.ResultID != e.outcome() || e.SettledAt.Before(e.Opened) {
			return e, ErrFinanceInvariant
		}
	default:
		return e, ErrFinanceInvariant
	}
	s, err := tx.Schedule(week)
	if err != nil {
		return e, win5Required(err)
	}
	digest, err := racing.Win5ScheduleSHA(s)
	if err != nil || digest != b.ScheduleSHA || s.Version != b.ScheduleVersion || racing.WeekStart(s.Week).Format(financeDate) != week {
		return e, ErrFinanceInvariant
	}
	copy(e.planned[:], s.Races[9:])
	for i, l := range b.Legs {
		r := e.planned[i]
		if l.RaceID != FinanceRaceID(week, i+10) || r.Cancelled || !l.Start.Equal(r.Start) || len(r.Entries) != len(l.Entries) || len(l.Entries) < 4 || len(l.Entries) > 8 {
			return e, ErrFinanceInvariant
		}
		for _, p := range r.Entries {
			if p.Number < 1 || p.Number > len(l.Entries) || l.Entries[p.Number-1].HorseID != p.HorseID {
				return e, ErrFinanceInvariant
			}
		}
	}
	return e, nil
}

func win5Required(err error) error {
	if errors.Is(err, ErrFinanceMissing) {
		return ErrFinanceInvariant
	}
	return err
}

func (a Win5Approval) allows(week, guild string) bool {
	_, err := financeWeek(a.FromWeek)
	return err == nil && week >= a.FromWeek && snowflake(guild) && guild == a.GuildID &&
		a.RuleVersion == racing.Win5RuleVersion && a.PriceVersion == racing.Win5PriceVersion
}

// 通常金融行を前倒ししない。管理開始後の通常発売週だけが候補で、締切以後は補作しない。
func openWin5(tx RacingFinanceTx, week string) error {
	a, err := tx.Win5Approval()
	if err != nil || !a.allows(week, a.GuildID) {
		return err
	}
	latest, err := tx.LatestRace()
	if errors.Is(err, ErrFinanceMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	if latest.Week != week || latest.Slot > 10 || latest.Slot == 10 && latest.State != BettingOpen {
		return nil
	}
	if _, err := tx.Receipt("weekly:" + week); err == nil {
		return ErrFinanceInvariant
	} else if !errors.Is(err, ErrFinanceMissing) {
		return err
	}
	s, err := tx.Schedule(week)
	if err != nil {
		return err
	}
	if len(s.Races) != 14 || !tx.Now().Before(s.Races[9].Start.Add(-5*time.Minute)) {
		return nil
	}
	for _, l := range s.Races[9:] {
		if l.Cancelled {
			return nil
		}
	}
	m, err := tx.Master()
	if err != nil {
		return err
	}
	b, err := racing.FreezeWin5(m, s)
	if err != nil || b.Week != week {
		return ErrFinanceInvariant
	}
	e := Win5Event{ID: Win5ID(week), GuildID: a.GuildID, Opened: tx.Now(), State: Win5Open, Book: b, NotifyDM: a.NotifyDM}
	copy(e.planned[:], s.Races[9:])
	e.ContractSHA = e.binding()
	next, err := win5Progress(tx, e)
	if err != nil || next.State != Win5Open {
		return err
	}
	if err = tx.InsertWin5Event(e); err != nil {
		return err
	}
	return saveFinanceReceipt(tx, "win5:open:"+week, e.ContractSHA, nil)
}

// 発売済みの通常入力との対応も検査する。管理中止で未発売だった脚には入力がない。
func win5LegMatches(e Win5Event, i int, r FinanceRace) bool {
	l := e.Book.Legs[i]
	if r.ID != l.RaceID || r.Week != e.Book.Week || r.Slot != i+10 || !r.Scheduled.Equal(l.Start) ||
		r.ScheduleVersion != e.Book.ScheduleVersion || r.PreActivationSkip {
		return false
	}
	if r.Input == nil {
		return (r.State == Cancelled || r.State == Refunded) && r.Odds == nil
	}
	if r.Input.RaceID != l.RaceID || win5Hash(r.Input.Race) != win5Hash(e.planned[i]) || r.MasterVersion != e.Book.MasterVersion ||
		len(r.Input.Entries) != len(l.Entries) || r.Input.Course.ID != e.planned[i].CourseID || r.Input.Course.Name != l.Course || ValidateFinanceOdds(r) != nil {
		return false
	}
	for _, p := range r.Input.Entries {
		if p.Number < 1 || p.Number > len(l.Entries) {
			return false
		}
		f := l.Entries[p.Number-1]
		if f.Number != p.Number || f.HorseID != p.Horse.ID || f.Name != p.Horse.Name || f.TrainerID != p.Horse.TrainerID {
			return false
		}
	}
	return true
}

// 完了した通常精算だけを順に採用。順序の穴、結果の差し替え、未確定への逆行は復旧扱いにしない。
// 返還になった最初の脚より後は本開催に無関係で、残りの通常競走には触れない。
func win5Progress(tx Win5Snapshot, e Win5Event) (Win5Event, error) {
	next := e
	next.State = Win5Open
	if !tx.Now().Before(e.Book.Cutoff()) {
		next.State = Win5Closed
	}
	waiting := false
	for i, l := range e.Book.Legs {
		r, err := tx.Race(l.RaceID)
		if errors.Is(err, ErrFinanceMissing) {
			if e.Results[i] != (Win5LegResult{}) {
				return e, ErrFinanceInvariant
			}
			waiting = true
			continue
		}
		if err != nil {
			return e, err
		}
		if waiting || !win5LegMatches(e, i, r) {
			return e, ErrFinanceInvariant
		}
		var leg Win5LegResult
		switch r.State {
		case BettingOpen, BettingClosed, Running, ResultConfirmed, Cancelled:
			if r.State == Cancelled {
				next.State = Win5Cancelled
			} else if r.State != BettingOpen && i == 0 {
				next.State = Win5Closed
			}
			waiting = true
		case Refunded, Settled:
			if r.SettledAt.IsZero() || r.SettledAt.Before(e.Opened) || e.terminal() && r.SettledAt.After(e.SettledAt) {
				return e, ErrFinanceInvariant
			}
			leg = Win5LegResult{ResultID: r.ResultID, SHA: win5Hash(r.Result)}
			if r.State == Refunded {
				if r.ResultID != "cancel:"+r.ID || r.Result != nil {
					return e, ErrFinanceInvariant
				}
				next.State = Win5Refunded
			} else {
				finish, err := FinanceFinishOrder(r)
				if err != nil || r.ActualStart.Before(l.Start) || r.SettledAt.Before(r.ActualStart) {
					return e, ErrFinanceInvariant
				}
				leg.WinnerID = finish[0]
				next.State = Win5Resolving
				if i == 4 {
					next.State = Win5Settled
				}
			}
		default:
			return e, ErrFinanceInvariant
		}
		if e.Results[i] != (Win5LegResult{}) && e.Results[i] != leg {
			return e, ErrFinanceInvariant
		}
		next.Results[i] = leg
		if next.State == Win5Refunded {
			for _, later := range e.Results[i+1:] {
				if later != (Win5LegResult{}) {
					return e, ErrFinanceInvariant
				}
			}
			break
		}
	}
	if e.terminal() && (e.State != next.State || next.Results != e.Results) ||
		e.State == Win5Cancelled && next.State != Win5Cancelled && next.State != Win5Refunded ||
		e.State != Win5Open && next.State == Win5Open {
		return e, ErrFinanceInvariant
	}
	return next, nil
}

func (e Win5Event) final(t Win5Ticket) (Win5Ticket, string, error) {
	t.ResultID = e.ResultID
	if e.State == Win5Refunded {
		t.Status, t.Payout = TicketRefunded, t.Stake
		return t, "refund", nil
	}
	if e.State != Win5Settled {
		return t, "", ErrFinanceInvariant
	}
	var winners racing.Win5Line
	for i, r := range e.Results {
		winners[i] = racing.Win5Pick{RaceID: e.Book.Legs[i].RaceID, HorseID: r.WinnerID}
	}
	hit, err := e.Book.Hit(t.Line, winners)
	if err != nil {
		return t, "", ErrFinanceInvariant
	}
	if !hit {
		t.Status, t.Payout = TicketLost, 0
		return t, "loss", nil
	}
	t.Status = TicketWon
	t.Payout, err = fgb.StandardPayout(t.Stake, t.OddsTenths, racing.Win5MaxTenths)
	if err != nil {
		return t, "", ErrFinanceInvariant
	}
	return t, "payout", nil
}

func win5Reference(id int64) string { return fmt.Sprintf("win5:%d", id) }

// 全有効券が同時に的中した場合にも int64 で支払総額を表現できることを確認。
func checkWin5Tickets(tx Win5Snapshot, e Win5Event, user string) ([]Win5Ticket, error) {
	rows, err := tx.Win5Tickets(e.ID, user)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var exposure int64
	for _, t := range rows {
		price, err := e.Book.Quote(t.Line)
		if err != nil || t.ID <= 0 || user != "" && t.User != user || !snowflake(t.User) || !snowflake(t.PurchaseID) || t.EventID != e.ID ||
			t.Created.Before(e.Opened) || !t.Created.Before(e.Book.Cutoff()) || price != t.OddsTenths ||
			t.Stake > e.Book.Limit || !fgb.ValidStake(t.Stake) || t.PriceVersion != e.Book.PriceVersion || t.RuleVersion != e.Book.RuleVersion {
			return nil, ErrFinanceInvariant
		}
		if t.Status == TicketCancelled || t.Status == TicketReplaced {
			if t.Payout != 0 || t.ResultID != "" {
				return nil, ErrFinanceInvariant
			}
			continue
		}
		if seen[t.User] {
			return nil, ErrFinanceInvariant
		}
		seen[t.User] = true
		if e.terminal() {
			final, _, err := e.final(t)
			if err != nil || t != final {
				return nil, ErrFinanceInvariant
			}
		} else if t.Status != TicketOpen || t.Payout != 0 || t.ResultID != "" {
			return nil, ErrFinanceInvariant
		}
		maximum, err := fgb.StandardPayout(t.Stake, price, racing.Win5MaxTenths)
		if err != nil || exposure > math.MaxInt64-maximum {
			return nil, ErrFinanceInvariant
		}
		exposure += maximum
	}
	return rows, tx.CheckWin5Journal(e, rows, user)
}

func verifyWin5End(tx Win5Snapshot, e Win5Event, rows []Win5Ticket) error {
	if _, err := win5Progress(tx, e); err != nil {
		return err
	}
	if !e.terminal() {
		return ErrFinanceState
	}
	r, err := tx.Receipt("win5:end:" + e.Book.Week)
	if err != nil {
		return win5Required(err)
	}
	if !r.At.Equal(e.SettledAt) || r.Fingerprint != financeFingerprint(e.ResultID) ||
		string(r.Response) != string(win5Summary(rows)) {
		return ErrFinanceInvariant
	}
	return nil
}

func win5Summary(rows []Win5Ticket) json.RawMessage {
	var summary struct{ Tickets, Stake, Paid int64 }
	for _, t := range rows {
		if t.Status == TicketCancelled || t.Status == TicketReplaced {
			continue
		}
		summary.Tickets++
		summary.Stake += t.Stake
		summary.Paid += t.Payout
	}
	body, _ := json.Marshal(summary)
	return body
}

// 通常の SettleRace と別の金融トランザクションで再開する。Discord の状態は金融の前提にしない。
func (s *RacingFinance) ReconcileWin5(ctx context.Context, week string, allowOpen bool) error {
	if _, err := financeWeek(week); err != nil {
		return err
	}
	return s.store.Transact(ctx, func(tx RacingFinanceTx) error {
		p, err := racingPermission(tx)
		if err != nil {
			return err
		}
		if !p.CanCollect() {
			return ErrFinanceState
		}
		e, err := loadWin5(tx, week)
		if errors.Is(err, ErrFinanceMissing) {
			if allowOpen && s.admissions && p.Mode == RacingActive {
				return openWin5(tx, week)
			}
			return nil
		}
		if err != nil {
			return err
		}
		next, err := win5Progress(tx, e)
		if err != nil {
			return err
		}
		if !e.terminal() && next.State == e.State && next.Results == e.Results {
			return nil
		}
		if !next.terminal() {
			return tx.AdvanceWin5(e, next)
		}
		rows, err := checkWin5Tickets(tx, e, "")
		if err != nil {
			return err
		}
		if err = tx.CheckWin5Holds(""); err != nil {
			return err
		}
		if e.terminal() {
			return verifyWin5End(tx, e, rows)
		}
		next.SettledAt = tx.Now()
		next.ResultID = next.outcome()
		if err = tx.AdvanceWin5(e, next); err != nil {
			return err
		}
		for i, t := range rows {
			if t.Status != TicketOpen {
				continue
			}
			final, kind, err := next.final(t)
			if err != nil {
				return err
			}
			a, err := tx.Account(t.User)
			if err != nil {
				return win5Required(err)
			}
			if err = writeFinanceLedger(tx, &a, kind, win5Reference(t.ID), next.ResultID, "", fgb.Delta{Available: final.Payout, Held: -t.Stake}); err != nil {
				return err
			}
			if err = tx.FinishWin5Ticket(final); err != nil {
				return err
			}
			if err = tx.SaveAccount(a); err != nil {
				return err
			}
			rows[i] = final
		}
		if err = tx.CheckWin5Holds(""); err != nil {
			return err
		}
		return saveFinanceReceipt(tx, "win5:end:"+week, next.ResultID, win5Summary(rows))
	})
}
