package usecase

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

const RacingPageSize = 8
const minPublicFGB = 5

// RacingReadStore returns a consistent database snapshot without taking the
// P3 mutation lock. Its private rows are projected by RacingRead.
type RacingReadStore interface {
	View(context.Context, func(RacingReadSnapshot) error) error
}

type RacingReadSnapshot interface {
	Now() time.Time
	Master() (racing.Master, error)
	Schedule(week string) (racing.Schedule, error)
	Race(id string) (FinanceRace, error)
	LatestRace() (FinanceRace, error)
	Account(user string) (FinanceAccount, error)
	Accounts() ([]FinanceAccount, error)
	CurrentTicket(raceID, user string) (FinanceTicket, error)
	TicketPage(user string, before int64, limit int) ([]FinanceTicket, error)
	LedgerPage(user string, before int64, limit int) ([]RacingLedgerRow, error)
	WalkRaces(RacingPeriod, func(FinanceRace) error) error
	WalkSettledTickets(RacingPeriod, string, func(FinanceTicket) error) error
	WalkLedger(RacingPeriod, string, func(RacingLedgerRow) error) error
	RankingConsents() (map[string]string, error)
}

type RacingLedgerRow struct {
	ID int64
	FinanceLedgerEntry
}

type RacingRead struct{ store RacingReadStore }

func NewRacingRead(store RacingReadStore) *RacingRead { return &RacingRead{store: store} }

// RacingPeriod is a half-open UTC time interval. A zero edge is unbounded.
type RacingPeriod struct{ From, To time.Time }

func RacingJST() *time.Location { return financeJST }

func RacingDates(from, until string) (RacingPeriod, error) {
	var p RacingPeriod
	var err error
	// Keep the date inputs inclusive/exclusive like the database range.
	if from != "" {
		p.From, err = time.ParseInLocation(financeDate, from, financeJST)
		if err != nil {
			return p, ErrFinanceState
		}
	}
	if until != "" {
		p.To, err = time.ParseInLocation(financeDate, until, financeJST)
		if err != nil {
			return p, ErrFinanceState
		}
	}
	if !p.From.IsZero() && !p.To.IsZero() && !p.From.Before(p.To) {
		return p, ErrFinanceState
	}
	return p, nil
}

func racingWeekPeriod(at time.Time) RacingPeriod {
	from := racing.WeekStart(at)
	return RacingPeriod{From: from, To: from.AddDate(0, 0, 7)}
}

type PublicRacingCard struct {
	PublicFinanceRace
	Cancelled bool
}

func cardFor(tx RacingReadSnapshot, schedule racing.Schedule, slot int, master racing.Master) (PublicRacingCard, error) {
	if slot < 1 || slot > len(schedule.Races) {
		return PublicRacingCard{}, ErrFinanceMissing
	}
	id := FinanceRaceID(schedule.Week.In(financeJST).Format(financeDate), slot)
	stored, err := tx.Race(id)
	if err != nil && !errors.Is(err, ErrFinanceMissing) {
		return PublicRacingCard{}, err
	}
	if err == nil && stored.Input != nil {
		if err := ValidateFinanceOdds(stored); err != nil {
			return PublicRacingCard{}, err
		}
		card := PublicRacingCard{PublicFinanceRace: stored.public(), Cancelled: stored.State == Cancelled || stored.State == Refunded}
		// A disabled or delayed close job does not extend the purchase window.
		if card.State == BettingOpen && !tx.Now().Before(card.Cutoff) {
			card.State = BettingClosed
		}
		return card, nil
	}
	r := schedule.Races[slot-1]
	view := PublicRacingCard{PublicFinanceRace: PublicFinanceRace{
		ID: id, Name: r.Name, Grade: r.Grade, Going: r.Going,
		Distance: r.Distance, Division: r.Division, Scheduled: r.Start,
		Cutoff: r.Start.Add(-5 * time.Minute), State: "Scheduled", PreActivationSkip: stored.PreActivationSkip,
	}, Cancelled: r.Cancelled || stored.State == Cancelled || stored.State == Refunded}
	if view.Cancelled {
		view.State = Cancelled
		if stored.State == Refunded {
			view.State = Refunded
		}
	}
	for _, c := range master.Courses {
		if c.ID == r.CourseID {
			view.Course, view.Direction = c.Name, c.Direction
			break
		}
	}
	for _, entry := range r.Entries {
		for _, h := range master.Horses {
			if h.ID != entry.HorseID {
				continue
			}
			e := PublicFinanceEntry{HorseID: h.ID, Number: entry.Number, Division: h.Division, Name: h.Name, Sex: h.Sex}
			for _, trainer := range master.Trainers {
				if trainer.ID == h.TrainerID {
					e.Trainer, e.TrainerID = trainer.Name, trainer.ID
				}
			}
			view.Entries = append(view.Entries, e)
			break
		}
	}
	return view, nil
}

