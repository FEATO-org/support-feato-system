package usecase

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

type RacingTrial struct {
	Period                                                                         RacingPeriod
	AsOf                                                                           time.Time
	Completed, AwaitingSettlement, Refunded, ScheduledOrOpen, Starts, FavoriteWins int
	PreActivationSkipped                                                           int
	FavoriteWinRate, UniformRaceROI, EqualEntrantROI, FixedFavoriteROI             *float64
	RaceGroups                                                                     map[string]int
	Trading                                                                        map[string]*RacingTotals
	Participation                                                                  TrialParticipation
	Ledger                                                                         RacingBankDelta
	NetWorth, Debt                                                                 *TrialQuantiles
	StakeHHI                                                                       *float64
	Missing                                                                        map[string]string
}

type TrialParticipation struct {
	Accounts, Joined, Active, Dormant, New, Leaves, Rejoins int
	ActiveAtStart, RetainedActive                           int
	Retention                                               *float64
	LifetimeRoleGranted, LifetimeRoleEscaped, RoleDesired   int64
}

type TrialQuantiles struct{ P10, P25, Median, P75, P90 int64 }

type trialRace struct{ entries map[int][]string }

type trialAccount struct {
	opened, purchaseAt time.Time
	joined             bool
	balance            fgb.Balances
}

func (a trialAccount) active(at time.Time) bool {
	return fgb.Active(a.joined, a.opened, a.purchaseAt, at)
}

func (a *trialAccount) observe(l RacingLedgerRow) {
	switch l.Kind {
	case "grant":
		a.opened = l.At
		a.joined = true
	case "join":
		a.joined = true
	case "leave":
		a.joined = false
	case "reserve":
		a.purchaseAt = l.At
	}
	a.balance = l.After
}

func probabilityRatio(numerator float64, denominator int) *float64 {
	if denominator == 0 {
		return nil
	}
	result := numerator / float64(denominator)
	return &result
}

func trialQuantiles(values []int64) *TrialQuantiles {
	if len(values) == 0 {
		return nil
	}
	slices.Sort(values)
	at := func(p float64) int64 { return values[int(math.Round(float64(len(values)-1)*p))] }
	return &TrialQuantiles{at(.10), at(.25), at(.5), at(.75), at(.90)}
}

func trialOddsBand(n int) string {
	switch {
	case n < 20:
		return "1.1-1.9"
	case n < 50:
		return "2.0-4.9"
	case n < 100:
		return "5.0-9.9"
	case n < 200:
		return "10.0-19.9"
	case n < 500:
		return "20.0-49.9"
	case n < 1000:
		return "50.0-99.9"
	default:
		return "100.0"
	}
}

