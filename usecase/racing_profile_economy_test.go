package usecase

import (
	"fmt"
	"math/rand"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// #106専用の観測。100口座の初期値、日次融資、離脱・復帰、券、返済と
// ロールはP3の同じ実装を通す。賞金・報奨金の仮計上はここに混ぜない。
type profileEconomy struct {
	model                        *p3Economy
	prior, priorLoan             [100]int64
	halfEvening                  bool
	Ledger, Active, Tier1, Tier2 int64
	Agents                       []P3EconomicAgent
	Visits                       map[string]*profileVisits
}
type profileVisits struct{ Opportunities, Bets, Insufficient int64 }

func newProfileEconomy(seed int64, name string) (*profileEconomy, error) {
	model, err := newP3Economy(seed)
	if err != nil {
		return nil, err
	}
	if name == "limit" {
		for i, a := range model.agents {
			if a.Strategy == "random_300" {
				model.agents[i].Strategy = "random_limit"
			}
		}
	}
	return &profileEconomy{model: model, halfEvening: name == "half", Visits: make(map[string]*profileVisits)}, nil
}

func (p *profileEconomy) record(in racing.EngineInput, out racing.EngineResult, odds racing.OddsSnapshot, final bool, week int) error {
	e := p.model
	at := in.Race.Start.In(financeJST)
	// 18時の追加で翌枠以降の参加乱数がすべてずれるのを避け、実日時で対応付ける。
	e.random = rand.New(rand.NewSource(e.seed ^ at.Unix() ^ 7000003))
	plan := p3RacePlan{final: final}
	band := "MonThu"
	if at.Weekday() >= time.Friday || at.Weekday() == time.Sunday {
		band = at.Format("15:04")
	}
	if p.halfEvening && at.Hour() == 18 {
		plan.absent = func(id int) bool { return (week+int(at.Weekday())+id)%2 == 0 }
	}
	if p.Visits[band] == nil {
		p.Visits[band] = &profileVisits{}
	}
	v := p.Visits[band]
	for _, a := range e.agents {
		v.Bets -= a.Bets
		v.Insufficient -= a.Insufficient
	}
	if err := e.replayRace(in, out, odds, plan); err != nil {
		return err
	}
	expected := week
	if final {
		expected++
	}
	if e.weeksDone != expected {
		return fmt.Errorf("unexpected weekly settlement count: %d", e.weeksDone)
	}
	for i, a := range e.agents {
		v.Opportunities++
		v.Bets += a.Bets
		v.Insufficient += a.Insufficient
		if !final {
			continue
		}
		if a.Balance.Held != 0 || a.Balance.NetWorth() != fgb.InitialGrant().Available+a.Payout-a.Stake ||
			a.Balance.Debt != a.Loan-a.Repayment || a.Loan-p.priorLoan[i] > 700 {
			return fmt.Errorf("invalid ledger for synthetic agent %d", a.ID)
		}
		// #75は成立券の純利益のみ。辞退・休眠週を含めず、上位段階を重複計上しない。
		profit := a.Payout - a.Stake
		delta := profit - p.prior[i]
		p.prior[i], p.priorLoan[i] = profit, a.Loan
		if !fgb.Active(a.joined, a.opened, a.LastPurchase, at) {
			continue
		}
		p.Active++
		switch {
		case delta >= 5000:
			p.Tier2++
		case delta >= 1000:
			p.Tier1++
		}
	}
	return nil
}

// #98の検証候補。DIV.1格上枠も開催DIVの額を使い、実着順ごとに切り捨てる。
func profilePrizes(r racing.Race, place int) [3]int {
	base := [2][5]int{{15, 6, 4, 3, 2}, {10, 4, 3, 2, 1}}[r.Division-1][place-1]
	scale := [2]int{4, 4}
	switch r.Grade {
	case "G1":
		scale = [2]int{8, 12}
	case "G2":
		scale = [2]int{6, 8}
	case "G3":
		scale = [2]int{5, 6}
	}
	return [3]int{base, base * scale[0] / 4, base * scale[1] / 4}
}
