package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math/rand"
	"sort"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// 固定した比較対象。価格・設定値・実運用DBは一切書き換えない。
const bonusMarket racing.StandardProfile = "r4x1-b-v1"
const bonusMarketDigest = "23cde9d5f1440299507269873999fae31b8f4d2038f12520f58cb9c2fd00df13"

type BonusTrialSample struct {
	Accounts, Eligible, Paid, Low, High                                                             int
	Stake, Payout, Bonus, Loan, Repaid, Debt, Cash, Escaped, RoleWeeks, Insufficient, Bets, Refunds int64
	Profit                                                                                          map[int64]int
	Wealth                                                                                          []int64
}

type BonusTrialReport struct {
	Seed             int64
	ScheduleSHA      string
	Cancelled, Slots int
	// 52週と全長の累積値。52週のための再抽選はしない。
	Cutoffs map[int]map[string]map[string]BonusTrialSample
}

func trialGrant(version int, profit int64) int64 {
	switch version {
	case 1:
		if profit >= 1000 {
			return 500
		}
	case 2:
		return fgb.WeeklyBonus(profit)
	case 3:
		return fgb.WeeklyBonus(profit) / 2
	}
	return 0
}

type bonusProbeQuote struct {
	rule  racing.StandardRule
	price int
	hit   bool
}

// 公開単勝の人気順（同率は馬ID）で固定する。複数券も発売済みの組合せだけ。
func probeQuotes(odds racing.OddsSnapshot, finish []int) ([]bonusProbeQuote, error) {
	order := append([]racing.OddsEntry(nil), odds.Entries...)
	sort.Slice(order, func(i, j int) bool {
		if order[i].Tenths != order[j].Tenths {
			return order[i].Tenths < order[j].Tenths
		}
		return order[i].HorseID < order[j].HorseID
	})
	var quotes []bonusProbeQuote
	for _, kind := range []racing.StandardKind{racing.TicketWin, racing.TicketPlace, racing.TicketQuinella, racing.TicketExacta} {
		ids := []int{order[0].HorseID}
		if kind == racing.TicketQuinella || kind == racing.TicketExacta {
			ids = append(ids, order[1].HorseID)
		}
		selection, key, err := racing.NormalizeStandardSelection(kind, ids)
		if err != nil {
			return nil, err
		}
		rule, tenths, ok := odds.StandardQuote(kind, key)
		if !ok {
			if kind == racing.TicketWin {
				return nil, ErrFinanceInvariant
			}
			continue
		}
		quotes = append(quotes, bonusProbeQuote{rule, tenths, rule.Hit(selection, finish)})
	}
	return quotes, nil
}

type bonusTrialAccount struct {
	previous, bonus, roll int64
	stop                  bool
}

type bonusTrial struct {
	version int
	economy *p3Economy
	states  map[int]*bonusTrialAccount
	stats   map[string]*BonusTrialSample
	quotes  []bonusProbeQuote
}

func newBonusTrial(seed int64, v int) (*bonusTrial, error) {
	e, err := newP3Economy(seed)
	if err != nil {
		return nil, err
	}
	t := &bonusTrial{version: v, economy: e, states: map[int]*bonusTrialAccount{}, stats: map[string]*BonusTrialSample{}}
	for _, name := range []string{"favorite_100", "favorite_300", "roll_restart", "roll_stop", "near_base", "near_extra", "stop_goal", "mixed_1000", "favorite_1000", "clipped_300", "clipped_1000"} {
		a := p3Agent{P3EconomicAgent: P3EconomicAgent{ID: len(e.agents) + 1, Strategy: name}, joined: true, opened: e.nextDay}
		if err := e.apply(&a, fgb.InitialGrant()); err != nil {
			return nil, err
		}
		e.agents = append(e.agents, a)
	}
	for _, a := range e.agents {
		t.states[a.ID] = &bonusTrialAccount{roll: 100}
		t.stats[a.Strategy] = &BonusTrialSample{Profit: map[int64]int{}}
	}
	e.probe = t.trade
	e.beforeRepayment = t.award
	return t, nil
}