func racingCardID(tx RacingReadSnapshot, id string) (PublicRacingCard, error) {
	week, slot, err := splitFinanceRaceID(id)
	if err != nil {
		return PublicRacingCard{}, err
	}
	schedule, err := tx.Schedule(week)
	if err != nil {
		return PublicRacingCard{}, err
	}
	master, err := tx.Master()
	if err != nil {
		return PublicRacingCard{}, err
	}
	return cardFor(tx, schedule, slot, master)
}

func (s *RacingRead) Card(ctx context.Context, id string) (out PublicRacingCard, err error) {
	err = s.store.View(ctx, func(tx RacingReadSnapshot) (e error) {
		out, e = racingCardID(tx, id)
		return e
	})
	return
}

func nextRacingCard(tx RacingReadSnapshot) (PublicRacingCard, error) {
	latest, err := tx.LatestRace()
	switch {
	case err == nil && !finishedFinanceRace(latest):
		return racingCardID(tx, latest.ID)
	case err == nil:
		return racingCardID(tx, nextFinanceID(latest))
	case !errors.Is(err, ErrFinanceMissing):
		return PublicRacingCard{}, err
	}
	master, err := tx.Master()
	if err != nil {
		return PublicRacingCard{}, err
	}
	start := racing.WeekStart(tx.Now())
	for i := range 2 {
		schedule, err := tx.Schedule(start.AddDate(0, 0, 7*i).Format(financeDate))
		if errors.Is(err, ErrFinanceMissing) {
			continue
		}
		if err != nil {
			return PublicRacingCard{}, err
		}
		for j, race := range schedule.Races {
			if !race.Start.Before(tx.Now()) {
				return cardFor(tx, schedule, j+1, master)
			}
		}
	}
	return PublicRacingCard{}, ErrFinanceMissing
}

func (s *RacingRead) Next(ctx context.Context) (out PublicRacingCard, err error) {
	err = s.store.View(ctx, func(tx RacingReadSnapshot) (e error) {
		out, e = nextRacingCard(tx)
		return e
	})
	return
}

func (s *RacingRead) Schedule(ctx context.Context) ([]PublicRacingCard, error) {
	return s.ScheduleFor(ctx, "")
}

// ScheduleFor accepts a confirmed JST week, defaulting to the current week.
func (s *RacingRead) ScheduleFor(ctx context.Context, week string) (out []PublicRacingCard, err error) {
	err = s.store.View(ctx, func(tx RacingReadSnapshot) error {
		if week == "" {
			week = racing.WeekStart(tx.Now()).Format(financeDate)
		} else if _, err := financeWeek(week); err != nil {
			return err
		}
		schedule, err := tx.Schedule(week)
		if err != nil {
			return err
		}
		master, err := tx.Master()
		if err != nil {
			return err
		}
		for i := range schedule.Races {
			card, err := cardFor(tx, schedule, i+1, master)
			if err != nil {
				return err
			}
			out = append(out, card)
		}
		return nil
	})
	return
}

var (
	ErrRacingUnopened  = errors.New("race betting has not opened")
	ErrRacingCancelled = errors.New("race was cancelled")
)

type RacingBetPreview struct {
	Card                    PublicRacingCard
	Entry                   PublicFinanceEntry
	TicketID, Stake, Payout int64
}

