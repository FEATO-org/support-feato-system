package usecase

import (
	"fmt"
	"io"
	"math/rand"
	"sort"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

type StandardEconomicAgent struct {
	Balance                                                                      fgb.Balances
	Stake, Payout, Loan, Repayment, Bets, Insufficient, LoanDays, WinningTickets int64
	MaxPayout                                                                    int64
	Role                                                                         fgb.Role
	LastPurchase                                                                 time.Time
	weekStartBets                                                                int64
}

type StandardEconomicScenario struct {
	Name                                          string
	Agents                                        []StandardEconomicAgent
	WinningPayouts                                map[int64]int64
	Eligible5, Eligible10                         int
	EligibleAccountWeeks5, EligibleAccountWeeks10 int64
	Available, Debt, TopTwoAvailable              int64
}

type StandardEconomicReport struct {
	Header    StandardDatasetHeader
	Races     int
	Scenarios []StandardEconomicScenario
}

// AnalyzeStandardEconomy replays identical schedules for independent account
// states. It models 20 uniform-random participants per scenario, each seeking
// 100 F$ on 90% of races, and applies P3 daily loans and weekly repayment.
func AnalyzeStandardEconomy(in io.Reader, temperature float64) (StandardEconomicReport, error) {
	return AnalyzeLegacyStandardEconomy(in, temperature, 100)
}

// AnalyzeLegacyStandardEconomy replays the existing v1 single-win option at a
// legacy-sized budget. V0 is its single-win baseline.
func AnalyzeLegacyStandardEconomy(in io.Reader, temperature float64, budget int64) (StandardEconomicReport, error) {
	if !fgb.ValidStake(budget) {
		return StandardEconomicReport{}, fmt.Errorf("invalid legacy economic budget")
	}
	return analyzeStandardEconomy(in, temperature, "", "", budget, "uniform")
}

// AnalyzeCertifiedEconomy runs separate account state for each V0–V4 plan
// using the same participation and selection randomness, and frozen prices.
func AnalyzeCertifiedEconomy(in io.Reader, model, caps string, budget int64) (StandardEconomicReport, error) {
	return AnalyzeCertifiedEconomyStrategy(in, model, caps, budget, "uniform")
}

func AnalyzeCertifiedEconomyStrategy(in io.Reader, model, caps string, budget int64, strategy string) (StandardEconomicReport, error) {
	switch strategy {
	case "uniform", "favorite", "middle", "longshot", "all", "balance":
	default:
		return StandardEconomicReport{}, fmt.Errorf("unknown economic strategy")
	}
	if budget != 0 && (budget < 10 || budget > 1000 || budget%10 != 0) {
		return StandardEconomicReport{}, fmt.Errorf("invalid economic budget")
	}
	if _, err := racing.NewStandardProfile(model, caps); err != nil {
		return StandardEconomicReport{}, err
	}
	return analyzeStandardEconomy(in, 0, model, caps, budget, strategy)
}

func analyzeStandardEconomy(in io.Reader, temperature float64, model, caps string, requestedBudget int64, strategy string) (StandardEconomicReport, error) {
	var report StandardEconomicReport
	plans := [][]racing.StandardKind{
		{racing.TicketWin},
		{racing.TicketWin, racing.TicketWin, racing.TicketWin, racing.TicketWin, racing.TicketWin},
		{racing.TicketWin, racing.TicketPlace, racing.TicketWin, racing.TicketPlace, racing.TicketWin},
		{racing.TicketWin, racing.TicketQuinella, racing.TicketWin, racing.TicketQuinella, racing.TicketWin},
		{racing.TicketWin, racing.TicketExacta, racing.TicketWin, racing.TicketExacta, racing.TicketWin},
		{racing.TicketWin, racing.TicketPlace, racing.TicketQuinella, racing.TicketExacta, racing.TicketWin},
	}
	names := []string{"V0", "V1", "V2", "V3a", "V3b", "V4"}
	if strategy != "uniform" {
		for _, kind := range []racing.StandardKind{racing.TicketPlace, racing.TicketQuinella, racing.TicketExacta} {
			names = append(names, string(kind))
			plans = append(plans, []racing.StandardKind{kind})
		}
	}
	for i := range plans {
		scenario := StandardEconomicScenario{Name: names[i], Agents: make([]StandardEconomicAgent, 20), WinningPayouts: make(map[int64]int64)}
		for j := range scenario.Agents {
			scenario.Agents[j].Balance.Available = fgb.InitialGrant().Available
		}
		report.Scenarios = append(report.Scenarios, scenario)
	}
	location := time.FixedZone("JST", 9*60*60)
	opened := time.Date(2027, 1, 4, 0, 0, 0, 0, location)
	nextDay := opened
	apply := func(a *StandardEconomicAgent, delta fgb.Delta) error {
		b, err := fgb.Apply(a.Balance, delta)
		if err != nil {
			return err
		}
		a.Balance = b
		return nil
	}
	loan := func(a *StandardEconomicAgent) error {
		delta := fgb.Loan(a.Balance)
		if delta.Debt > 0 {
			a.Loan += delta.Debt
			a.LoanDays++
		}
		return apply(a, delta)
	}
	index := 0
	header, count, err := ReadStandardDataset(in, func(race StandardDatasetRace) error {
		at := race.Start.In(location)
		for !nextDay.After(at) {
			for i := range report.Scenarios {
				for j := range report.Scenarios[i].Agents {
					a := &report.Scenarios[i].Agents[j]
					if fgb.Active(true, opened, a.LastPurchase, nextDay) {
						if err := loan(a); err != nil {
							return err
						}
					}
				}
			}
			nextDay = nextDay.AddDate(0, 0, 1)
		}
		markets := make(map[racing.StandardKind][]standardStructureTicket)
		if model == "" {
			d, err := racing.NewRankDistribution(race.Entries, temperature)
			if err != nil {
				return err
			}
			ids := make([]int, len(race.Entries))
			win := make(map[int]int, len(ids))
			for i, e := range race.Entries {
				ids[i] = e.HorseID
				win[e.HorseID] = e.Tenths
			}
			places := 2
			if len(ids) == 8 {
				places = 3
			}
			for _, kind := range []racing.StandardKind{racing.TicketWin, racing.TicketPlace, racing.TicketQuinella, racing.TicketExacta} {
				selections, err := racing.StandardSelections(kind, ids)
				if err != nil {
					return err
				}
				for _, selection := range selections {
					price := win[selection[0]]
					if kind != racing.TicketWin {
						p, err := d.Probability(kind, selection, places)
						if err != nil {
							return err
						}
						ceiling := 1000
						if kind == racing.TicketQuinella {
							ceiling = 2500
						}
						if kind == racing.TicketExacta {
							ceiling = 5000
						}
						price, err = racing.PriceTenths(p, .90, 11, ceiling)
						if err != nil {
							return err
						}
					}
					markets[kind] = append(markets[kind], standardStructureTicket{racing.StandardRule{Kind: kind, Places: places}, selection, price})
				}
			}
		} else {
			profile, err := racing.NewStandardProfile(model, caps)
			if err != nil {
				return err
			}
			snapshot := racing.OddsSnapshot{RaceID: "validation", Version: racing.OddsVersion, Entries: race.Entries}
			if err := racing.FreezeCertifiedOdds(&snapshot, racing.StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true}, profile); err != nil {
				return err
			}
			rules := map[racing.StandardKind]racing.StandardRule{}
			for _, rule := range snapshot.Standard.Rules {
				rules[rule.Kind] = rule
			}
			for _, price := range snapshot.Standard.Prices {
				markets[price.Kind] = append(markets[price.Kind], standardStructureTicket{rules[price.Kind], price.Selection, price.Tenths})
			}
		}
		for agentIndex := 0; agentIndex < 20; agentIndex++ {
			random := rand.New(rand.NewSource(int64(index+1)*100003 + int64(agentIndex)*7919))
			if random.Intn(10) == 0 {
				continue
			}
			shuffled := make(map[racing.StandardKind][]standardStructureTicket)
			for _, kind := range []racing.StandardKind{racing.TicketWin, racing.TicketPlace, racing.TicketQuinella, racing.TicketExacta} {
				options := append([]standardStructureTicket(nil), markets[kind]...)
				switch strategy {
				case "favorite", "middle", "longshot":
					sort.SliceStable(options, func(i, j int) bool {
						if strategy == "longshot" {
							return options[i].price > options[j].price
						}
						return options[i].price < options[j].price
					})
					if strategy == "middle" && len(options) > 0 {
						mid := len(options) / 2
						options = append(append([]standardStructureTicket(nil), options[mid:]...), options[:mid]...)
					}
				default:
					random.Shuffle(len(options), func(i, j int) { options[i], options[j] = options[j], options[i] })
				}
				shuffled[kind] = options
			}
			for scenarioIndex, plan := range plans {
				a := &report.Scenarios[scenarioIndex].Agents[agentIndex]
				if !fgb.Active(true, opened, a.LastPurchase, at) {
					if err := loan(a); err != nil {
						return err
					}
				}
				agentBudget := requestedBudget
				if agentBudget == 0 {
					agentBudget = []int64{100, 300, 500, 1000}[agentIndex%4]
				}
				if strategy == "balance" {
					agentBudget = 1000
				}
				budget := min(agentBudget, a.Balance.Available/10*10)
				if budget < 10 {
					a.Insufficient++
					continue
				}
				if strategy == "all" {
					counts := make(map[racing.StandardKind]bool)
					var spread []racing.StandardKind
					for _, kind := range plan {
						if !counts[kind] {
							for range shuffled[kind] {
								spread = append(spread, kind)
							}
							counts[kind] = true
						}
					}
					// Buy the entire set only when every selection can be
					// covered with the required 10 F$ minimum.
					if int64(len(spread))*10 > budget {
						a.Insufficient++
						continue
					}
					plan = spread
				}
				points := min(len(plan), int(budget/10))
				selected := make([]standardStructureTicket, 0, points)
				counts := make(map[racing.StandardKind]int)
				for i := 0; i < points; i++ {
					kind := plan[i]
					if counts[kind] >= len(shuffled[kind]) {
						continue
					}
					choice := shuffled[kind][counts[kind]]
					counts[kind]++
					selected = append(selected, choice)
				}
				if len(selected) == 0 {
					continue
				}
				per := budget / int64(len(selected)) / 10 * 10
				for _, choice := range selected {
					if err := apply(a, fgb.Reserve(per)); err != nil {
						return err
					}
					a.LastPurchase = at
					a.Stake += per
					a.Bets++
					if choice.rule.Hit(choice.selection, race.Finish) {
						var payout int64
						var err error
						if model == "" {
							payout, err = fgb.StandardPayout(per, choice.price, 5000)
						} else {
							payout, err = fgb.PayoutForStandardContract(per, choice.price, 10, choice.rule.MaxTenths, 1000)
						}
						if err != nil {
							return err
						}
						if err := apply(a, fgb.Delta{Available: payout, Held: -per}); err != nil {
							return err
						}
						a.Payout += payout
						a.WinningTickets++
						report.Scenarios[scenarioIndex].WinningPayouts[payout]++
						a.MaxPayout = max(a.MaxPayout, payout)
					} else if err := apply(a, fgb.Forfeit(per)); err != nil {
						return err
					}
				}
			}
		}
		if at.Weekday() == time.Sunday && at.Hour() == 21 {
			for i := range report.Scenarios {
				scenario := &report.Scenarios[i]
				for j := range scenario.Agents {
					a := &scenario.Agents[j]
					weeklyBets := a.Bets - a.weekStartBets
					if weeklyBets >= 5 {
						scenario.EligibleAccountWeeks5++
					}
					if weeklyBets >= 10 {
						scenario.EligibleAccountWeeks10++
					}
					a.weekStartBets = a.Bets
					if !fgb.Active(true, opened, a.LastPurchase, at) {
						continue
					}
					delta := fgb.Repay(a.Balance)
					if err := apply(a, delta); err != nil {
						return err
					}
					a.Repayment -= delta.Debt
					role, err := a.Role.Weekly(a.Balance.Debt)
					if err != nil {
						return err
					}
					a.Role = role
				}
			}
		}
		index++
		return nil
	})
	report.Header, report.Races = header, count
	for i := range report.Scenarios {
		scenario := &report.Scenarios[i]
		var highest, second int64
		for _, a := range scenario.Agents {
			if a.Bets >= 5 {
				scenario.Eligible5++
			}
			if a.Bets >= 10 {
				scenario.Eligible10++
			}
			scenario.Available += a.Balance.Available
			scenario.Debt += a.Balance.Debt
			if a.Balance.Available >= highest {
				second, highest = highest, a.Balance.Available
			} else {
				second = max(second, a.Balance.Available)
			}
		}
		scenario.TopTwoAvailable = highest + second
		sort.Slice(report.Scenarios[i].Agents, func(a, b int) bool {
			return report.Scenarios[i].Agents[a].Balance.NetWorth() < report.Scenarios[i].Agents[b].Balance.NetWorth()
		})
	}
	if err != nil {
		return report, fmt.Errorf("economic replay: %w", err)
	}
	return report, nil
}
