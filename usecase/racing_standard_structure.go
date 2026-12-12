package usecase

import (
	"fmt"
	"io"
	"strings"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

type StandardStructureCount struct {
	Races, GuaranteedProfit int64
}

type StandardStructureReport struct {
	Header      StandardDatasetHeader
	Races       int
	Temperature float64
	Mixed       StandardMixedStructure
	Mixed100    StandardMixedStructure
	Groups      map[string]*StandardStructureCount
}

// StandardMixedStructure classifies each four-market matrix as bounded by
// an expected-return certificate, having an integer witness, or unresolved
// by the bounded search.
type StandardMixedStructure struct {
	Certified, Witnesses, Unresolved int64
	WitnessMarketSets                map[string]int64
	WitnessFieldSizes                map[int]int64
	MaxWitnessMinProfit              int
}

type standardStructureTicket struct {
	rule      racing.StandardRule
	selection []int
	price     int
}

// AnalyzeStandardStructure checks one 10 F$ ticket on every selection in
// each individual market and pair of markets. It is a sample of allocations,
// not an integer-programming proof that other allocations cannot profit.
func AnalyzeStandardStructure(in io.Reader, temperature float64) (StandardStructureReport, error) {
	report := StandardStructureReport{Temperature: temperature, Groups: make(map[string]*StandardStructureCount),
		Mixed:    StandardMixedStructure{WitnessMarketSets: map[string]int64{}, WitnessFieldSizes: map[int]int64{}},
		Mixed100: StandardMixedStructure{WitnessMarketSets: map[string]int64{}, WitnessFieldSizes: map[int]int64{}}}
	header, count, err := ReadStandardDataset(in, func(race StandardDatasetRace) error {
		d, err := racing.NewRankDistribution(race.Entries, temperature)
		if err != nil {
			return err
		}
		ids := make([]int, len(race.Entries))
		for i, e := range race.Entries {
			ids[i] = e.HorseID
		}
		places := 2
		if len(ids) == 8 {
			places = 3
		}
		markets := make(map[racing.StandardKind][]standardStructureTicket)
		kinds := []racing.StandardKind{racing.TicketWin, racing.TicketPlace, racing.TicketQuinella, racing.TicketExacta}
		for _, kind := range kinds {
			selections, err := racing.StandardSelections(kind, ids)
			if err != nil {
				return err
			}
			for _, selection := range selections {
				price := 0
				if kind == racing.TicketWin {
					for _, entry := range race.Entries {
						if entry.HorseID == selection[0] {
							price = entry.Tenths
							break
						}
					}
				} else {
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
		var all []standardStructureTicket
		for _, kind := range kinds {
			all = append(all, markets[kind]...)
		}
		for _, run := range []struct {
			maxUnits int
			result   *StandardMixedStructure
		}{{30, &report.Mixed}, {100, &report.Mixed100}} {
			certified, profit, participating := checkMixedStandardStructureLimit(d, race.Entries, all, run.maxUnits)
			switch {
			case certified:
				run.result.Certified++
			case profit > 0:
				run.result.Witnesses++
				run.result.MaxWitnessMinProfit = max(run.result.MaxWitnessMinProfit, profit)
				run.result.WitnessFieldSizes[len(race.Entries)]++
				var labels []string
				for _, kind := range kinds {
					if participating[kind] {
						labels = append(labels, string(kind))
					}
				}
				run.result.WitnessMarketSets[strings.Join(labels, "+")]++
			default:
				run.result.Unresolved++
			}
		}

		for i, first := range kinds {
			for j := i; j < len(kinds); j++ {
				second := kinds[j]
				tickets := append([]standardStructureTicket(nil), markets[first]...)
				key := string(first)
				if i != j {
					tickets = append(tickets, markets[second]...)
					key = fmt.Sprintf("%s+%s", first, second)
				}
				if len(tickets) > 30 {
					continue
				}
				bin := report.Groups[key]
				if bin == nil {
					bin = &StandardStructureCount{}
					report.Groups[key] = bin
				}
				bin.Races++
				guaranteed := true
				for _, outcome := range d.Third {
					payout := 0
					for _, ticket := range tickets {
						if ticket.rule.Hit(ticket.selection, outcome.Horses[:]) {
							payout += ticket.price
						}
					}
					if payout <= len(tickets)*10 {
						guaranteed = false
						break
					}
				}
				if guaranteed {
					bin.GuaranteedProfit++
				}
			}
		}
		return nil
	})
	report.Header, report.Races = header, count
	return report, err
}

// checkMixedStandardStructure uses all legal top-three outcomes and integer
// payouts per 10 F$. The certificate minimizes an upper bound on the worst
// payout using a convex family of two outcome distributions. The search may
// only report a witness after verifying the minimum across all outcomes.
func checkMixedStandardStructure(d racing.RankDistribution, odds []racing.OddsEntry, tickets []standardStructureTicket) (bool, int, map[racing.StandardKind]bool) {
	return checkMixedStandardStructureLimit(d, odds, tickets, 30)
}

func checkMixedStandardStructureLimit(d racing.RankDistribution, odds []racing.OddsEntry, tickets []standardStructureTicket, maxUnits int) (bool, int, map[racing.StandardKind]bool) {
	base, legacy := map[int]float64{}, map[int]float64{}
	for _, row := range d.First {
		base[row.Horses[0]] = row.Probability
	}
	for _, entry := range odds {
		legacy[entry.HorseID] = entry.Probability
	}
	hits := make([][]int, len(tickets))
	var pl, reweighted [336]float64
	for j, result := range d.Third {
		id := result.Horses[0]
		pl[j] = result.Probability
		reweighted[j] = (result.Probability / base[id]) * legacy[id]
	}
	lower, upper := 0.0, 1.0
	for i, ticket := range tickets {
		var p1, p2 float64
		for j, result := range d.Third {
			if ticket.rule.Hit(ticket.selection, result.Horses[:]) {
				hits[i] = append(hits[i], j)
				p1 += pl[j]
				p2 += reweighted[j]
			}
		}
		start, end := float64(ticket.price)*p1, float64(ticket.price)*p2
		// The bounded exploratory check uses floating-point margins; unlike the
		// certified price validation it is not an exact safety proof.
		bound := 10 + 1.0/float64(maxUnits) - 1e-9
		switch {
		case start > bound && end > bound:
			lower, upper = 1, 0
		case start > bound:
			lower = max(lower, (start-bound)/(start-end))
		case end > bound:
			upper = min(upper, (bound-start)/(end-start))
		}
	}
	if lower <= upper {
		return true, 0, nil
	}
	horizons := []int{15, 30}
	if maxUnits == 100 {
		horizons = append(horizons, 100)
	}
	for _, horizon := range horizons {
		participating := make(map[racing.StandardKind]bool, 4)
		paid := make([]int, len(d.Third))
		deficit := make([]int, len(d.Third))
		for used := 1; used <= horizon; used++ {
			for i := range paid {
				deficit[i] = max(0, 10*horizon+1-paid[i])
			}
			best, score := -1, 0
			for i, ticket := range tickets {
				value := 0
				for _, j := range hits[i] {
					value += min(ticket.price, deficit[j])
				}
				if value > score {
					best, score = i, value
				}
			}
			if best < 0 {
				break
			}
			participating[tickets[best].rule.Kind] = true
			for _, j := range hits[best] {
				paid[j] += tickets[best].price
			}
			minimum := paid[0]
			for _, amount := range paid[1:] {
				minimum = min(minimum, amount)
			}
			if minimum > 10*used {
				return false, minimum - 10*used, participating
			}
		}
	}
	return false, 0, nil
}