// BetPreview exposes only saved odds. All writing, including the atomic stale
// ticket check, remains a P3 transaction at confirmation time.
func (s *RacingRead) BetPreview(ctx context.Context, user, action string, horse int, stake int64) (out RacingBetPreview, err error) {
	if !snowflake(user) || (action != "buy" && action != "change" && action != "cancel") {
		return out, ErrInvalidBet
	}
	err = s.store.View(ctx, func(tx RacingReadSnapshot) error {
		a, err := tx.Account(user)
		if errors.Is(err, ErrFinanceMissing) || err == nil && (!a.Joined || a.ConsentVersion != FGBConsentVersion) {
			return ErrParticipation
		}
		if err != nil {
			return err
		}
		card, err := nextRacingCard(tx)
		if err != nil {
			return err
		}
		switch {
		case card.Cancelled:
			return ErrRacingCancelled
		case card.State == "Scheduled":
			return ErrRacingUnopened
		case card.State != BettingOpen:
			return ErrBettingClosed
		}
		ticket, err := tx.CurrentTicket(card.ID, user)
		switch {
		case err != nil && !errors.Is(err, ErrFinanceMissing):
			return err
		case action == "buy" && err == nil:
			return ErrFinanceConflict
		case action != "buy" && errors.Is(err, ErrFinanceMissing):
			return err
		case action != "buy" && ticket.Kind != "" && ticket.Kind != racing.TicketWin:
			return ErrFinanceConflict
		}
		if action == "cancel" {
			stake = ticket.Stake
		}
		if !fgb.ValidStakeForLimit(stake, card.PurchaseLimit()) {
			return ErrInvalidBet
		}
		for _, entry := range card.Entries {
			if action == "cancel" && entry.HorseID == ticket.HorseID || action != "cancel" && entry.Number == horse {
				rule := racing.LegacyWinRule()
				if card.Standard != nil {
					for _, candidate := range card.Standard.Rules {
						if candidate.Kind == racing.TicketWin {
							rule = candidate
							break
						}
					}
				}
				payout, err := fgb.PayoutForStandardContract(stake, entry.OddsTenths, rule.MinTenths, rule.MaxTenths, card.PurchaseLimit())
				out = RacingBetPreview{Card: card, Entry: entry, TicketID: ticket.ID, Stake: stake, Payout: payout}
				return err
			}
		}
		return ErrInvalidBet
	})
	return
}

type RacingOwnTicket struct {
	ID                    int64
	RaceID, Horse, Status string
	OddsTenths            int
	Stake, Payout         int64
	Created               time.Time
	Kind, RuleVersion     string
}

type RacingOwnLedger struct {
	ID              int64
	Kind, Reference string
	Delta           fgb.Delta
	After           fgb.Balances
	At              time.Time
}

type RacingPage[T any] struct {
	Rows []T
	Next int64
}

func (s *RacingRead) Account(ctx context.Context, user string) (out FinanceAccount, err error) {
	if !snowflake(user) {
		return out, ErrParticipation
	}
	err = s.store.View(ctx, func(tx RacingReadSnapshot) (e error) {
		out, e = tx.Account(user)
		return e
	})
	return
}

func (s *RacingRead) Tickets(ctx context.Context, user string, before int64) (out RacingPage[RacingOwnTicket], err error) {
	if !snowflake(user) || before < 0 {
		return out, ErrInvalidBet
	}
	err = s.store.View(ctx, func(tx RacingReadSnapshot) error {
		if _, err := tx.Account(user); err != nil {
			return err
		}
		rows, err := tx.TicketPage(user, before, RacingPageSize+1)
		if err != nil {
			return err
		}
		// 先読み用の9枚目は表示・競走参照の対象にしない。
		cache := ticketHistoryCache{}
		var names map[int]string
		for _, t := range rows[:min(len(rows), RacingPageSize)] {
			item := RacingOwnTicket{
				ID: t.ID, RaceID: t.RaceID, Kind: string(t.Kind), RuleVersion: t.RuleVersion, Status: t.Status,
				OddsTenths: t.OddsTenths, Stake: t.Stake, Payout: t.Payout, Created: t.Created,
			}
			if t.Kind == racing.TicketQuinella || t.Kind == racing.TicketExacta {
				item.Horse, err = cache.label(tx, t)
				if err != nil {
					return err
				}
				out.Rows = append(out.Rows, item)
				continue
			}
			if names == nil {
				master, err := tx.Master()
				if err != nil {
					return err
				}
				names = make(map[int]string, len(master.Horses))
				for _, horse := range master.Horses {
					names[horse.ID] = horse.Name
				}
			}
			ids := t.Selection
			if len(ids) == 0 && t.HorseID != 0 {
				ids = []int{t.HorseID}
			}
			horses := make([]string, 0, len(ids))
			for _, id := range ids {
				horses = append(horses, names[id])
			}
			separator := "－"
			if t.Kind.Ordered() {
				separator = "→"
			}
			item.Horse = strings.Join(horses, separator)
			out.Rows = append(out.Rows, item)
		}
		if len(rows) > RacingPageSize {
			out.Next = rows[RacingPageSize-1].ID
		}
		return nil
	})
	return
}

