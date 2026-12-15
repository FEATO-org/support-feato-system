package usecase

import (
	"fmt"
	"io"
	"maps"
	"math"
	"math/rand/v2"
	"slices"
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
	// 馬連・馬単等の比較専用。従来の三連単レポートの形式・ハッシュを維持する。
	Base90Tenths        int64   `json:",omitempty"`
	UnroundedTenths     float64 `json:",omitempty"`
	Even                int64   `json:",omitempty"`
	PlusOne             int64   `json:",omitempty"`
	ForcedPlusOneTenths int64   `json:",omitempty"`
	NoPlusOneTenths     int64   `json:",omitempty"`
	OrderedComparisons  int64   `json:",omitempty"`
	AboveTrifecta100    int64   `json:",omitempty"`
	AboveTrifecta500    int64   `json:",omitempty"`
}

type LinkedAccountSample struct {
	Stake, Payout, Tickets, Hits, Insufficient int64
	Loan, Repaid, Debt, Available, RoleWeeks   int64
	Weeks, Low, High                           int64
	Gross                                      map[int64]int64
	AccountROI                                 []float64 `json:",omitempty"`
	ThreePairRaces                             int64     `json:",omitempty"`
	ThreePairWins                              int64     `json:",omitempty"`
	ThreePairMax                               int64     `json:",omitempty"`
	JointRaces                                 int64     `json:",omitempty"`
	JointFourWins                              int64     `json:",omitempty"`
	JointFiveWins                              int64     `json:",omitempty"`
	JointMax                                   int64     `json:",omitempty"`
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
	budget                                             int64
	accounts                                           [20]StandardEconomicAgent
	previous                                           [20]int64
	weeks, low, high                                   int64
	threePairRaces, threePairWins, threePairMax        int64
	jointRaces, jointFourWins, jointFiveWins, jointMax int64
	gross                                              map[int64]int64
}

type linkedCap struct {
	market  racing.StandardKind
	ceiling int
	bins    map[string]LinkedPriceBin
	plans   map[string]*linkedStrategy
}

