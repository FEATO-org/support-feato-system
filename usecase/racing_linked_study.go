package usecase

import (
	"fmt"
	"io"
	"maps"
	"math"
	"math/rand/v2"
	"sort"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// 買い目ごとの等額評価と、実際に残高で制約した口座評価を分ける。
// 全通りを一度に買う戦略ではなく、無作為抽出の母集団の較正を測る。
type LinkedPriceBin struct {
	Events, Hits, AtCap, SafetyClips int64
	Probability, ExpectedTenths      float64
	ReturnedTenths                   int64
}

type LinkedAccountSample struct {
	Stake, Payout, Tickets, Hits, Insufficient int64
	Loan, Repaid, Debt, Available, RoleWeeks   int64
	Weeks, Low, High                           int64
	Gross                                      map[int64]int64
}

type LinkedSample struct {
	Bins       map[string]LinkedPriceBin
	Strategies map[string]LinkedAccountSample
}

type LinkedStudy struct {
	Header            StandardDatasetHeader
	Races, ChangedWin int
	Digests           map[racing.StandardProfile]string
	Cutoffs           map[int]map[int]LinkedSample
}

type linkedQuote struct {
	rule   racing.StandardRule
	tenths int
	hit    bool
}

type linkedStrategy struct {
	accounts         [20]StandardEconomicAgent
	previous         [20]int64
	weeks, low, high int64
	gross            map[int64]int64
}

type linkedCap struct {
	ceiling int
	bins    map[string]LinkedPriceBin
	plans   map[string]*linkedStrategy
}

func newLinkedCap(ceiling int) *linkedCap {
	c := &linkedCap{ceiling: ceiling, bins: map[string]LinkedPriceBin{}, plans: map[string]*linkedStrategy{}}
	for _, name := range []string{"random", "top", "tail", "winPlace", "mixed", "four", "five", "topMixed"} {
		p := &linkedStrategy{gross: map[int64]int64{}}
		for i := range p.accounts {
			p.accounts[i].Balance.Available = fgb.InitialGrant().Available
		}
		c.plans[name] = p
	}
	return c
}

func (c *linkedCap) sample() LinkedSample {
	s := LinkedSample{Bins: maps.Clone(c.bins), Strategies: map[string]LinkedAccountSample{}}
	for name, p := range c.plans {
		row := LinkedAccountSample{Weeks: p.weeks, Low: p.low, High: p.high, Gross: maps.Clone(p.gross)}
		for _, a := range p.accounts {
			row.Stake += a.Stake
			row.Payout += a.Payout
			row.Tickets += a.Bets
			row.Hits += a.WinningTickets
			row.Insufficient += a.Insufficient
			row.Loan += a.Loan
			row.Repaid += a.Repayment
			row.Debt += a.Balance.Debt
			row.Available += a.Balance.Available
			row.RoleWeeks += a.Role.Total
		}
		s.Strategies[name] = row
	}
	return s
}

func (c *linkedCap) observe(keys []string, prob float64, q linkedQuote, raw int) {
	price := min(q.tenths, c.ceiling)
	for _, key := range keys {
		b := c.bins[key]
		b.Events++
		b.Probability += prob
		b.ExpectedTenths += prob * float64(price)
		if q.hit {
			b.Hits++
			b.ReturnedTenths += int64(price)
		}
		if price == c.ceiling {
			b.AtCap++
		}
		if price < min(raw, c.ceiling) {
			b.SafetyClips++
		}
		c.bins[key] = b
	}
}

func (p *linkedStrategy) play(i int, at time.Time, opening time.Time, cap int, plan []linkedQuote) error {
	a := &p.accounts[i]
	apply := func(d fgb.Delta) error {
		var err error
		a.Balance, err = fgb.Apply(a.Balance, d)
		return err
	}
	// 14枠版：昼の前に日付境界、日曜夜の後に週次返済。
	day := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, financeJST)
	if at.Hour() == 12 && fgb.Active(true, opening, a.LastPurchase, day) || len(plan) > 0 && !fgb.Active(true, opening, a.LastPurchase, at) {
		d := fgb.Loan(a.Balance)
		if err := apply(d); err != nil {
			return err
		}
		a.Loan += d.Debt
	}
	if len(plan) > 0 {
		// 不足時は末尾の点数を減らし、全額を同じ枠内で10単位均等配分。
		budget := min(fgb.StandardStakeLimit, a.Balance.Available)
		n := min(len(plan), int(budget/fgb.StakeUnit))
		if n == 0 {
			a.Insufficient++
		} else {
			per := budget / int64(n) / fgb.StakeUnit * fgb.StakeUnit
			if !fgb.ValidStakeForLimit(per, fgb.StandardStakeLimit) || per*int64(n) > fgb.StandardStakeLimit {
				return ErrFinanceInvariant
			}
			for range n {
				if err := apply(fgb.Reserve(per)); err != nil {
					return err
				}
				a.LastPurchase = at
				a.Stake += per
				a.Bets++
			}
			for _, q := range plan[:n] {
				d := fgb.Forfeit(per)
				if q.hit {
					maximum := q.rule.MaxTenths
					if q.rule.Kind == racing.TicketTrifecta {
						maximum = cap
					}
					payout, err := fgb.PayoutForStandardContract(per, min(maximum, q.tenths), q.rule.MinTenths, maximum, fgb.StandardStakeLimit)
					if err != nil {
						return err
					}
					d.Available = payout
					a.Payout += payout
					a.WinningTickets++
					p.gross[payout]++
				}
				if err := apply(d); err != nil {
					return err
				}
			}
		}
	}
	if at.Weekday() == time.Sunday && at.Hour() == 21 {
		profit := a.Payout - a.Stake - p.previous[i]
		p.previous[i] = a.Payout - a.Stake
		if fgb.Active(true, opening, a.LastPurchase, at) {
			// #75 は達成週だけを観測。報奨金を入金して翌週の行動を変えない。
			p.weeks++
			if profit >= 5000 {
				p.high++
			} else if profit >= 1000 {
				p.low++
			}
			d := fgb.Repay(a.Balance)
			if err := apply(d); err != nil {
				return err
			}
			a.Repayment -= d.Debt
			role, err := a.Role.Weekly(a.Balance.Debt)
			if err != nil {
				return err
			}
			a.Role = role
		}
		if a.Balance.Held != 0 || a.Balance.Debt != a.Loan-a.Repayment || a.Balance.NetWorth() != fgb.InitialGrant().Available+a.Payout-a.Stake {
			return ErrFinanceInvariant
		}
	}
	return nil
}

