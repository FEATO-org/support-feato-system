package usecase

import (
	"context"
	"errors"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// 予想用の表示には確定番組と既存プロフィールへの番号だけを載せる。
// 通常の出走情報が凍結される前に、調子・評価・内部確率やseedを公開しない。
type Win5Runner struct {
	Number, HorseID, TrainerID int
	Name                       string
}
type Win5Card struct {
	RaceID, Name, Course string
	Distance             int
	Start                time.Time
	Entries              []Win5Runner
	WinnerID             int
	Refunded             bool
}
type Win5OwnTicket struct {
	ID, Stake, Payout int64
	OddsTenths        int
	Line              racing.Win5Line
	Status            string
}
type Win5View struct {
	ID, Week, State, PriceVersion, RuleVersion string
	ContractSHA                                string `json:"-"`
	Cutoff                                     time.Time
	Limit                                      int64
	Legs                                       [5]Win5Card
	Ticket                                     Win5OwnTicket
	CanBuy, CanCancel, Final, Paused           bool
}

type win5ReadSnapshot interface {
	Win5Snapshot
	Win5Approval() (Win5Approval, error)
	RacingPermission() (RacingPermission, error)
	Win5Latest(guild string) (string, error)
	Win5PublicLegs(eventID string) ([5]bool, error)
}

// 金融側で再検査するが、停止中・未承認なら照会でも新規購入を案内しない。
func win5Access(tx win5ReadSnapshot, e Win5Event) (buy, cancel bool, err error) {
	p, err := tx.RacingPermission()
	if err != nil {
		return false, false, err
	}
	a, err := tx.Win5Approval()
	if err != nil {
		return false, false, err
	}
	return p.Mode == RacingActive && a.allows(e.Book.Week, e.GuildID), p.CanCollect(), nil
}

func readWin5Owner(tx RacingReadSnapshot, guild, user, id string) (Win5Event, Win5Ticket, error) {
	var e Win5Event
	var ticket Win5Ticket
	source, ok := tx.(win5ReadSnapshot)
	if !ok || !snowflake(user) || !snowflake(guild) {
		return e, ticket, ErrParticipation
	}
	if id == "" {
		latest, err := source.Win5Latest(guild)
		if err != nil {
			return e, ticket, err
		}
		id = latest
	}
	week, err := Win5Week(id)
	if err != nil {
		return e, ticket, err
	}
	e, err = loadWin5(source, week)
	if err != nil {
		return e, ticket, err
	}
	if e.GuildID != guild {
		return e, ticket, ErrParticipation
	}
	next, err := win5Progress(source, e)
	if err != nil {
		return e, ticket, err
	}
	rows, err := checkWin5Tickets(source, e, user)
	if err != nil {
		return e, ticket, err
	}
	if e.terminal() {
		// 送信対象の本人以外の券は表示しない。全体の受領証は監査・週次で検算する。
		r, err := tx.Receipt("win5:end:" + week)
		if err != nil {
			return e, ticket, win5Required(err)
		}
		if r.Fingerprint != financeFingerprint(e.ResultID) || !r.At.Equal(e.SettledAt) {
			return e, ticket, ErrFinanceInvariant
		}
	} else if e.State == Win5Open && next.State != Win5Open {
		e.State = Win5Closed
	}
	return e, win5Current(rows), nil
}

// Win5 は最新開催または指定週の本人照会。結果公開未証明なら的中可否・払戻も保留する。
func (s *RacingRead) Win5(ctx context.Context, guild, user, id string) (Win5View, error) {
	var out Win5View
	err := s.store.View(ctx, func(tx RacingReadSnapshot) error {
		e, t, err := readWin5Owner(tx, guild, user, id)
		if err != nil {
			return err
		}
		published, err := tx.(win5ReadSnapshot).Win5PublicLegs(e.ID)
		if err != nil {
			return err
		}
		b := e.Book
		out = Win5View{ID: e.ID, Week: b.Week, State: e.State, PriceVersion: b.PriceVersion, RuleVersion: b.RuleVersion, ContractSHA: e.ContractSHA, Cutoff: b.Cutoff(), Limit: b.Limit,
			Ticket: Win5OwnTicket{ID: t.ID, Stake: t.Stake, Payout: t.Payout, OddsTenths: t.OddsTenths, Line: t.Line, Status: t.Status}}
		if e.State == Win5Open {
			a, err := tx.Account(user)
			if err != nil && !errors.Is(err, ErrFinanceMissing) {
				return err
			}
			joined := err == nil && a.Joined && a.ConsentVersion == FGBConsentVersion
			buy, cancel, err := win5Access(tx.(win5ReadSnapshot), e)
			if err != nil {
				return err
			}
			out.Paused = !buy
			out.CanBuy = buy && joined
			out.CanCancel = cancel && t.ID > 0
		}
		out.Final = e.terminal()
		for i, l := range b.Legs {
			card := Win5Card{RaceID: l.RaceID, Name: l.Name, Course: l.Course, Distance: l.Distance, Start: l.Start}
			for _, p := range l.Entries {
				card.Entries = append(card.Entries, Win5Runner{Number: p.Number, HorseID: p.HorseID, TrainerID: p.TrainerID, Name: p.Name})
			}
			if r := e.Results[i]; r.ResultID != "" {
				if published[i] {
					card.WinnerID = r.WinnerID
					card.Refunded = r.WinnerID == 0
				} else {
					out.Final = false
				}
			}
			out.Legs[i] = card
		}
		if (e.terminal() || e.State == Win5Cancelled) && !out.Final {
			out.State = Win5Closed
			if t.ID != 0 {
				out.Ticket.Status = TicketOpen
				out.Ticket.Payout = 0
			}
		}
		return nil
	})
	if err != nil {
		return Win5View{}, err
	}
	return out, nil
}

// 確認ボタン直前にDB時刻の短い期限と保存価格を付ける。読取だけで貸付・拘束は行わない。
func (s *RacingRead) PreviewWin5(ctx context.Context, o Win5Order) (Win5Order, error) {
	err := s.store.View(ctx, func(tx RacingReadSnapshot) error {
		if o.EventID == "" {
			return ErrInvalidBet
		}
		e, t, err := readWin5Owner(tx, o.GuildID, o.User, o.EventID)
		if err != nil {
			return err
		}
		buy, cancel, err := win5Access(tx.(win5ReadSnapshot), e)
		if err != nil {
			return err
		}
		if o.Cancel && !cancel || !o.Cancel && !buy {
			return ErrFinanceState
		}
		if o.Cancel {
			if t.ID == 0 {
				return ErrFinanceConflict
			}
			o.Line = t.Line
			o.Stake = t.Stake
		} else {
			a, err := tx.Account(o.User)
			if err != nil {
				return err
			}
			if !a.Joined || a.ConsentVersion != FGBConsentVersion {
				return ErrParticipation
			}
		}
		price, err := e.Book.Quote(o.Line)
		if err != nil {
			return ErrInvalidBet
		}
		o.OddsTenths = price
		o.Gross, err = fgb.StandardPayout(o.Stake, price, e.Book.MaxTenths)
		if err != nil {
			return ErrInvalidBet
		}
		o.ExpiresUS = min(tx.Now().Add(2*time.Minute).UnixMicro(), e.Book.Cutoff().UnixMicro())
		return o.check(e, t, tx.Now())
	})
	if err != nil {
		return Win5Order{}, err
	}
	return o, nil
}