func newLinkedCap(market racing.StandardKind, ceiling int) *linkedCap {
	c := &linkedCap{market: market, ceiling: ceiling, bins: map[string]LinkedPriceBin{}, plans: map[string]*linkedStrategy{}}
	names := []string{"random", "top", "tail", "winPlace", "mixed", "four", "topMixed"}
	if market == racing.TicketTrifecta {
		names = append(names, "five")
	} else {
		names = append(names, "random300", "four300")
		if market == racing.TicketTrio {
			names = append(names, "five", "five300", "joint")
		}
		if market == racing.TicketWide {
			names = append(names, "five", "five300", "skipFour", "threePairs", "threePairs300")
		}
	}
	for _, name := range names {
		p := &linkedStrategy{gross: map[int64]int64{}, budget: fgb.StandardStakeLimit}
		if name == "random300" || name == "four300" || name == "five300" || name == "threePairs300" {
			// 金額枠だけの感度分析。形式2の過去価格を再計算しない。
			p.budget = fgb.LegacyStakeLimit
		}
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
		row.ThreePairRaces, row.ThreePairWins, row.ThreePairMax = p.threePairRaces, p.threePairWins, p.threePairMax
		row.JointRaces, row.JointFourWins, row.JointFiveWins, row.JointMax = p.jointRaces, p.jointFourWins, p.jointFiveWins, p.jointMax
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
			if c.market != racing.TicketTrifecta && a.Stake > 0 {
				row.AccountROI = append(row.AccountROI, 100*float64(a.Payout)/float64(a.Stake))
			}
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

func (p *linkedStrategy) play(i int, at time.Time, opening time.Time, cap *linkedCap, plan []linkedQuote) error {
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
		budget := min(p.budget, a.Balance.Available)
		n := min(len(plan), int(budget/fgb.StakeUnit))
		if n == 0 {
			a.Insufficient++
		} else {
			per := budget / int64(n) / fgb.StakeUnit * fgb.StakeUnit
			if !fgb.ValidStakeForLimit(per, fgb.StandardStakeLimit) || per*int64(n) > p.budget {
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
			hitsBefore, payoutBefore := a.WinningTickets, a.Payout
			for _, q := range plan[:n] {
				d := fgb.Forfeit(per)
				if q.hit {
					maximum := q.rule.MaxTenths
					if q.rule.Kind == cap.market {
						maximum = cap.ceiling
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
			// 混合試験の分母は同じ3頭で三連複1・ワイド3・三連単1を全て買えた口座競走だけ。
			if n == 5 && plan[0].rule.Kind == racing.TicketTrio {
				p.jointRaces++
				switch a.WinningTickets - hitsBefore {
				case 0, 1:
				case 4:
					p.jointFourWins++
				case 5:
					p.jointFiveWins++
				default:
					return ErrFinanceInvariant
				}
				p.jointMax = max(p.jointMax, a.Payout-payoutBefore)
			}
			if n == 3 && plan[0].rule.Kind == racing.TicketWide && plan[1].rule.Kind == racing.TicketWide && plan[2].rule.Kind == racing.TicketWide {
				p.threePairRaces++
				if a.WinningTickets-hitsBefore == 3 {
					p.threePairWins++
					p.threePairMax = max(p.threePairMax, a.Payout-payoutBefore)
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
		caps = append(caps, newLinkedCap(racing.TicketTrifecta, spec.TrifectaCeiling))
	}
	return analyzeLinked(in, report, profile, racing.TicketTrifecta, caps)
}

// 同じ14枠・実着順・口座系列で比較する。価格の上限変更は対象券種の試算に限定する。
func analyzeLinked(in io.Reader, report LinkedStudy, profile racing.StandardProfile, focus racing.StandardKind, caps []*linkedCap) (LinkedStudy, error) {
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
		sales := racing.StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true, Trifecta: focus == racing.TicketTrifecta || focus == racing.TicketTrio,
			Wide: focus == racing.TicketWide || focus == racing.TicketTrio, Trio: focus == racing.TicketTrio}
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
		var triples []racing.RankOutcome
		var widePairs map[[2]int]linkedQuote
		var trios map[[3]int]trioStudyQuote
		if focus == racing.TicketTrio {
			trios = make(map[[3]int]trioStudyQuote, len(d.Third)/6)
		}
		if focus == racing.TicketWide || focus == racing.TicketTrio {
			triples, err = linkedThirdSets(d)
			if err != nil {
				return err
			}
			widePairs = make(map[[2]int]linkedQuote, len(d.Second)/2)
		}
		var best, worst linkedQuote
		var sum, highest float64
		lowest := 2.0
		hits := 0
		field, division := fmt.Sprint("field/", len(race.Entries)), fmt.Sprint("div/", race.Division)
		for _, price := range snapshot.Standard.Prices {
			rule := rules[price.Kind]
			q := linkedQuote{rule, price.Tenths, rule.Hit(price.Selection, race.Finish)}
			if focus == racing.TicketTrio {
				if price.Kind == racing.TicketWide {
					widePairs[[2]int(price.Selection)] = q
				}
				if price.Kind == racing.TicketTrifecta {
					i := len(markets[price.Kind])
					if i >= len(d.Third) || d.Third[i].Horses != [3]int(price.Selection) {
						return ErrFinanceInvariant
					}
				}
			}
			if price.Kind == focus {
				var p float64
				keys := []string{"all", field, division}
				switch focus {
				case racing.TicketTrifecta:
					i := len(markets[price.Kind])
					if i >= len(d.Third) || d.Third[i].Horses != [3]int(price.Selection) {
						return ErrFinanceInvariant
					}
					p = d.Third[i].Probability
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
					keys = append(keys, pop, linkedBand(p))
					for _, cap := range caps {
						cap.observe(keys, p, q, raw)
					}
				case racing.TicketQuinella:
					p, err = observeQuinella(d, spec, snapshot.Standard.Certificate, price, &q, top3, keys, caps)
				case racing.TicketExacta:
					p, err = observeExacta(d, spec, snapshot.Standard.Certificate, price, &q, top3, keys, caps)
				case racing.TicketWide:
					p, err = observeWide(d, triples, spec, snapshot.Standard.Certificate, price, &q, top3, keys, caps)
					widePairs[[2]int(price.Selection)] = q
				case racing.TicketTrio:
					p, err = observeTrio(triples, len(trios), spec, snapshot.Standard.Certificate, price, &q, top3, keys, caps)
					trios[[3]int(price.Selection)] = trioStudyQuote{q, p}
				default:
					return ErrFinanceInvariant
				}
				if err != nil {
					return err
				}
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
			}
			markets[price.Kind] = append(markets[price.Kind], q)
		}
		expected, winning := len(d.Third), 1
		switch focus {
		case racing.TicketTrio:
			expected = len(triples)
			if err := compareTrioOrders(d.Third, markets[racing.TicketTrifecta], trios, caps); err != nil {
				return err
			}
		case racing.TicketWide:
			expected, winning = len(d.Second)/2, 3
		case racing.TicketQuinella:
			expected = len(d.Second) / 2
		case racing.TicketExacta:
			expected = len(d.Second)
		}
		if hits != winning || math.Abs(sum-float64(winning)) > 1e-12 || len(markets[focus]) != expected {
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
			win := draw(racing.TicketWin)
			// 三連単を発売しない比較でも同じ乱数位置から複勝・馬連・馬単を抽選。
			third := rng.IntN(len(d.Third))
			wp := []linkedQuote{win}
			if len(markets[racing.TicketPlace]) > 0 {
				wp = append(wp, draw(racing.TicketPlace))
			}
			// 追加した券が他の混合条件の同じ配列を上書きしないようにする。
			wp = wp[:len(wp):len(wp)]
			pair, ordered := draw(racing.TicketQuinella), draw(racing.TicketExacta)
			four := append(wp, pair, ordered)
			var wide []linkedQuote
			selected := pair
			switch focus {
			case racing.TicketTrifecta:
				selected = markets[focus][third]
			case racing.TicketExacta:
				selected = ordered
			case racing.TicketWide, racing.TicketTrio:
				wide, err = widePairPlan(d.Third[third].Horses, widePairs)
				if err != nil {
					return err
				}
				selected = wide[0]
				if focus == racing.TicketTrio {
					// 一様に選んだ着順を集合へ射影すれば、6順列ずつなので集合も一様。
					h := d.Third[third].Horses
					slices.Sort(h[:])
					selected = trios[h].linkedQuote
				}
			}
			plans := map[string][]linkedQuote{
				"random": {selected}, "top": {best}, "tail": {worst},
				"winPlace": wp, "mixed": append(wp, selected), "topMixed": append(wp, best),
				"four": four,
			}
			if focus == racing.TicketTrifecta {
				plans["five"] = append(four, selected)
			} else {
				plans["random300"], plans["four300"] = plans["random"], four
				if focus == racing.TicketTrio {
					five := append(four, selected)
					plans["five"], plans["five300"] = five, five
					plans["joint"] = []linkedQuote{selected, wide[0], wide[1], wide[2], markets[racing.TicketTrifecta][third]}
				}
				if focus == racing.TicketWide {
					five := append(four, selected)
					plans["five"], plans["five300"], plans["skipFour"] = five, five, five
					if len(race.Entries) == 4 {
						plans["skipFour"] = four
					}
					plans["threePairs"], plans["threePairs300"] = wide, wide
				}
			}
			for _, cap := range caps {
				for name, p := range cap.plans {
					plan := plans[name]
					if !participate {
						plan = nil
					}
					if err := p.play(i, at, opening, cap, plan); err != nil {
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