func linkedBand(p float64) string {
	switch {
	case p < .001:
		return "p<.001"
	case p < .005:
		return "p<.005"
	case p < .02:
		return "p<.02"
	case p < .1:
		return "p<.1"
	default:
		return "p>=.1"
	}
}

// AnalyzeTrifecta は同一競走・同一の抽選を全上限で共有。上限以外が同一で
// min(上限, 共通Q上限, 価格) は可換なので最大候補の凍結表から下方にだけ制限する。
func AnalyzeTrifecta(in io.Reader) (LinkedStudy, error) {
	report := LinkedStudy{Cutoffs: map[int]map[int]LinkedSample{}, Digests: map[racing.StandardProfile]string{}}
	var caps []*linkedCap
	const profile racing.StandardProfile = "r4x1-b-t1000-v1"
	for _, id := range []racing.StandardProfile{"r4x1-b-t100-v1", "r4x1-b-t500-v1", profile} {
		spec, err := racing.StandardProfileSpecification(id)
		if err != nil {
			return report, err
		}
		report.Digests[id] = racing.StandardProfileDigest(id)
		caps = append(caps, newLinkedCap(spec.TrifectaCeiling))
	}
	spec, err := racing.StandardProfileSpecification(profile)
	if err != nil {
		return report, err
	}
	opening := time.Date(2027, 1, 4, 0, 0, 0, 0, financeJST)
	rng := rand.New(rand.NewPCG(73, 1))
	sample := func(week int) {
		report.Cutoffs[week] = map[int]LinkedSample{}
		for _, cap := range caps {
			report.Cutoffs[week][cap.ceiling/10] = cap.sample()
		}
	}
	index := 0
	header, count, err := ReadStandardDataset(in, func(race StandardDatasetRace) error {
		at := race.Start.In(financeJST)
		want := opening.AddDate(0, 0, index/2).Add([]time.Duration{12*time.Hour + 30*time.Minute, 21 * time.Hour}[index%2])
		if !at.Equal(want) || race.Week != index/14 {
			return fmt.Errorf("expected consecutive 14-slot schedule at race %d", index)
		}
		snapshot := racing.OddsSnapshot{Version: racing.OddsVersion, RaceID: "study", Entries: race.Entries}
		sales := racing.StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true, Trifecta: true}
		if err := racing.FreezeCertifiedOdds(&snapshot, sales, profile); err != nil {
			return err
		}
		d, err := racing.NewDepthRankDistribution(race.Entries, spec.Temperatures)
		if err != nil {
			return err
		}
		order := append([]racing.OddsEntry(nil), snapshot.Entries...)
		sort.Slice(order, func(i, j int) bool {
			if order[i].Tenths == order[j].Tenths {
				return order[i].HorseID < order[j].HorseID
			}
			return order[i].Tenths < order[j].Tenths
		})
		for i, e := range snapshot.Entries {
			if e.Tenths != race.Entries[i].Tenths {
				report.ChangedWin++
			}
		}
		top3 := [3]int{order[0].HorseID, order[1].HorseID, order[2].HorseID}
		rules := map[racing.StandardKind]racing.StandardRule{}
		for _, r := range snapshot.Standard.Rules {
			rules[r.Kind] = r
		}
		markets := map[racing.StandardKind][]linkedQuote{}
		var best, worst linkedQuote
		var sum, highest float64
		lowest := 2.0
		hits := 0
		field, division := fmt.Sprint("field/", len(race.Entries)), fmt.Sprint("div/", race.Division)
		for _, price := range snapshot.Standard.Prices {
			rule := rules[price.Kind]
			q := linkedQuote{rule, price.Tenths, rule.Hit(price.Selection, race.Finish)}
			if price.Kind == racing.TicketTrifecta {
				i := len(markets[price.Kind])
				if i >= len(d.Third) || d.Third[i].Horses != [3]int(price.Selection) {
					return ErrFinanceInvariant
				}
				p := d.Third[i].Probability
				sum += p
				if q.hit {
					hits++
				}
				if p > highest {
					highest, best = p, q
				}
				if p < lowest {
					lowest, worst = p, q
				}
				pop := "other"
				if d.Third[i].Horses == top3 {
					pop = "favorite123"
				} else if price.Selection[0] == top3[0] {
					pop = "favoriteFirst"
				}
				raw, err := racing.PriceTenths(p, spec.TrifectaCoefficient, 11, spec.TrifectaCeiling)
				if err != nil {
					return err
				}
				keys := []string{"all", field, division, pop, linkedBand(p)}
				for _, cap := range caps {
					cap.observe(keys, p, q, raw)
				}
			}
			markets[price.Kind] = append(markets[price.Kind], q)
		}
		if hits != 1 || math.Abs(sum-1) > 1e-12 || len(markets[racing.TicketTrifecta]) != len(d.Third) {
			return ErrFinanceInvariant
		}
		if len(markets[racing.TicketWin]) == 0 || len(markets[racing.TicketQuinella]) == 0 || len(markets[racing.TicketExacta]) == 0 ||
			len(race.Entries) >= 5 && len(markets[racing.TicketPlace]) == 0 {
			return fmt.Errorf("missing comparison market at race %d", index)
		}
		draw := func(k racing.StandardKind) linkedQuote {
			options := markets[k]
			return options[rng.IntN(len(options))]
		}
		for i := range 20 {
			participate := rng.IntN(10) != 0
			win, tri := draw(racing.TicketWin), draw(racing.TicketTrifecta)
			wp := []linkedQuote{win}
			if len(markets[racing.TicketPlace]) > 0 {
				wp = append(wp, draw(racing.TicketPlace))
			}
			// 追加した券が他の混合条件の同じ配列を上書きしないようにする。
			wp = wp[:len(wp):len(wp)]
			four := append(wp, draw(racing.TicketQuinella), draw(racing.TicketExacta))
			plans := map[string][]linkedQuote{
				"random": {tri}, "top": {best}, "tail": {worst},
				"winPlace": wp, "mixed": append(wp, tri), "topMixed": append(wp, best),
				"four": four, "five": append(four, tri),
			}
			for _, cap := range caps {
				for name, p := range cap.plans {
					plan := plans[name]
					if !participate {
						plan = nil
					}
					if err := p.play(i, at, opening, cap.ceiling, plan); err != nil {
						return err
					}
				}
			}
		}
		index++
		if index == 52*14 {
			sample(52)
		}
		return nil
	})
	if err != nil {
		return report, err
	}
	if count != header.Weeks*14 || header.ScheduleVersion != racing.SlotScheduleVersion || header.EngineVersion != racing.EngineVersion || header.ConfigVersion != racing.EngineConfigVersion2 || header.MasterVersion != racing.V9MasterVersion || header.ConditionVersion != racing.ConditionVersion || header.OddsVersion != racing.OddsVersion {
		return report, fmt.Errorf("unexpected dataset contract")
	}
	report.Header, report.Races = header, count
	sample(header.Weeks)
	return report, nil
}