func (t *bonusTrial) trade(a *p3Agent, at time.Time, cancelled bool) error {
	s := t.states[a.ID]
	if s.stop {
		return nil
	}
	profit := a.Payout - a.Stake - s.previous
	amount := int64(100)
	quotes := t.quotes[:1]
	// 100 F$ の融資を受けても固定額に届かない場合、実購入は取引ごと
	// ロールバックされる。休眠口座を試行だけで再融資しない。
	if a.Strategy != "favorite_300" && a.Strategy != "favorite_1000" && !fgb.Active(a.joined, a.opened, a.LastPurchase, at) {
		if err := t.economy.loan(a, at); err != nil {
			return err
		}
	}
	available := a.Balance.Available / 10 * 10
	switch a.Strategy {
	case "clipped_300":
		amount = min(available, 300)
	case "clipped_1000":
		amount = min(available, 1000)
	case "favorite_300":
		amount = 300
	case "favorite_1000":
		amount = 1000
	case "mixed_1000":
		// 既存の1,000枠を、実際に発売された券種へ均等に切り下げて配分。
		quotes = t.quotes
		amount = min(available, 1000) / int64(len(quotes)) / 10 * 10
	case "roll_restart", "roll_stop":
		amount = min(available, s.roll)
	case "near_base", "near_extra":
		// 10戦目までは同一、残る4枠は閾値の手前200以内だけ追加する感度対照。
		if (t.economy.raceCount-1)%14 >= 10 && (a.Strategy == "near_base" ||
			!(profit >= 800 && profit < 1000 || profit >= 4800 && profit < 5000)) {
			return nil
		}
	case "stop_goal":
		if profit >= 1000 {
			return nil
		}
	}
	if amount < 10 || amount*int64(len(quotes)) > available {
		a.Insufficient++
		return nil
	}
	if !fgb.ValidStakeForLimit(amount, fgb.StandardStakeLimit) || amount*int64(len(quotes)) > fgb.StandardStakeLimit {
		return ErrFinanceInvariant
	}
	e := t.economy
	for range quotes {
		if err := e.apply(a, fgb.Reserve(amount)); err != nil {
			return err
		}
		a.LastPurchase = at
		a.Bets++
	}
	for _, q := range quotes {
		if cancelled {
			if err := e.apply(a, fgb.Release(amount)); err != nil {
				return err
			}
			a.Refunds++
			a.Refund += amount
			continue
		}
		a.Stake += amount
		d := fgb.Forfeit(amount)
		if q.hit {
			payout, err := fgb.PayoutForStandardContract(amount, q.price, q.rule.MinTenths, q.rule.MaxTenths, fgb.StandardStakeLimit)
			if err != nil {
				return err
			}
			d.Available = payout
			a.Payout += payout
		}
		if err := e.apply(a, d); err != nil {
			return err
		}
		if a.Strategy == "roll_restart" || a.Strategy == "roll_stop" {
			if q.hit {
				s.roll = min(300, d.Available/10*10)
			} else {
				s.roll = 100
				s.stop = a.Strategy == "roll_stop"
			}
		}
	}
	return nil
}

func (t *bonusTrial) award(a *p3Agent) error {
	s := t.states[a.ID]
	profit := a.Payout - a.Stake - s.previous
	stats := t.stats[a.Strategy]
	stats.Eligible++
	stats.Profit[profit]++
	if profit >= 5000 {
		stats.High++
	} else if profit >= 1000 {
		stats.Low++
	}
	amount := trialGrant(t.version, profit)
	if amount == 0 {
		return nil
	}
	stats.Paid++
	stats.Bonus += amount
	s.bonus += amount
	return t.economy.apply(a, fgb.Delta{Available: amount})
}

func (t *bonusTrial) endWeek() error {
	for _, a := range t.economy.agents {
		s := t.states[a.ID]
		s.previous = a.Payout - a.Stake
		s.roll, s.stop = 100, false
		if a.Balance.Held != 0 || a.Balance.NetWorth() != fgb.InitialGrant().Available+s.previous+s.bonus ||
			a.Balance.Debt != a.Loan-a.Repayment {
			return ErrFinanceInvariant
		}
	}
	return nil
}

func (t *bonusTrial) sample() map[string]BonusTrialSample {
	out := map[string]BonusTrialSample{}
	for k, stats := range t.stats {
		v := *stats
		v.Profit = maps.Clone(v.Profit)
		out[k] = v
	}
	for _, a := range t.economy.agents {
		v := out[a.Strategy]
		v.Accounts++
		v.Stake += a.Stake
		v.Payout += a.Payout
		v.Loan += a.Loan
		v.Repaid += a.Repayment
		v.Debt += a.Balance.Debt
		v.Cash += a.Balance.Available
		v.Escaped += a.Role.Escaped
		v.RoleWeeks += a.Role.Total
		v.Insufficient += a.Insufficient
		v.Bets += a.Bets
		v.Refunds += a.Refunds
		v.Wealth = append(v.Wealth, a.Balance.NetWorth())
		out[a.Strategy] = v
	}
	return out
}

