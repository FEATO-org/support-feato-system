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

// RacingRecord is a single denominator, either all starts or one independent
// bucket. Only a race with a saved, valid place market contributes to PlaceStarts.
type RacingRecord struct {
	Starts, Wins, Seconds, Thirds, Others int
	PlaceStarts, PlaceHits, Generated     int
	Grades                                map[string]int
}

func (p *RacingRecord) observe(s RacingStart) {
	p.Starts++
	if s.Generated {
		p.Generated++
	}
	if s.PlaceCutoff > 0 {
		p.PlaceStarts++
		if s.Rank <= s.PlaceCutoff {
			p.PlaceHits++
		}
	}
	switch s.Rank {
	case 1:
		p.Wins++
		if s.Grade != "" && s.Grade != "none" {
			if p.Grades == nil {
				p.Grades = map[string]int{}
			}
			p.Grades[s.Grade]++
		}
	case 2:
		p.Seconds++
	case 3:
		p.Thirds++
	default:
		p.Others++
	}
}

// WinRate retains the ranking contract (only records with >= 5 starts qualify).
func (p RacingRecord) WinRate() float64 {
	if p.Starts == 0 {
		return 0
	}
	return float64(p.Wins) / float64(p.Starts)
}

type RacingRates struct{ Win, TopTwo, TopThree, Place *float64 }

// Rates never turns a missing observation into a loss or sums rounded rates.
func (p RacingRecord) Rates() RacingRates {
	ratio := func(n, d int) *float64 {
		if d == 0 {
			return nil
		}
		v := float64(n) / float64(d)
		return &v
	}
	return RacingRates{
		Win: ratio(p.Wins, p.Starts), TopTwo: ratio(p.Wins+p.Seconds, p.Starts),
		TopThree: ratio(p.Wins+p.Seconds+p.Thirds, p.Starts), Place: ratio(p.PlaceHits, p.PlaceStarts),
	}
}

// RacingPerformance uses the same keys as each entrant's RacingTerms.
// Missing map keys have the zero record, i.e. no starts, not a 0% rate.
type RacingPerformance struct {
	RacingRecord
	ByDistance, ByMeters, ByCourse, ByDivision, ByHorseDivision map[int]RacingRecord
	ByDirection, ByGoing, ByWeather                             map[string]RacingRecord
	ByRest                                                      map[racing.RestInterval]RacingRecord
	Styles                                                      RacingObservedStyles
}

type RacingObservedStyles struct {
	Observed int
	Counts   [4]int // 逃げ・先行・差し・追込。未観測はどの脚質にも算入しない。
}

func (s RacingObservedStyles) Leaders() []int {
	var out []int
	for i, count := range s.Counts {
		if count > 0 && count == slices.Max(s.Counts[:]) {
			out = append(out, i)
		}
	}
	return out
}

func observeBucket[K comparable](b *map[K]RacingRecord, key K, detail RacingStart) {
	if *b == nil {
		*b = make(map[K]RacingRecord)
	}
	m := (*b)[key]
	m.observe(detail)
	(*b)[key] = m
}

func (p *RacingPerformance) observe(s RacingStart) {
	p.RacingRecord.observe(s)
	observeBucket(&p.ByDistance, s.DistanceGroup(), s)
	observeBucket(&p.ByMeters, s.Distance, s)
	observeBucket(&p.ByDirection, s.Direction, s)
	observeBucket(&p.ByGoing, s.Going, s)
	observeBucket(&p.ByWeather, s.Weather, s)
	observeBucket(&p.ByCourse, s.CourseID, s)
	observeBucket(&p.ByDivision, s.RaceDivision, s)
	observeBucket(&p.ByHorseDivision, s.HorseDivision, s)
	observeBucket(&p.ByRest, s.Rest, s)
	if s.ObservedStyle != nil {
		p.Styles.Observed++
		p.Styles.Counts[*s.ObservedStyle]++
	}
}

// RacingTerms contains no outcome, internal score, aptitude or realized state.
// Rest and Interval use the planned start on the target and actual starts on history.
type RacingTerms struct {
	Number, RaceDivision, Distance, CourseID int
	Course, Direction, Going, Weather        string
	Rest                                     racing.RestInterval
	Interval                                 time.Duration
	Evaluation, Comment                      string
	OddsTenths, OddsRank                     int
}

func (t RacingTerms) DistanceGroup() int {
	if t.Distance <= 0 {
		return -1
	}
	return racing.DistanceGroup(t.Distance)
}

type RacingStart struct {
	RacingTerms
	RaceID, Name, Horse, Trainer      string
	HorseID, HorseDivision, TrainerID int
	Start                             time.Time
	Rank, Field                       int
	Grade, Gap                        string
	PlaceCutoff                       int
	ObservedStyle                     *int
	Generated                         bool
	ScheduledOnly                     bool // 旧記録で実発走が欠測。一般プロフィールに限り予定日で扱う。
}

type RacingProfile struct {
	ID                  int
	Name, Sex, Trainer  string
	Division, TrainerID int
	Horses              []string
	Target              *RacingTerms
	Total, FourWeeks    RacingPerformance
	Recent              []RacingStart
}

func (p *RacingProfile) observe(recent RacingPeriod, detail RacingStart) {
	p.Total.observe(detail)
	if !detail.Start.Before(recent.From) && detail.Start.Before(recent.To) {
		p.FourWeeks.observe(detail)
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
	ctx := RacingAsOf{AsOf: tx.Now()}
	return racingProfileBatch(tx, &ctx, trainer)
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
	Generated    int `json:",omitempty"`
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
			out = append(out, RacingRank{Rank: rank, Name: p.Name, Starts: p.Total.Starts, Wins: p.Total.Wins, Generated: p.Total.Generated})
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
					return m.add(t)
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
				if m == nil || m.Bets < RacingROIMinTickets {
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
