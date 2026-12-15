package usecase

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"sort"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

type RacingPerformance struct {
	Starts, Wins int
	Grades       map[string]int
}

func (p *RacingPerformance) observe(rank int, grade string) {
	p.Starts++
	if rank == 1 {
		p.Wins++
		if grade != "" && grade != "none" {
			if p.Grades == nil {
				p.Grades = map[string]int{}
			}
			p.Grades[grade]++
		}
	}
}

func (p RacingPerformance) WinRate() float64 {
	if p.Starts == 0 {
		return 0
	}
	return float64(p.Wins) / float64(p.Starts)
}

type RacingStart struct {
	RaceID, Horse string
	Start         time.Time
	Rank, Field   int
	Grade, Gap    string
}

type RacingProfile struct {
	ID                 int
	Name, Sex, Trainer string
	Division           int
	Horses             []string
	Total, FourWeeks   RacingPerformance
	Recent             []RacingStart
}

func (p *RacingProfile) observe(at time.Time, recent RacingPeriod, rank int, detail RacingStart) {
	p.Total.observe(rank, detail.Grade)
	if !at.Before(recent.From) && at.Before(recent.To) {
		p.FourWeeks.observe(rank, detail.Grade)
	}
	p.Recent = append(p.Recent, detail)
	slices.SortStableFunc(p.Recent, func(a, b RacingStart) int {
		if n := b.Start.Compare(a.Start); n != 0 {
			return n
		}
		if n := cmp.Compare(a.RaceID, b.RaceID); n != 0 {
			return n
		}
		return cmp.Compare(a.Rank, b.Rank)
	})
	if len(p.Recent) > 5 {
		p.Recent = p.Recent[:5]
	}
}

func racingProfiles(tx RacingReadSnapshot, trainer bool) (map[int]*RacingProfile, error) {
	master, err := tx.Master()
	if err != nil {
		return nil, err
	}
	info := map[int]*RacingProfile{}
	trainers := map[int]string{}
	for _, t := range master.Trainers {
		trainers[t.ID] = t.Name
		if trainer {
			info[t.ID] = &RacingProfile{ID: t.ID, Name: t.Name}
		}
	}
	for _, h := range master.Horses {
		if trainer {
			if t := info[h.TrainerID]; t != nil {
				t.Horses = append(t.Horses, h.Name)
			}
		} else {
			info[h.ID] = &RacingProfile{ID: h.ID, Name: h.Name, Sex: h.Sex, Trainer: trainers[h.TrainerID], Division: h.Division}
		}
	}
	period := racingWeekPeriod(tx.Now())
	period.From = period.From.AddDate(0, 0, -21)
	err = tx.WalkRaces(RacingPeriod{}, func(r FinanceRace) error {
		if r.Result == nil || r.Input == nil || (r.State != Settled && r.State != ResultConfirmed) {
			return nil
		}
		fields := map[int]racing.EngineEntry{}
		for _, e := range r.Input.Entries {
			fields[e.Horse.ID] = e
		}
		at := r.ActualStart
		if at.IsZero() {
			at = r.Scheduled
		}
		for _, f := range r.Result.Finish {
			e, ok := fields[f.HorseID]
			if !ok {
				return ErrFinanceInvariant
			}
			id := e.Horse.ID
			if trainer {
				id = e.Trainer.ID
			}
			if p := info[id]; p != nil {
				p.observe(at, period, f.Rank, RacingStart{RaceID: r.ID, Horse: e.Horse.Name, Start: at, Rank: f.Rank, Field: len(fields), Grade: r.Input.Race.Grade, Gap: f.GapDisplay})
			}
		}
		return nil
	})
	return info, err
}

func (s *RacingRead) Profile(ctx context.Context, id int, trainer bool) (out RacingProfile, err error) {
	err = s.store.View(ctx, func(tx RacingReadSnapshot) error {
		p, err := racingProfiles(tx, trainer)
		if err != nil {
			return err
		}
		if p[id] == nil {
			return ErrFinanceMissing
		}
		out = *p[id]
		return nil
	})
	return
}

type RacingRank struct {
	Rank         int
	Name         string
	Starts, Wins int
	NetWorth     int64
	AccountROI   *float64
}

