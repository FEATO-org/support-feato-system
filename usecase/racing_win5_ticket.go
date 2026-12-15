package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// 旧券0は未保有の期待値であり「既存券なら任意の1枚」ではない。選択順・金額・版・
// 契約ダイジェスト・本人と導入先・DB期限をまとめて確認に束縛する。
type Win5Order struct {
	GuildID, User, EventID, ContractSHA, PriceVersion, RuleVersion string
	Line                                                           racing.Win5Line
	ExpectedTicketID, Stake, Gross, ExpiresUS                      int64
	OddsTenths                                                     int
	Cancel                                                         bool
}

type Win5Receipt struct {
	Ticket Win5Ticket
	Replay bool
}

func (o Win5Order) check(e Win5Event, old Win5Ticket, now time.Time) error {
	if e.State != Win5Open || now.Before(e.Opened) || !now.Before(e.Book.Cutoff()) {
		return ErrBettingClosed
	}
	if !now.Before(time.UnixMicro(o.ExpiresUS)) || o.ExpiresUS > e.Book.Cutoff().UnixMicro() ||
		o.EventID != e.ID || o.GuildID != e.GuildID || o.ExpectedTicketID != old.ID ||
		o.ContractSHA != e.ContractSHA || o.PriceVersion != e.Book.PriceVersion || o.RuleVersion != e.Book.RuleVersion {
		return ErrFinanceConflict
	}
	if o.Cancel && (old.ID == 0 || old.Line != o.Line || old.Stake != o.Stake) {
		return ErrFinanceConflict
	}
	price, err := e.Book.Quote(o.Line)
	if err != nil || !fgb.ValidStake(o.Stake) || o.Stake > e.Book.Limit {
		return ErrInvalidBet
	}
	gross, err := fgb.StandardPayout(o.Stake, price, e.Book.MaxTenths)
	if err != nil || price != o.OddsTenths || gross != o.Gross {
		return ErrFinanceConflict
	}
	return nil
}

func win5Current(rows []Win5Ticket) Win5Ticket {
	for _, t := range rows {
		if t.Status != TicketReplaced && t.Status != TicketCancelled {
			return t
		}
	}
	return Win5Ticket{}
}

// WriteWin5 のみが確認済み券を変更する。通常券の CancelAll とは別の契約・一意キー。
// 応答消失後の再送を締切後にも正しく再生できるよう、時刻比較より先に受領証を確認する。
func (s *RacingFinance) WriteWin5(ctx context.Context, order Win5Order, request string) (Win5Receipt, error) {
	week, err := Win5Week(order.EventID)
	if err != nil || !snowflake(order.GuildID) || !snowflake(order.User) || !snowflake(request) {
		return Win5Receipt{}, ErrInvalidBet
	}
	data, err := json.Marshal(order)
	if err != nil {
		return Win5Receipt{}, err
	}
	key, fingerprint := "interaction:"+request, "win5:1:"+string(data)
	var receipt Win5Receipt
	err = s.store.Transact(ctx, func(tx RacingFinanceTx) error {
		replay, err := financeReplay(tx, key, fingerprint, &receipt.Ticket)
		if err != nil {
			return err
		}
		if replay {
			t := receipt.Ticket
			if t.User != order.User || t.ID <= 0 || t.EventID != order.EventID || t.Line != order.Line || t.Stake != order.Stake ||
				t.PriceVersion != order.PriceVersion || t.RuleVersion != order.RuleVersion || t.OddsTenths != order.OddsTenths ||
				order.Cancel && (t.Status != TicketCancelled || t.ID != order.ExpectedTicketID) || !order.Cancel && (t.Status != TicketOpen || t.PurchaseID != request) {
				return ErrFinanceInvariant
			}
			receipt.Replay = true
			return nil
		}
		p, err := racingPermission(tx)
		if err != nil {
			return err
		}
		if !p.CanCollect() || !order.Cancel && (!s.admissions || p.Mode != RacingActive) {
			return ErrFinanceState
		}
		e, err := loadWin5(tx, week)
		if err != nil {
			return err
		}
		next, err := win5Progress(tx, e)
		if err != nil {
			return err
		}
		if next.State != Win5Open || e.State != Win5Open {
			return ErrBettingClosed
		}
		if !order.Cancel {
			approval, err := tx.Win5Approval()
			if err != nil {
				return err
			}
			if !approval.allows(week, e.GuildID) {
				return ErrFinanceState
			}
		}
		a, err := tx.Account(order.User)
		if errors.Is(err, ErrFinanceMissing) {
			return ErrParticipation
		}
		if err != nil {
			return err
		}
		if !order.Cancel && (!a.Joined || a.ConsentVersion != FGBConsentVersion) {
			return ErrParticipation
		}
		rows, err := checkWin5Tickets(tx, e, a.User)
		if err != nil {
			return err
		}
		old := win5Current(rows)
		if err = order.check(e, old, tx.Now()); err != nil {
			return err
		}
		if err = tx.CheckWin5Holds(a.User); err != nil {
			return err
		}
		if !order.Cancel {
			if err = reactivateForTicket(tx, &a, p); err != nil {
				return err
			}
		}
		if old.ID != 0 {
			old.Status = TicketReplaced
			if order.Cancel {
				old.Status = TicketCancelled
			}
			if err = writeFinanceLedger(tx, &a, "release", win5Reference(old.ID), old.Status, "", fgb.Release(old.Stake)); err != nil {
				return err
			}
			if err = tx.FinishWin5Ticket(old); err != nil {
				return err
			}
			receipt.Ticket = old
		}
		if !order.Cancel {
			if a.Balance.Available < order.Stake {
				return ErrInsufficientFunds
			}
			// 既存残高で既に払戻を受けられない場合は発売しない。確定時にも Apply を通す。
			if _, err := fgb.Apply(a.Balance, fgb.Delta{Available: order.Gross - order.Stake}); err != nil {
				return ErrFinanceState
			}
			t := Win5Ticket{PurchaseID: request, User: a.User, EventID: e.ID, Line: order.Line, Stake: order.Stake, OddsTenths: order.OddsTenths,
				PriceVersion: order.PriceVersion, RuleVersion: order.RuleVersion, Created: tx.Now(), Status: TicketOpen}
			t.ID, err = tx.InsertWin5Ticket(t)
			if err != nil {
				return err
			}
			if t.ID <= 0 || t.ID > math.MaxInt64/(e.Book.Limit*int64(e.Book.MaxTenths)/10) {
				return ErrFinanceInvariant
			}
			if err = writeFinanceLedger(tx, &a, "reserve", win5Reference(t.ID), e.ID, "", fgb.Reserve(t.Stake)); err != nil {
				return err
			}
			a.LastPurchase = tx.Now()
			receipt.Ticket = t
		}
		if err = tx.SaveAccount(a); err != nil {
			return err
		}
		if err = tx.CheckWin5Holds(a.User); err != nil {
			return err
		}
		return saveFinanceReceipt(tx, key, fingerprint, receipt.Ticket)
	})
	if err != nil {
		return Win5Receipt{}, err
	}
	return receipt, nil
}

