package usecase

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// 事前固定した隔離比較。通常のテストは1マスター2週、全系列は明示指定時だけ。
// 全組合せや全員が実際に買えたという仮定を金融シミュレーションへ持ち込まない。
type win5Scenario struct {
	Bonus      int
	Limit, Cap int64
}

var win5Scenarios = []win5Scenario{
	{0, 0, 0}, {0, 100, 1000}, {2, 0, 0}, {2, 100, 250}, {2, 100, 1000}, {2, 300, 1000}, {2, 100, 10000},
}

type win5Choices struct {
	Line        racing.Win5Line
	Probability float64
	Tenths      int64
	Repeat      bool
}

type win5Calibration struct {
	N, Hits, Repeated, RepeatHits int64
	Expected, RepeatExpected      float64
	Pay10                         [3]int64
}

func (c *win5Calibration) observe(row win5Choices, winners racing.Win5Line) {
	c.N++
	c.Expected += row.Probability
	if row.Repeat {
		c.Repeated++
		c.RepeatExpected += row.Probability
	}
	if row.Line != winners {
		return
	}
	c.Hits++
	if row.Repeat {
		c.RepeatHits++
	}
	for i, cap := range []int64{250, 1000, 10000} {
		c.Pay10[i] += min(row.Tenths, 10*cap)
	}
}

func win5Picks(b racing.Win5Book, rng *rand.Rand) ([]win5Choices, error) {
	choices := make([]win5Choices, 101)
	for i := range choices {
		var c win5Choices
		seen := map[int]bool{}
		for j, leg := range b.Legs {
			e := leg.Entries[0]
			if i == 0 {
				// 中立の推定確率が最大の馬に集中した場合のストレス対照。公開予想ではない。
				for _, other := range leg.Entries[1:] {
					if other.Parts > e.Parts || other.Parts == e.Parts && other.HorseID < e.HorseID {
						e = other
					}
				}
			} else {
				e = leg.Entries[rng.Intn(len(leg.Entries))]
			}
			c.Repeat = c.Repeat || seen[e.HorseID]
			seen[e.HorseID] = true
			c.Line[j] = racing.Win5Pick{RaceID: leg.RaceID, HorseID: e.HorseID}
		}
		p, err := b.Probability(c.Line)
		if err != nil {
			return nil, err
		}
		c.Probability, _ = p.Float64()
		x := new(big.Int).Mul(big.NewInt(9), p.Denom())
		x.Quo(x, p.Num())
		if x.Cmp(big.NewInt(100000)) > 0 {
			x.SetInt64(100000)
		}
		c.Tenths = max(11, x.Int64())
		quote, err := b.Quote(c.Line)
		if err != nil || int64(quote) != min(10000, c.Tenths) {
			return nil, ErrFinanceInvariant
		}
		choices[i] = c
	}
	return choices, nil
}

type win5Money struct {
	Tickets, Refunds, Missed, Hits, Stake, Paid int64
	Cash, Debt, Eligible, Low, High, Bonus      int64
	MixedStake, MixedPaid, MixedBonus           int64
	Wealth, Events                              [5]int64
}

type win5Study struct {
	win5Money
	events, wealth []int64
}

type win5Report struct {
	Completed, Cancelled  int
	Uniform, Concentrated win5Calibration
	Markets               map[string]*win5Study
}

func (r *win5Report) study(s win5Scenario) *win5Study {
	k := fmt.Sprintf("V%d-%d-%d", s.Bonus, s.Limit, s.Cap)
	if r.Markets == nil {
		r.Markets = map[string]*win5Study{}
	}
	if r.Markets[k] == nil {
		r.Markets[k] = new(win5Study)
	}
	return r.Markets[k]
}

func win5Quantiles(values []int64) [5]int64 {
	slices.Sort(values)
	var out [5]int64
	for i, p := range []int{10, 50, 90, 99, 100} {
		out[i] = values[int(math.Ceil(float64(len(values)*p)/100))-1]
	}
	return out
}

type win5Portfolio struct {
	*bonusTrial
	scenario   win5Scenario
	stakes     [101]int64
	choices    []win5Choices
	rows       []*win5Study
	winners    racing.Win5Line
	void, done bool
}

// 第9枠後（金曜12:31）に各口座1点。奇数IDは無作為、偶数IDは中立本命。
// #75 の100口座に通常4券種併用の独立対照を1口座だけ付け、別集計する。
func (p *win5Portfolio) place(choices []win5Choices, at time.Time) error {
	p.stakes = [101]int64{}
	p.choices = choices
	p.void, p.done = false, false
	p.winners = racing.Win5Line{}
	if p.scenario.Limit == 0 {
		return nil
	}
	e := p.economy
	for i := range e.agents {
		a := &e.agents[i]
		if !a.joined {
			continue
		}
		if !fgb.Active(true, a.opened, a.LastPurchase, at) {
			if err := e.loan(a, at); err != nil {
				return err
			}
		}
		stake := min(a.Balance.Available/10*10, p.scenario.Limit)
		if stake == 0 {
			if i < 100 {
				for _, r := range p.rows {
					r.Missed++
				}
			}
			continue
		}
		if !fgb.ValidStake(stake) {
			return ErrFinanceInvariant
		}
		if err := e.apply(a, fgb.Reserve(stake)); err != nil {
			return err
		}
		a.LastPurchase = at
		p.stakes[i] = stake
	}
	return nil
}