func (s *RacingRead) RacingRanking(ctx context.Context, trainer bool) (out []RacingRank, err error) {
	err = s.store.View(ctx, func(tx RacingReadSnapshot) error {
		profiles, err := racingProfiles(tx, trainer)
		if err != nil {
			return err
		}
		var eligible []*RacingProfile
		for _, profile := range profiles {
			if profile.Total.Starts >= 5 {
				eligible = append(eligible, profile)
			}
		}
		sort.Slice(eligible, func(i, j int) bool {
			a, b := eligible[i], eligible[j]
			if a.Total.WinRate() != b.Total.WinRate() {
				return a.Total.WinRate() > b.Total.WinRate()
			}
			return a.ID < b.ID
		})
		rank := 0
		for i, p := range eligible {
			if i == 0 || p.Total.WinRate() != eligible[i-1].Total.WinRate() {
				rank = i + 1
			}
			out = append(out, RacingRank{Rank: rank, Name: p.Name, Starts: p.Total.Starts, Wins: p.Total.Wins})
		}
		return nil
	})
	return
}

type RacingTotals struct {
	Bets, Races   int64
	Stake, Payout int64
	ROI           *float64
	raceIDs       map[string]struct{}
}

const RacingROIMinTickets = 5

func (t *RacingTotals) add(ticket FinanceTicket) error {
	if ticket.Status != TicketWon && ticket.Status != TicketLost {
		return nil
	}
	if !fgb.ValidStakeForLimit(ticket.Stake, fgb.StandardStakeLimit) || ticket.Payout < 0 ||
		t.Stake > math.MaxInt64-ticket.Stake || t.Payout > math.MaxInt64-ticket.Payout || t.Bets == math.MaxInt64 {
		return ErrFinanceInvariant
	}
	t.Bets++
	t.Stake += ticket.Stake
	t.Payout += ticket.Payout
	if ticket.RaceID != "" {
		if t.raceIDs == nil {
			t.raceIDs = map[string]struct{}{}
		}
		t.raceIDs[ticket.RaceID] = struct{}{}
		t.Races = int64(len(t.raceIDs))
	}
	return nil
}

func (t *RacingTotals) rate() {
	if t.Stake > 0 {
		r := float64(t.Payout) / float64(t.Stake)
		t.ROI = &r
	}
}

// FGBRank は出力する指標だけを保持する。User は同率時の整列と Guild 表示名の解決専用。
type FGBRank struct {
	User     string `json:"-"`
	Rank     int
	NetWorth int64
	Tickets  int64
	ROI      *float64
}

