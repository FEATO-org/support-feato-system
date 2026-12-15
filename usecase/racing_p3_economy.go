package usecase

import (
	"fmt"
	"math/rand"
	"sort"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// P3EconomicAgent records the complete final distribution for each strategy.
type P3EconomicAgent struct {
	ID                                                     int
	Strategy                                               string
	Balance                                                fgb.Balances
	Role                                                   fgb.Role
	Stake, Payout, Loan, Repayment, Refund                 int64
	LoanDays, Bets, Refunds, Insufficient, Leaves, Rejoins int64
	LastPurchase                                           time.Time
}

type P3EconomicWeek struct {
	Week                                                            int
	Strategy                                                        string
	Agents                                                          int
	Available, Held, Debt, NetWorth, Stake, Payout, Loan, Repayment int64
	Desired, LoanDays, Insufficient                                 int64
}

type P3EconomyReport struct {
	Seed           int64
	CancelledRaces int
	Agents         []P3EconomicAgent
	Weeks          []P3EconomicWeek
	LedgerEntries  int64
	LedgerMismatch int64
}

type p3Agent struct {
	P3EconomicAgent
	joined             bool
	opened             time.Time
	lastLoanDate       string
	lastSettlementWeek int
	hasSettlement      bool
	ledger             fgb.Delta
}

type p3Economy struct {
	seed                            int64
	random                          *rand.Rand
	agents                          []p3Agent
	weeks                           []P3EconomicWeek
	nextDay                         time.Time
	raceCount, cancelled, weeksDone int
	ledgerEntries                   int64
}

func newP3Economy(seed int64) (*p3Economy, error) {
	location := time.FixedZone("JST", 9*60*60)
	opened := time.Date(2027, 1, 4, 0, 0, 0, 0, location)
	e := &p3Economy{seed: seed, random: rand.New(rand.NewSource(seed ^ 7000003)), nextDay: opened}
	strategies := []struct {
		name  string
		count int
	}{
		{"random_50", 20}, {"favorite_50", 15}, {"outsider_50", 15}, {"challenge_50", 15},
		{"rating_100", 15}, {"random_300", 10}, {"intermittent_100", 10},
	}
	for _, strategy := range strategies {
		for range strategy.count {
			a := p3Agent{P3EconomicAgent: P3EconomicAgent{ID: len(e.agents) + 1, Strategy: strategy.name}, joined: true, opened: opened}
			if err := e.apply(&a, fgb.InitialGrant()); err != nil {
				return nil, err
			}
			e.agents = append(e.agents, a)
		}
	}
	return e, nil
}

func (e *p3Economy) apply(a *p3Agent, d fgb.Delta) error {
	next, err := fgb.Apply(a.Balance, d)
	if err != nil {
		return err
	}
	a.Balance = next
	a.ledger.Available += d.Available
	a.ledger.Held += d.Held
	a.ledger.Debt += d.Debt
	e.ledgerEntries++
	if a.Balance.Available != a.ledger.Available || a.Balance.Held != a.ledger.Held || a.Balance.Debt != a.ledger.Debt {
		return fmt.Errorf("economic ledger mismatch")
	}
	return nil
}

func (e *p3Economy) loan(a *p3Agent, at time.Time) error {
	date := at.In(e.nextDay.Location()).Format("2006-01-02")
	if a.lastLoanDate == date {
		return nil
	}
	delta := fgb.Loan(a.Balance)
	if delta.Available == 0 {
		return nil
	}
	a.lastLoanDate = date
	before := a.Balance.NetWorth()
	if err := e.apply(a, delta); err != nil {
		return err
	}
	if before != a.Balance.NetWorth() {
		return fmt.Errorf("loan changed net worth")
	}
	a.Loan += delta.Debt
	a.LoanDays++
	return nil
}

func (e *p3Economy) race(input racing.EngineInput, result racing.EngineResult, odds racing.OddsSnapshot) error {
	at := input.Race.Start.In(e.nextDay.Location())
	return e.replayRace(input, result, odds, p3RacePlan{
		cancelled: (e.raceCount+1)%113 == 0, final: at.Weekday() == time.Sunday && at.Hour() == 21,
	})
}

// P3の従来検証は113戦ごとに中止。保存番組の比較では二重に中止を入れず、
// 実際の終端だけで返済する。参加抑制も競走結果や金融条件を変えない。
type p3RacePlan struct {
	cancelled, final bool
	absent           func(int) bool
}

func (e *p3Economy) replayRace(input racing.EngineInput, result racing.EngineResult, odds racing.OddsSnapshot, plan p3RacePlan) error {
	at := input.Race.Start.In(e.nextDay.Location())
	for !e.nextDay.After(at) {
		for i := range e.agents {
			a := &e.agents[i]
			if fgb.Active(a.joined, a.opened, a.LastPurchase, e.nextDay) {
				if err := e.loan(a, e.nextDay); err != nil {
					return err
				}
			}
		}
		e.nextDay = e.nextDay.AddDate(0, 0, 1)
	}
	week := int(racing.WeekStart(at).Sub(racing.WeekStart(e.agents[0].opened)).Hours() / 168)
	if at.Weekday() == time.Monday && at.Hour() == 12 {
		for i := range e.agents {
			a := &e.agents[i]
			if a.Strategy != "intermittent_100" {
				continue
			}
			// These agents leave for 8 weeks of every 16, preserving all balances.
			want := week%16 < 8
			if a.joined && !want {
				a.joined = false
				a.Role = a.Role.Leave()
				a.Leaves++
			}
			if !a.joined && want {
				a.joined = true
				a.Rejoins++
				if err := e.loan(a, at); err != nil {
					return err
				}
			}
		}
	}
	e.raceCount++
	cancelled := plan.cancelled
	if cancelled {
		e.cancelled++
	}
	ordered := append([]racing.OddsEntry(nil), odds.Entries...)
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].Tenths != ordered[j].Tenths {
			return ordered[i].Tenths < ordered[j].Tenths
		}
		return ordered[i].HorseID < ordered[j].HorseID
	})
	challenge := make(map[int]bool)
	for _, entry := range input.Entries {
		challenge[entry.Horse.ID] = input.Race.Division == 1 && entry.Horse.Division == 2
	}
	winner := result.Finish[0].HorseID
	for i := range e.agents {
		a := &e.agents[i]
		if !a.joined {
			continue
		}
		if a.Strategy == "intermittent_100" && e.random.Intn(8) != 0 {
			continue
		}
		if a.Strategy != "intermittent_100" && e.random.Intn(10) == 0 {
			continue
		}
		// 見送り時も選択乱数だけは消費し、後の参加者の抽選をずらさない。
		absent := plan.absent != nil && plan.absent(a.ID)
		if !absent && !fgb.Active(a.joined, a.opened, a.LastPurchase, at) {
			if err := e.loan(a, at); err != nil {
				return err
			}
		}
		choice := ordered[e.random.Intn(len(ordered))]
		stake := int64(50)
		switch a.Strategy {
		case "favorite_50":
			choice = ordered[0]
		case "outsider_50":
			choice = ordered[len(ordered)-1]
		case "challenge_50":
			candidates := make([]racing.OddsEntry, 0, 2)
			for _, o := range ordered {
				if challenge[o.HorseID] {
					candidates = append(candidates, o)
				}
			}
			if len(candidates) == 0 {
				continue
			}
			choice = candidates[e.random.Intn(len(candidates))]
		case "rating_100":
			// Use the published S–F rating and select uniformly among ties.
			ranks := map[string]int{"S": 0, "A": 1, "B": 2, "C": 3, "D": 4, "E": 5, "F": 6}
			best := 7
			var candidates []racing.OddsEntry
			for _, o := range ordered {
				if ranks[o.Rank] < best {
					best = ranks[o.Rank]
					candidates = candidates[:0]
				}
				if ranks[o.Rank] == best {
					candidates = append(candidates, o)
				}
			}
			choice = candidates[e.random.Intn(len(candidates))]
			stake = 100
		case "random_300":
			stake = 300
		case "random_limit":
			stake = odds.PurchaseLimit()
		case "intermittent_100":
			stake = 100
		}
		if absent {
			continue
		}
		stake = min(stake, a.Balance.Available/10*10)
		if !fgb.ValidStakeForLimit(stake, odds.PurchaseLimit()) {
			a.Insufficient++
			continue
		}
		if err := e.apply(a, fgb.Reserve(stake)); err != nil {
			return err
		}
		a.LastPurchase = at
		a.Bets++
		if cancelled {
			if err := e.apply(a, fgb.Release(stake)); err != nil {
				return err
			}
			a.Refund += stake
			a.Refunds++
			continue
		}
		a.Stake += stake
		if choice.HorseID == winner {
			floor := 11
			if odds.Version == racing.CertifiedSnapshotVersion {
				floor = 10
			}
			payout, err := fgb.PayoutForStandardContract(stake, choice.Tenths, floor, 1000, odds.PurchaseLimit())
			d := fgb.Delta{Available: payout, Held: -stake}
			if err != nil {
				return err
			}
			if err := e.apply(a, d); err != nil {
				return err
			}
			a.Payout += d.Available
		} else if err := e.apply(a, fgb.Forfeit(stake)); err != nil {
			return err
		}
	}
	if plan.final {
		for i := range e.agents {
			a := &e.agents[i]
			if !fgb.Active(a.joined, a.opened, a.LastPurchase, at) {
				continue
			}
			d := fgb.Repay(a.Balance)
			if d.Debt != 0 {
				if err := e.apply(a, d); err != nil {
					return err
				}
			}
			a.Repayment -= d.Debt
			if a.hasSettlement && a.lastSettlementWeek != week-1 {
				a.Role.Consecutive = 0
			}
			role, err := a.Role.Weekly(a.Balance.Debt)
			if err != nil {
				return err
			}
			a.Role = role
			a.lastSettlementWeek = week
			a.hasSettlement = true
		}
		e.weeksDone++
		e.recordWeek()
	}
	return nil
}