func (p *win5Portfolio) resolve() error {
	if p.done {
		return nil
	}
	p.done = true
	var event int64
	for i, stake := range p.stakes {
		if stake == 0 {
			continue
		}
		a := &p.economy.agents[i]
		if p.void {
			if i < 100 {
				for _, r := range p.rows {
					r.Refunds++
				}
			}
			if err := p.economy.apply(a, fgb.Release(stake)); err != nil {
				return err
			}
			continue
		}
		c := p.choices[0]
		if i < 100 && a.ID%2 == 1 {
			c = p.choices[a.ID]
		}
		d := fgb.Forfeit(stake)
		if c.Line == p.winners {
			d.Available = stake * min(c.Tenths, p.scenario.Cap*10) / 10
		}
		if err := p.economy.apply(a, d); err != nil {
			return err
		}
		a.Stake += stake
		a.Payout += d.Available
		if i < 100 {
			event += d.Available
			for _, r := range p.rows {
				r.Tickets++
				r.Stake += stake
				r.Paid += d.Available
				if d.Available != 0 {
					r.Hits++
				}
			}
		}
	}
	if !p.void {
		for _, r := range p.rows {
			r.events = append(r.events, event)
		}
	}
	return nil
}

func (p *win5Portfolio) sample(row *win5Study) {
	for i, a := range p.economy.agents {
		if i == 100 {
			row.MixedStake += a.Stake
			row.MixedPaid += a.Payout
			row.MixedBonus += p.states[a.ID].bonus
			continue
		}
		row.Cash += a.Balance.Available
		row.Debt += a.Balance.Debt
		row.wealth = append(row.wealth, a.Balance.NetWorth())
	}
	for k, s := range p.stats {
		if k == "mixed_1000" {
			continue
		}
		row.Eligible += int64(s.Eligible)
		row.Low += int64(s.Low)
		row.High += int64(s.High)
		row.Bonus += s.Bonus
	}
}

func newWin5Portfolio(seed int64, s win5Scenario) (*win5Portfolio, error) {
	t, err := newBonusTrial(seed, s.Bonus)
	if err != nil {
		return nil, err
	}
	p := &win5Portfolio{bonusTrial: t, scenario: s}
	e := p.economy
	for _, a := range e.agents[100:] {
		if a.Strategy == "mixed_1000" {
			e.agents = append(e.agents[:100], a)
			break
		}
	}
	if len(e.agents) != 101 {
		return nil, ErrFinanceInvariant
	}
	e.beforeRepayment = func(a *p3Agent) error {
		if err := p.resolve(); err != nil {
			return err
		}
		return p.award(a)
	}
	return p, nil
}

