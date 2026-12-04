package usecase

import (
	"cmp"
	"context"
	"errors"
	"math/big"
	"slices"
	"sort"
	"time"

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
	Bets          int64
	Stake, Payout int64
	ROI           *float64
}

func (t *RacingTotals) add(ticket FinanceTicket) {
	t.Bets++
	t.Stake += ticket.Stake
	t.Payout += ticket.Payout
}

func (t *RacingTotals) rate() {
	if t.Stake > 0 {
		r := float64(t.Payout) / float64(t.Stake)
		t.ROI = &r
	}
}

func (s *RacingRead) FGRanking(ctx context.Context, roi bool) (out []RacingRank, err error) {
	err = s.store.View(ctx, func(tx RacingReadSnapshot) error {
		aliases, err := tx.RankingConsents()
		if err != nil {
			return err
		}
		totals := map[string]*RacingTotals{}
		if roi {
			err = tx.WalkSettledTickets(RacingPeriod{}, "", func(t FinanceTicket) error {
				if _, ok := aliases[t.User]; ok {
					m := totals[t.User]
					if m == nil {
						m = new(RacingTotals)
						totals[t.User] = m
					}
					m.add(t)
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
		for user, alias := range aliases {
			a, err := tx.Account(user)
			if err != nil {
				return err
			}
			if roi {
				m := totals[user]
				if m == nil || m.Bets < 10 {
					continue
				}
				m.rate()
				out = append(out, RacingRank{Name: alias, Starts: int(m.Bets), AccountROI: m.ROI})
			} else {
				out = append(out, RacingRank{Name: alias, NetWorth: a.Balance.NetWorth()})
			}
		}
		sort.Slice(out, func(i, j int) bool {
			a, b := out[i], out[j]
			if roi && *a.AccountROI != *b.AccountROI {
				return *a.AccountROI > *b.AccountROI
			}
			if !roi && a.NetWorth != b.NetWorth {
				return a.NetWorth > b.NetWorth
			}
			return a.Name < b.Name
		})
		rank := 0
		for i := range out {
			if i == 0 || roi && *out[i].AccountROI != *out[i-1].AccountROI || !roi && out[i].NetWorth != out[i-1].NetWorth {
				rank = i + 1
			}
			out[i].Rank = rank
		}
		return nil
	})
	return
}

type RacingWeekly struct {
	Period                        RacingPeriod
	Completed, AwaitingSettlement int
	PublicFinance                 *RacingTotals
	OwnFinance                    *RacingTotals
	OwnBank                       *RacingBankDelta
}

type RacingBankDelta struct {
	NetChange, Betting, Loan, Repayment, Initial, Correction big.Int
}

func (b *RacingBankDelta) observe(l RacingLedgerRow) {
	d := new(big.Int).SetInt64(l.Delta.Available)
	d.Add(d, big.NewInt(l.Delta.Held))
	d.Sub(d, big.NewInt(l.Delta.Debt))
	b.NetChange.Add(&b.NetChange, d)
	switch l.Kind {
	case "payout", "loss":
		b.Betting.Add(&b.Betting, d)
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
		err := tx.WalkRaces(out.Period, func(r FinanceRace) error {
			switch r.State {
			case Settled:
				out.Completed++
			case ResultConfirmed, Cancelled:
				out.AwaitingSettlement++
			}
			return nil
		})
		if err != nil {
			return err
		}
		if user != "" {
			if _, err := tx.Account(user); err != nil {
				return err
			}
			out.OwnFinance = new(RacingTotals)
			out.OwnBank = new(RacingBankDelta)
			if err := tx.WalkSettledTickets(out.Period, user, func(t FinanceTicket) error { out.OwnFinance.add(t); return nil }); err != nil {
				return err
			}
			out.OwnFinance.rate()
			return tx.WalkLedger(out.Period, user, func(l RacingLedgerRow) error { out.OwnBank.observe(l); return nil })
		}
		bettors := map[string]bool{}
		total := new(RacingTotals)
		if err := tx.WalkSettledTickets(out.Period, "", func(t FinanceTicket) error {
			bettors[t.User] = true
			total.add(t)
			return nil
		}); err != nil {
			return err
		}
		if len(bettors) >= minPublicFGB {
			total.rate()
			out.PublicFinance = total
		}
		return nil
	})
	return
}

func IsRacingMissing(err error) bool { return errors.Is(err, ErrFinanceMissing) }