func (e *p3Economy) recordWeek() {
	groups := make(map[string]*P3EconomicWeek)
	order := []string{}
	for _, a := range e.agents {
		g := groups[a.Strategy]
		if g == nil {
			g = &P3EconomicWeek{Week: e.weeksDone, Strategy: a.Strategy}
			groups[a.Strategy] = g
			order = append(order, a.Strategy)
		}
		g.Agents++
		g.Available += a.Balance.Available
		g.Held += a.Balance.Held
		g.Debt += a.Balance.Debt
		g.NetWorth += a.Balance.NetWorth()
		g.Stake += a.Stake
		g.Payout += a.Payout
		g.Loan += a.Loan
		g.Repayment += a.Repayment
		g.LoanDays += a.LoanDays
		g.Insufficient += a.Insufficient
		if a.Role.Desired {
			g.Desired++
		}
	}
	for _, strategy := range order {
		e.weeks = append(e.weeks, *groups[strategy])
	}
}

func (e *p3Economy) report() *P3EconomyReport {
	out := &P3EconomyReport{Seed: e.seed, CancelledRaces: e.cancelled, Weeks: e.weeks, LedgerEntries: e.ledgerEntries}
	for _, a := range e.agents {
		out.Agents = append(out.Agents, a.P3EconomicAgent)
	}
	return out
}