// 既存 #75 同様、凍結した番組4を再検証してから実際の調子・エンジンを時系列で再生。
func replayWin5(t *testing.T, seed int64, weeks int, reports map[int]*win5Report, hash io.Writer) error {
	m, err := racing.GenerateMasterVersion(seed, racing.V9MasterVersion)
	if err != nil {
		return err
	}
	var portfolios []*win5Portfolio
	for _, s := range win5Scenarios {
		p, err := newWin5Portfolio(seed, s)
		if err != nil {
			return err
		}
		portfolios = append(portfolios, p)
	}
	previous := map[int]time.Time{}
	var history []racing.Schedule
	var src *json.Decoder
	if root := os.Getenv("SFS_WIN5_SCHEDULE_DIR"); root != "" && weeks == 520 {
		f, err := os.Open(filepath.Join(root, fmt.Sprintf("R00-%d.jsonl.gz", seed)))
		if err != nil {
			return err
		}
		defer f.Close()
		reader, err := gzip.NewReader(f)
		if err != nil {
			return err
		}
		defer reader.Close()
		src = json.NewDecoder(reader)
	}
	weekRNG := rand.New(rand.NewSource(seed))
	pickRNG := rand.New(rand.NewSource(seed ^ 780078))
	encoder := json.NewEncoder(hash)
	sales := racing.StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true, Profile: bonusMarket, ProfileDigest: bonusMarketDigest}
	for n := 1; n <= weeks; n++ {
		week := time.Date(2027, 1, 4, 0, 0, 0, 0, financeJST).AddDate(0, 0, 7*(n-1))
		key := weekRNG.Int63()
		var s racing.Schedule
		if src != nil {
			err = src.Decode(&s)
		} else {
			s, err = racing.GenerateScheduleVersion(t.Context(), m, week, key, history, racing.SlotScheduleVersion, nil)
		}
		if err != nil {
			return err
		}
		if s.Seed != key || !s.Week.Equal(week) || s.Version != racing.SlotScheduleVersion {
			return ErrFinanceInvariant
		}
		if err = racing.ValidateSchedule(m, s, history); err != nil {
			return err
		}
		if err = encoder.Encode(s); err != nil {
			return err
		}
		book, err := racing.FreezeWin5(m, s)
		if err != nil {
			return err
		}
		picks, err := win5Picks(book, pickRNG)
		if err != nil {
			return err
		}
		for _, p := range portfolios {
			p.rows = nil
			for cutoff, r := range reports {
				if n <= cutoff {
					p.rows = append(p.rows, r.study(p.scenario))
				}
			}
		}
		for index, r := range s.Races {
			cancelled := ((n-1)*14+index+1)%113 == 0
			r.Start = r.Start.In(financeJST)
			in := racing.EngineInput{RaceID: FinanceRaceID(week.Format(financeDate), index+1), Race: r, EngineVersion: racing.EngineVersion, ConfigVersion: racing.EngineConfigVersion2, Seed: seasonDrawSeed(key, index, 0, 1)}
			for _, c := range m.Courses {
				if c.ID == r.CourseID {
					in.Course = c
				}
			}
			for _, entry := range r.Entries {
				var h racing.Horse
				var trainer racing.Trainer
				for _, v := range m.Horses {
					if v.ID == entry.HorseID {
						h = v
					}
				}
				for _, v := range m.Trainers {
					if v.ID == h.TrainerID {
						trainer = v
					}
				}
				var prior *time.Time
				if at, ok := previous[h.ID]; ok {
					prior = &at
				}
				draw, err := racing.DrawSlotCondition(r.Start, prior, trainer.Traits, seasonDrawSeed(key, index, h.ID, 0))
				if err != nil {
					return err
				}
				if !cancelled {
					previous[h.ID] = r.Start
				}
				in.Entries = append(in.Entries, racing.EngineEntry{Horse: h, Trainer: trainer, Number: entry.Number, Condition: draw.Condition})
			}
			o, err := racing.CalculateOdds(in)
			if err != nil {
				return err
			}
			if err = racing.FreezeCertifiedOdds(&o, sales, bonusMarket); err != nil {
				return err
			}
			result, err := racing.RunRace(in)
			if err != nil {
				return err
			}
			var finish []int
			for _, e := range result.Finish {
				finish = append(finish, e.HorseID)
			}
			quotes, err := probeQuotes(o, finish)
			if err != nil {
				return err
			}
			for _, p := range portfolios {
				p.quotes = quotes
				if index >= 9 {
					p.void = p.void || cancelled
					p.winners[index-9] = racing.Win5Pick{RaceID: in.RaceID, HorseID: finish[0]}
				}
				if err = p.economy.race(in, result, o); err != nil {
					return err
				}
				if index == 8 {
					if err = p.place(picks, r.Start.Add(time.Minute)); err != nil {
						return err
					}
				}
				if index >= 9 && cancelled {
					if err = p.resolve(); err != nil {
						return err
					}
				}
			}
		}
		for cutoff, r := range reports {
			if n > cutoff {
				continue
			}
			if portfolios[0].void {
				r.Cancelled++
			} else {
				r.Completed++
				r.Concentrated.observe(picks[0], portfolios[0].winners)
				for _, p := range picks[1:] {
					r.Uniform.observe(p, portfolios[0].winners)
				}
			}
		}
		for _, p := range portfolios {
			if !p.done {
				return ErrFinanceInvariant
			}
			if err = p.endWeek(); err != nil {
				return err
			}
			if r := reports[n]; r != nil {
				p.sample(r.study(p.scenario))
			}
		}
		history = append(history, s)
		if len(history) > 8 {
			history = history[1:]
		}
	}
	if src != nil && !errors.Is(src.Decode(&struct{}{}), io.EOF) {
		return ErrFinanceInvariant
	}
	return nil
}

func TestWin5Study(t *testing.T) {
	var start, end int64 = 25001, 25001
	weeks := 2
	switch os.Getenv("SFS_WIN5_STUDY") {
	case "dev":
		end = 25015
		weeks = 520
	case "holdout":
		start, end, weeks = 31001, 31008, 520
	case "":
	default:
		t.Fatal("unknown study")
	}
	reports := map[int]*win5Report{weeks: {}}
	if weeks == 520 {
		reports[52] = new(win5Report)
	}
	hash := sha256.New()
	for seed := start; seed <= end; seed++ {
		if err := replayWin5(t, seed, weeks, reports, hash); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
	}
	for n, r := range reports {
		if r.Completed+r.Cancelled != n*int(end-start+1) || r.Uniform.N != 100*int64(r.Completed) {
			t.Fatal("incomplete season")
		}
		for _, row := range r.Markets {
			if len(row.events) != r.Completed || len(row.wealth) != 100*int(end-start+1) {
				t.Fatal("missing distribution")
			}
			row.Events = win5Quantiles(row.events)
			row.Wealth = win5Quantiles(row.wealth)
		}
	}
	if weeks == 520 {
		data, err := json.MarshalIndent(struct {
			First, Last  int64
			SchedulesSHA string
			Report       map[int]*win5Report
		}{start, end, fmt.Sprintf("%x", hash.Sum(nil)), reports}, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		fmt.Println(string(data))
	}
}