// 週次・監査・読取で同じ照合処理を使う。開催なしだけが非終端を待たない。
func verifiedWin5(tx Win5Snapshot, week string) (Win5Event, []Win5Ticket, error) {
	e, err := loadWin5(tx, week)
	if err != nil {
		return e, nil, err
	}
	if !e.terminal() {
		return e, nil, ErrFinanceState
	}
	rows, err := checkWin5Tickets(tx, e, "")
	if err != nil {
		return e, nil, err
	}
	return e, rows, verifyWin5End(tx, e, rows)
}

func weeklyWin5(tx RacingFinanceTx, week string) ([]FinanceTicket, error) {
	_, rows, err := verifiedWin5(tx, week)
	if errors.Is(err, ErrFinanceMissing) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err = tx.CheckWin5Holds(""); err != nil {
		return nil, err
	}
	var tickets []FinanceTicket
	for _, t := range rows {
		if t.Status == TicketWon || t.Status == TicketLost {
			tickets = append(tickets, win5Fact(t, time.Time{}).totals())
		}
	}
	return tickets, nil
}

// AuditWin5 は履歴を上書きせず、処理待ちの進捗は許容するが後戻りは拒否する。
func AuditWin5(tx Win5Snapshot, week string) error {
	e, err := loadWin5(tx, week)
	if err != nil {
		return win5Required(err)
	}
	rows, err := checkWin5Tickets(tx, e, "")
	if err != nil {
		return err
	}
	if e.terminal() {
		return verifyWin5End(tx, e, rows)
	}
	for _, key := range []string{"weekly:", "win5:end:"} {
		if _, err := tx.Receipt(key + week); !errors.Is(err, ErrFinanceMissing) {
			if err != nil {
				return err
			}
			return ErrFinanceInvariant
		}
	}
	_, err = win5Progress(tx, e)
	return err
}

type Win5FinalTicket struct {
	EventID, User, Status string
	FinalSlot             time.Time
	ID, Stake, Payout     int64
}

func win5Fact(t Win5Ticket, at time.Time) Win5FinalTicket {
	return Win5FinalTicket{EventID: t.EventID, User: t.User, Status: t.Status, FinalSlot: at, ID: t.ID, Stake: t.Stake, Payout: t.Payout}
}

func (t Win5FinalTicket) totals() FinanceTicket {
	// 成立1枚。通常競走の参加数を増やさないため RaceID は空で渡す。
	return FinanceTicket{ID: t.ID, User: t.User, Status: t.Status, Stake: t.Stake, Payout: t.Payout}
}

func VisitWin5Final(tx Win5Snapshot, week, user string, visit func(Win5FinalTicket) error) error {
	e, rows, err := verifiedWin5(tx, week)
	if err != nil {
		return win5Required(err)
	}
	for _, t := range rows {
		if user != "" && t.User != user || t.Status == TicketCancelled || t.Status == TicketReplaced {
			continue
		}
		if err = visit(win5Fact(t, e.Book.Legs[4].Start)); err != nil {
			return err
		}
	}
	return nil
}

func walkFGBTickets(tx RacingReadSnapshot, p RacingPeriod, user string, visit func(FinanceTicket) error) error {
	if err := tx.WalkSettledTickets(p, user, visit); err != nil {
		return err
	}
	return tx.WalkWin5Tickets(p, user, func(t Win5FinalTicket) error {
		if t.Status == TicketRefunded {
			return nil
		}
		return visit(t.totals())
	})
}