func (s *RacingRead) FGRanking(ctx context.Context, roi bool) ([]FGBRank, error) {
	var out []FGBRank
	err := s.store.View(ctx, func(tx RacingReadSnapshot) error {
		accounts, err := tx.Accounts()
		if err != nil {
			return err
		}
		// 参加状態と通算成績を同じスナップショットで読む。活動状況・旧公開名・同意版は条件にしない。
		totals := make(map[string]*RacingTotals)
		for _, a := range accounts {
			if !a.Joined {
				continue
			}
			if !snowflake(a.User) {
				return ErrFinanceInvariant
			}
			if roi {
				totals[a.User] = new(RacingTotals)
			} else {
				out = append(out, FGBRank{User: a.User, NetWorth: a.Balance.NetWorth()})
			}
		}
		if !roi || len(totals) == 0 {
			return nil
		}
		err = tx.WalkSettledTickets(RacingPeriod{}, "", func(t FinanceTicket) error {
			if m := totals[t.User]; m != nil {
				return m.add(t)
			}
			return nil
		})
		if err != nil {
			return err
		}
		for user, m := range totals {
			if m.Bets < RacingROIMinTickets {
				continue
			}
			m.rate()
			out = append(out, FGBRank{User: user, Tickets: m.Bets, ROI: m.ROI})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// 同率の並びだけをIDで固定し、順位は従来どおり 1, 1, 3 とする。
	compare := func(a, b FGBRank) int {
		if roi {
			return cmp.Compare(*b.ROI, *a.ROI)
		}
		return cmp.Compare(b.NetWorth, a.NetWorth)
	}
	slices.SortFunc(out, func(a, b FGBRank) int {
		return cmp.Or(compare(a, b), cmp.Compare(a.User, b.User))
	})
	rank := 0
	for i := range out {
		if i == 0 || compare(out[i], out[i-1]) != 0 {
			rank = i + 1
		}
		out[i].Rank = rank
	}
	return out, nil
}

type RacingWeekly struct {
	Period                          RacingPeriod
	Completed, AwaitingSettlement   int
	Cancelled, PreActivationSkipped int
	DivisionCompleted               [2]int
	Grades                          []RacingWeeklyGrade
	HorseWins, TrainerWins          []RacingRank
	NextSchedule                    *RacingWeeklySchedule
	RoleTransitions                 []RacingWeeklyRoleTransition
	RoleHistoryAvailable            bool
	ActivatedAt                     time.Time
	PublicFinance                   *RacingTotals
	OwnFinance                      *RacingTotals
	OwnBank                         *RacingBankDelta
	PublicBonus                     *WeeklyBonusPublic
	OwnBonus                        *WeeklyBonusAward
}

// User is used only to resolve a consented display name and must never be rendered.
type RacingWeeklyRoleTransition struct {
	Kind                    string
	User                    string `json:"-"`
	Before, After           bool
	BeforeWeeks, AfterWeeks int64
}

// RacingWeeklyGrade and RacingWeeklySchedule contain only public schedule data.
type RacingWeeklyGrade struct{ Name, Grade, Winner string }
type RacingWeeklySchedule struct {
	Count     int
	Divisions [2]int
	Grades    []string
}

// weeklyWinRanks uses competition ranks (1, 1, 3); all ties in the first
// three ranks are included.
func weeklyWinRanks(wins map[string]int) []RacingRank {
	out := make([]RacingRank, 0, len(wins))
	for name, count := range wins {
		out = append(out, RacingRank{Name: name, Wins: count})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Wins != out[j].Wins {
			return out[i].Wins > out[j].Wins
		}
		return out[i].Name < out[j].Name
	})
	for i := range out {
		if i == 0 || out[i].Wins != out[i-1].Wins {
			out[i].Rank = i + 1
		} else {
			out[i].Rank = out[i-1].Rank
		}
	}
	for i, row := range out {
		if row.Rank > 3 {
			return out[:i]
		}
	}
	return out
}

type RacingBankDelta struct {
	NetChange, Betting, Loan, Repayment, Initial, Correction, Bonus big.Int
}

func (b *RacingBankDelta) observe(l RacingLedgerRow) {
	d := new(big.Int).SetInt64(l.Delta.Available)
	d.Add(d, big.NewInt(l.Delta.Held))
	d.Sub(d, big.NewInt(l.Delta.Debt))
	b.NetChange.Add(&b.NetChange, d)
	switch l.Kind {
	case "payout", "loss":
		b.Betting.Add(&b.Betting, d)
	case WeeklyBonusKind:
		b.Bonus.Add(&b.Bonus, d)
	case "grant":
		b.Initial.Add(&b.Initial, d)
	case "correction":
		b.Correction.Add(&b.Correction, d)
	case "loan":
		b.Loan.Add(&b.Loan, big.NewInt(l.Delta.Debt))
	case "repayment":
		b.Repayment.Sub(&b.Repayment, big.NewInt(l.Delta.Debt))
	}
}

// Weekly shows the last completed calendar week. When user is blank the DTO
// contains public aggregates only, with a distinct-bettor privacy floor.
func (s *RacingRead) Weekly(ctx context.Context, user string) (out RacingWeekly, err error) {
	return s.weekly(ctx, user, nil)
}

// WeeklyFor reports the specified completed JST week, even after delayed delivery.
func (s *RacingRead) WeeklyFor(ctx context.Context, week string) (RacingWeekly, error) {
	start, err := financeWeek(week)
	if err != nil {
		return RacingWeekly{}, err
	}
	return s.weekly(ctx, "", &start)
}

func (s *RacingRead) weekly(ctx context.Context, user string, week *time.Time) (out RacingWeekly, err error) {
	if user != "" && !snowflake(user) {
		return out, ErrParticipation
	}
	err = s.store.View(ctx, func(tx RacingReadSnapshot) error {
		out.Period = racingWeekPeriod(tx.Now().AddDate(0, 0, -7))
		if week != nil {
			out.Period = RacingPeriod{From: *week, To: week.AddDate(0, 0, 7)}
		}
		horseWins, trainerWins := map[string]int{}, map[string]int{}
		err := tx.WalkRaces(out.Period, func(r FinanceRace) error {
			switch r.State {
			case Settled:
				out.Completed++
				if r.Input == nil || r.Result == nil {
					return ErrFinanceInvariant
				}
				if d := r.Input.Race.Division; d >= 1 && d <= 2 {
					out.DivisionCompleted[d-1]++
				}
				for _, finish := range r.Result.Finish {
					if finish.Rank != 1 {
						continue
					}
					found := false
					for _, entry := range r.Input.Entries {
						if entry.Horse.ID != finish.HorseID {
							continue
						}
						found = true
						horseWins[entry.Horse.Name]++
						trainerWins[entry.Trainer.Name]++
						if grade := r.Input.Race.Grade; grade != "" && grade != "none" {
							out.Grades = append(out.Grades, RacingWeeklyGrade{Name: r.Input.Race.Name, Grade: grade, Winner: entry.Horse.Name})
						}
						break
					}
					if !found {
						return ErrFinanceInvariant
					}
				}
			case Refunded:
				if r.PreActivationSkip {
					out.PreActivationSkipped++
				} else {
					out.Cancelled++
				}
			case ResultConfirmed, Cancelled:
				out.AwaitingSettlement++
			}
			return nil
		})
		if err != nil {
			return err
		}
		if history, ok := tx.(interface {
			WeeklyRoleTransitions(string) ([]RacingWeeklyRoleTransition, error)
		}); ok {
			rows, err := history.WeeklyRoleTransitions(out.Period.From.Format(financeDate))
			if err != nil {
				return err
			}
			for _, row := range rows {
				if row.Kind == "snapshot" {
					out.RoleHistoryAvailable = true
					continue
				}
				out.RoleTransitions = append(out.RoleTransitions, row)
			}
		}
		if out.PreActivationSkipped > 0 {
			if boundary, ok := tx.(interface {
				RacingWeekActivation(string) (time.Time, error)
			}); ok {
				out.ActivatedAt, err = boundary.RacingWeekActivation(out.Period.From.Format(financeDate))
				if err != nil {
					return err
				}
			}
		}
		out.HorseWins, out.TrainerWins = weeklyWinRanks(horseWins), weeklyWinRanks(trainerWins)
		next, scheduleErr := tx.Schedule(out.Period.To.Format(financeDate))
		if scheduleErr == nil {
			out.NextSchedule = &RacingWeeklySchedule{}
			for _, race := range next.Races {
				if race.Cancelled {
					continue
				}
				out.NextSchedule.Count++
				if race.Division >= 1 && race.Division <= 2 {
					out.NextSchedule.Divisions[race.Division-1]++
				}
				if race.Grade != "" && race.Grade != "none" {
					out.NextSchedule.Grades = append(out.NextSchedule.Grades, fmt.Sprintf("%s %s", race.Grade, race.Name))
				}
			}
		} else if !errors.Is(scheduleErr, ErrFinanceMissing) {
			return scheduleErr
		}
		if user != "" {
			if _, err := tx.Account(user); err != nil {
				return err
			}
			out.OwnFinance = new(RacingTotals)
			out.OwnBank = new(RacingBankDelta)
			if err := tx.WalkSettledTickets(out.Period, user, func(t FinanceTicket) error { return out.OwnFinance.add(t) }); err != nil {
				return err
			}
			out.OwnFinance.rate()
			out.OwnBonus, _, err = readWeeklyBonus(tx, out.Period.From.Format(financeDate), user)
			if err != nil {
				return err
			}
			return tx.WalkLedger(out.Period, user, func(l RacingLedgerRow) error { out.OwnBank.observe(l); return nil })
		}
		bettors := map[string]bool{}
		total := new(RacingTotals)
		if err := tx.WalkSettledTickets(out.Period, "", func(t FinanceTicket) error {
			bettors[t.User] = true
			return total.add(t)
		}); err != nil {
			return err
		}
		if len(bettors) >= minPublicFGB {
			total.rate()
			out.PublicFinance = total
			_, out.PublicBonus, err = readWeeklyBonus(tx, out.Period.From.Format(financeDate), "")
			if err != nil {
				return err
			}
		}
		return nil
	})
	return
}

func IsRacingMissing(err error) bool { return errors.Is(err, ErrFinanceMissing) }