func (s *RacingRead) TicketForRace(ctx context.Context, user, race string) (out RacingOwnTicket, err error) {
	if !snowflake(user) {
		return out, ErrInvalidBet
	}
	if _, _, err := splitFinanceRaceID(race); err != nil {
		return out, err
	}
	err = s.store.View(ctx, func(tx RacingReadSnapshot) error {
		reader, ok := tx.(interface {
			TicketsForRace(string, string) ([]FinanceTicket, error)
		})
		if !ok {
			return ErrFinanceState
		}
		tickets, err := reader.TicketsForRace(user, race)
		if err != nil {
			return err
		}
		if len(tickets) == 0 {
			return ErrFinanceMissing
		}
		if len(tickets) > 1 {
			return ErrFinanceConflict
		}
		t := tickets[0]
		card, err := racingCardID(tx, t.RaceID)
		if err != nil {
			return err
		}
		var selected []PublicFinanceEntry
		for _, id := range t.Selection {
			for _, entry := range card.Entries {
				if entry.HorseID == id {
					selected = append(selected, entry)
					break
				}
			}
		}
		if len(selected) != len(t.Selection) || len(selected) == 0 {
			return ErrFinanceInvariant
		}
		if t.Kind == racing.TicketQuinella && len(selected) == 2 && selected[0].Number > selected[1].Number {
			selected[0], selected[1] = selected[1], selected[0]
		}
		var names []string
		for _, entry := range selected {
			names = append(names, entry.Name)
		}
		separator := "－"
		if t.Kind.Ordered() {
			separator = "→"
		}
		out = RacingOwnTicket{ID: t.ID, RaceID: t.RaceID, Kind: string(t.Kind), RuleVersion: t.RuleVersion, Status: t.Status, OddsTenths: t.OddsTenths,
			Stake: t.Stake, Payout: t.Payout, Created: t.Created, Horse: strings.Join(names, separator)}

		return nil
	})
	return
}

func (s *RacingRead) Ledger(ctx context.Context, user string, before int64) (out RacingPage[RacingOwnLedger], err error) {
	if !snowflake(user) || before < 0 {
		return out, ErrInvalidBet
	}
	err = s.store.View(ctx, func(tx RacingReadSnapshot) error {
		if _, err := tx.Account(user); err != nil {
			return err
		}
		rows, err := tx.LedgerPage(user, before, RacingPageSize+1)
		if err != nil {
			return err
		}
		for _, row := range rows[:min(len(rows), RacingPageSize)] {
			out.Rows = append(out.Rows, RacingOwnLedger{
				ID: row.ID, Kind: row.Kind, Reference: row.Reference, Delta: row.Delta, After: row.After, At: row.At,
			})
		}
		if len(rows) > RacingPageSize {
			out.Next = rows[RacingPageSize-1].ID
		}
		return nil
	})
	return
}

func RacingRankingAlias(alias string) bool {
	n := utf8.RuneCountInString(alias)
	if n < 2 || n > 24 {
		return false
	}
	return strings.IndexFunc(alias, func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-')
	}) == -1
}

// SetRankingConsent records a purpose-specific opt-in. Empty alias revokes
// the permission even after leaving the bank.
func (s *RacingFinance) SetRankingConsent(ctx context.Context, user, request, alias string) error {
	if !snowflake(user) || !snowflake(request) || alias != "" && !RacingRankingAlias(alias) {
		return ErrParticipation
	}
	key, fingerprint := "interaction:"+request, fmt.Sprintf("ranking:%s:%s", user, alias)
	return s.store.Transact(ctx, func(tx RacingFinanceTx) error {
		if replay, err := financeReplay(tx, key, fingerprint, nil); replay || err != nil {
			return err
		}
		permission, err := racingPermission(tx)
		if err != nil {
			return err
		}
		if !permission.CanJoin() && permission.Mode != RacingSuspended {
			return ErrFinanceState
		}
		a, err := tx.Account(user)
		if err != nil {
			return err
		}
		if alias != "" && !a.Joined {
			return ErrParticipation
		}
		if err := tx.SaveRankingConsent(user, alias); err != nil {
			return err
		}
		return saveFinanceReceipt(tx, key, fingerprint, nil)
	})
}