func (s *RacingRead) TrialReport(ctx context.Context, p RacingPeriod, lastWeek bool) (out RacingTrial, err error) {
	err = s.store.View(ctx, func(tx RacingReadSnapshot) error {
		if lastWeek {
			p = racingWeekPeriod(tx.Now().AddDate(0, 0, -7))
		}
		out = RacingTrial{Period: p, AsOf: tx.Now(), RaceGroups: map[string]int{}, Trading: map[string]*RacingTotals{"all": {}},
			Missing: map[string]string{
				"rejected_purchases":          "P3 does not persist rejected purchase attempts",
				"historical_role_transitions": "Only the current desired state and lifetime counters are persisted by P3",
				"unsold_schedule_slots":       "Race counts cover finance lifecycle rows; never-opened planned slots may have no row",
			}}
		classes := map[string]trialRace{}
		var randomROI, totalGross, favoriteGross float64
		if err := tx.WalkRaces(p, func(r FinanceRace) error {
			switch r.State {
			case Refunded:
				if r.PreActivationSkip {
					out.PreActivationSkipped++
				} else {
					out.Refunded++
				}
				return nil
			case ResultConfirmed, Cancelled:
				out.AwaitingSettlement++
				return nil
			case Settled:
			default:
				out.ScheduledOrOpen++
				return nil
			}
			if r.Input == nil || r.Result == nil || r.Odds == nil || len(r.Odds.Entries) == 0 || len(r.Result.Finish) == 0 {
				return ErrFinanceInvariant
			}
			odds := slices.Clone(r.Odds.Entries)
			slices.SortFunc(odds, func(a, b racing.OddsEntry) int {
				if a.Tenths != b.Tenths {
					return cmp.Compare(a.Tenths, b.Tenths)
				}
				return cmp.Compare(a.HorseID, b.HorseID)
			})
			winOddsVersion := r.Odds.Version
			if r.Odds.Standard != nil {
				winOddsVersion = racing.OddsVersion
			}
			out.Completed++
			out.Starts += len(odds)
			race := r.Input.Race
			for _, g := range []string{fmt.Sprintf("headcount/%d", len(odds)), fmt.Sprintf("div/%d", race.Division),
				fmt.Sprintf("distance_m/%d", race.Distance), "odds_version/" + winOddsVersion} {
				out.RaceGroups[g]++
			}
			if odds[0].HorseID == r.Result.Finish[0].HorseID {
				out.FavoriteWins++
				favoriteGross += float64(odds[0].Tenths) / 10
			}
			div := map[int]int{}
			for _, e := range r.Input.Entries {
				div[e.Horse.ID] = e.Horse.Division
			}
			class := trialRace{entries: map[int][]string{}}
			for i, e := range odds {
				if e.HorseID == r.Result.Finish[0].HorseID {
					totalGross += float64(e.Tenths) / 10
					randomROI += float64(e.Tenths) / float64(10*len(odds))
				}
				class.entries[e.HorseID] = []string{"popularity/" + strconv.Itoa(i+1), "odds_band/" + trialOddsBand(e.Tenths),
					"horse_div/" + strconv.Itoa(div[e.HorseID]), fmt.Sprintf("challenge/%t", race.Division == 1 && div[e.HorseID] == 2),
					"odds_version/" + winOddsVersion}
			}
			classes[r.ID] = class
			return nil
		}); err != nil {
			return err
		}
		out.UniformRaceROI = probabilityRatio(randomROI, out.Completed)
		out.EqualEntrantROI = probabilityRatio(totalGross, out.Starts)
		out.FixedFavoriteROI = probabilityRatio(favoriteGross, out.Completed)
		out.FavoriteWinRate = probabilityRatio(float64(out.FavoriteWins), out.Completed)
		stakes := map[string]int64{}
		if err := tx.WalkSettledTickets(p, "", func(t FinanceTicket) error {
			class, ok := classes[t.RaceID]
			if !ok {
				return ErrFinanceInvariant
			}
			keys := class.entries[t.HorseID]
			if t.Kind != "" && t.Kind != racing.TicketWin {
				keys = []string{"ticket_kind/" + string(t.Kind), "odds_version/" + t.OddsVersion, "odds_band/" + trialOddsBand(t.OddsTenths)}
			}
			if len(keys) == 0 {
				return ErrFinanceInvariant
			}
			if err := out.Trading["all"].add(t); err != nil {
				return err
			}
			stakes[t.User] += t.Stake
			for _, key := range keys {
				m := out.Trading[key]
				if m == nil {
					m = new(RacingTotals)
					out.Trading[key] = m
				}
				if err := m.add(t); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
		for _, t := range out.Trading {
			t.rate()
		}
		total := out.Trading["all"].Stake
		if total > 0 {
			values := make([]int64, 0, len(stakes))
			for _, stake := range stakes {
				values = append(values, stake)
			}
			slices.Sort(values)
			var hhi float64
			for _, stake := range values {
				share := float64(stake) / float64(total)
				hhi += share * share
			}
			out.StakeHHI = &hhi
		}
		return trialBank(tx, &out)
	})
	return
}

func trialBank(tx RacingReadSnapshot, report *RacingTrial) error {
	p := report.Period
	end := tx.Now()
	if !p.To.IsZero() && p.To.Before(end) {
		end = p.To
	}
	before := map[string]trialAccount{}
	after := map[string]trialAccount{}
	// Keep boundary snapshots separately. Reading the ledger from inception
	// permits historical participation and net worth without exporting user IDs.
	err := tx.WalkLedger(RacingPeriod{To: end}, "", func(l RacingLedgerRow) error {
		if !p.From.IsZero() && l.At.Before(p.From) {
			a := before[l.User]
			a.observe(l)
			before[l.User] = a
		} else {
			report.Ledger.observe(l)
			switch l.Kind {
			case "grant":
				report.Participation.New++
			case "leave":
				report.Participation.Leaves++
			case "join":
				if !after[l.User].opened.Equal(l.At) {
					report.Participation.Rejoins++
				}
			}
		}
		a := after[l.User]
		a.observe(l)
		after[l.User] = a
		return nil
	})
	if err != nil {
		return err
	}
	var net, debt []int64
	for user, a := range after {
		s := &report.Participation
		s.Accounts++
		if a.joined {
			s.Joined++
		}
		active := a.active(end)
		if active {
			s.Active++
		} else if a.joined {
			s.Dormant++
		}
		if before[user].active(p.From) {
			s.ActiveAtStart++
			if active {
				s.RetainedActive++
			}
		}
		net = append(net, a.balance.NetWorth())
		debt = append(debt, a.balance.Debt)
	}
	report.Participation.Retention = probabilityRatio(float64(report.Participation.RetainedActive), report.Participation.ActiveAtStart)
	report.NetWorth, report.Debt = trialQuantiles(net), trialQuantiles(debt)
	accounts, err := tx.Accounts()
	if err != nil {
		return err
	}
	for _, a := range accounts {
		report.Participation.LifetimeRoleGranted += a.Role.Granted
		report.Participation.LifetimeRoleEscaped += a.Role.Escaped
		if a.Role.Desired {
			report.Participation.RoleDesired++
		}
	}
	return nil
}

// TrialWeek converts an optional Monday key to its JST reporting period.
func TrialWeek(monday string) (RacingPeriod, error) {
	at, err := financeWeek(strings.TrimSpace(monday))
	if err != nil {
		return RacingPeriod{}, err
	}
	return racingWeekPeriod(at), nil
}