// SimulateWeeklyBonus は P3 の取引・参加乱数・113枠ごとの返還を再利用する。
// 番組は版4の生成結果を凍結。返還枠は調子判定の実出走履歴に残さない。
func SimulateWeeklyBonus(ctx context.Context, seed int64, weeks int, schedules io.Reader) (BonusTrialReport, error) {
	out := BonusTrialReport{Seed: seed, Cutoffs: map[int]map[string]map[string]BonusTrialSample{}}
	if weeks < 1 || weeks > 520 || racing.StandardProfileDigest(bonusMarket) != bonusMarketDigest {
		return out, ErrFinanceState
	}
	master, err := racing.GenerateMasterVersion(seed, racing.V9MasterVersion)
	if err != nil {
		return out, err
	}
	var trials [4]*bonusTrial
	for i := range trials {
		trials[i], err = newBonusTrial(seed, i)
		if err != nil {
			return out, err
		}
	}
	var history []racing.Schedule
	horses := map[int]racing.Horse{}
	trainers := map[int]racing.Trainer{}
	courses := map[int]racing.Course{}
	for _, h := range master.Horses {
		horses[h.ID] = h
	}
	for _, tr := range master.Trainers {
		trainers[tr.ID] = tr
	}
	for _, c := range master.Courses {
		courses[c.ID] = c
	}
	lastStart := map[int]time.Time{}
	rng := rand.New(rand.NewSource(seed))
	start := trials[0].economy.nextDay.In(financeJST)
	hash := sha256.New()
	encoder := json.NewEncoder(hash)
	var decoder *json.Decoder
	if schedules != nil {
		decoder = json.NewDecoder(schedules)
	}
	sales := racing.StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true, Profile: bonusMarket, ProfileDigest: bonusMarketDigest}
	for i := 1; i <= weeks; i++ {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		week, weekSeed := start.AddDate(0, 0, (i-1)*7), rng.Int63()
		var s racing.Schedule
		if decoder == nil {
			s, err = racing.GenerateScheduleVersion(ctx, master, week, weekSeed, history, racing.SlotScheduleVersion, nil)
		} else {
			err = decoder.Decode(&s)
		}
		if err != nil {
			return out, err
		}
		if s.Version != racing.SlotScheduleVersion || !s.Week.Equal(week) || s.Seed != weekSeed {
			return out, ErrFinanceState
		}
		if err := racing.ValidateSchedule(master, s, history); err != nil {
			return out, err
		}
		if err := encoder.Encode(s); err != nil {
			return out, err
		}
		for slot, r := range s.Races {
			if r.Cancelled {
				return out, ErrFinanceState
			}
			out.Slots++
			cancelled := out.Slots%113 == 0
			if cancelled {
				out.Cancelled++
			}
			r.Start = r.Start.In(financeJST)
			in := racing.EngineInput{RaceID: FinanceRaceID(week.Format(financeDate), slot+1), Race: r, Course: courses[r.CourseID],
				EngineVersion: racing.EngineVersion, ConfigVersion: racing.EngineConfigVersion2, Seed: seasonDrawSeed(weekSeed, slot, 0, 1)}
			for _, entry := range r.Entries {
				h := horses[entry.HorseID]
				tr := trainers[h.TrainerID]
				var prior *time.Time
				if previous, ok := lastStart[h.ID]; ok {
					prior = &previous
				}
				cond, err := racing.DrawSlotCondition(r.Start, prior, tr.Traits, seasonDrawSeed(weekSeed, slot, h.ID, 0))
				if err != nil {
					return out, err
				}
				in.Entries = append(in.Entries, racing.EngineEntry{Horse: h, Trainer: tr, Number: entry.Number, Condition: cond.Condition})
				if !cancelled {
					lastStart[h.ID] = r.Start
				}
			}
			odds, err := racing.CalculateOdds(in)
			if err != nil {
				return out, err
			}
			if err := racing.FreezeCertifiedOdds(&odds, sales, bonusMarket); err != nil {
				return out, err
			}
			// 既存100人と追加口座が同じ単勝を参照することも確認する。
			for _, o := range odds.Entries {
				_, price, ok := odds.StandardQuote(racing.TicketWin, fmt.Sprint(o.HorseID))
				if !ok || price != o.Tenths {
					return out, ErrFinanceInvariant
				}
			}
			result, err := racing.RunRace(in)
			if err != nil {
				return out, err
			}
			finish := make([]int, len(result.Finish))
			for k, f := range result.Finish {
				finish[k] = f.HorseID
			}
			quotes, err := probeQuotes(odds, finish)
			if err != nil {
				return out, err
			}
			for _, t := range trials {
				t.quotes = quotes
				if err := t.economy.race(in, result, odds); err != nil {
					return out, err
				}
			}
		}
		history = append(history, s)
		if len(history) > 8 {
			history = history[1:]
		}
		for _, t := range trials {
			if t.economy.weeksDone != i || t.economy.cancelled != out.Cancelled {
				return out, ErrFinanceInvariant
			}
			if err := t.endWeek(); err != nil {
				return out, err
			}
		}
		if i == 52 || i == weeks {
			out.Cutoffs[i] = map[string]map[string]BonusTrialSample{}
			for _, t := range trials {
				out.Cutoffs[i][fmt.Sprintf("V%d", t.version)] = t.sample()
			}
		}
	}
	if decoder != nil && decoder.Decode(&struct{}{}) != io.EOF {
		return out, ErrFinanceState
	}
	out.ScheduleSHA = fmt.Sprintf("%x", hash.Sum(nil))
	return out, nil
}
