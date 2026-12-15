package usecase

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// #107 調査専用。口座構成、競馬の意思決定、日次処理、離脱・復帰は
// 既存P3で再生する。試行回数は行動仮定であって利用制限ではない。
type bj107Scenario struct {
	name       string
	cap, stake int64
	attempts   int
	rule       bj107Rule
	bonus      bool
}

func bj107Scenarios() []bj107Scenario {
	rows := []bj107Scenario{{name: "racing"}}
	for _, c := range []int64{250, 500, 1000} {
		rows = append(rows,
			bj107Scenario{"free", c, 0, 8, bj107Standard, false},
			bj107Scenario{"burst", c, 0, 64, bj107Standard, false},
			bj107Scenario{"mixed", c, 100, 8, bj107Standard, false})
	}
	return append(rows,
		bj107Scenario{"noExtras", 1000, 100, 8, bj107Rule{300, false}, false},
		bj107Scenario{"total300", 1000, 300, 8, bj107Standard, false},
		bj107Scenario{"initial300", 1000, 300, 8, bj107Rule{1200, true}, false},
		bj107Scenario{name: "racingV2", bonus: true},
		bj107Scenario{"freeV2", 1000, 0, 8, bj107Standard, true},
		bj107Scenario{"mixedV2", 1000, 100, 8, bj107Standard, true},
		bj107Scenario{"occasional", 1000, 100, 1, bj107Standard, false},
		bj107Scenario{"small", 1000, 10, 8, bj107Standard, false})
}

// 全列は1マスター×1条件の合計か明記された分位点。比率の分母も残す。
type bj107Row struct {
	Seed                                                                 int64
	Weeks                                                                int
	SourceSHA, Scenario                                                  string
	Cap                                                                  int64
	Users, UserWeeks, Rounds                                             int64
	Free, FreeWins, Earned, Claimed, Pending, Rescue, FreeBurn           int64
	Paid, Hands, Wins, Pushes, Doubles, Splits, Stake, PaidNet, PaidBurn int64
	CapWeeks, P05, P50, P95, Min, Max                                    int64
	ActiveWeeks, RoleWeeks, LoanDays, Loans, Repaid, Debt, Cash          int64
	Worth10, Worth50, Worth90                                            int64
	Bets, Insufficient, RacingNet, BonusWeeks, Bonus, Entries            int64
}

type bj107Agent struct {
	book                             bj107Book
	seen, played, hit                bool
	lastRacing, lastLoan, bonus, net int64
}

type bj107Economy struct {
	opt     bj107Scenario
	e       *p3Economy
	players [100]bj107Agent
	row     bj107Row
	weekly  []int64
}

func (g *bj107Economy) play(a *p3Agent, p *bj107Agent, week int64, trial uint64) error {
	opt, m := g.opt, &g.row
	for attempt := range opt.attempts {
		var stake int64
		if a.Balance.Available+a.Balance.Held > 100 {
			if opt.stake == 0 {
				break
			}
			stake = min(opt.stake, a.Balance.Available/10*10)
		}
		if !p.seen {
			m.Users++
			p.seen = true
		}
		p.played = true
		m.Rounds++
		r := bj107Sample(uint64(m.Seed)^107000003, trial+uint64(attempt), stake, a.Balance.Available, opt.rule)
		var locked int64
		// 同じ初期額を分割・ダブルのたびに追加。全拘束を確認してから勝敗を記帳。
		for range r.hands() + r.Doubles {
			d, err := p.book.reserve(a.Balance, locked, stake, opt.rule)
			if err != nil {
				return err
			}
			if stake != 0 {
				if err = g.e.apply(a, d); err != nil {
					return err
				}
				locked += stake
			}
		}
		next, s, err := p.book.settle(week, opt.cap, locked, r)
		if err != nil {
			return err
		}
		p.book = next
		p.net += s.Credited - s.Loss
		p.hit = p.hit || next.Profit == opt.cap
		if stake > 0 {
			if err = g.e.apply(a, s.Delta); err != nil {
				return err
			}
			m.Paid++
			m.Hands += int64(r.hands())
			m.Wins += int64(r.Wins)
			m.Pushes += int64(r.Pushes)
			m.Doubles += int64(r.Doubles)
			if r.Split {
				m.Splits++
			}
			m.Stake += locked
			m.PaidNet += s.Credited - s.Loss
			m.PaidBurn += s.Burn
		} else {
			m.Free++
			m.FreeWins += int64(r.Wins)
			m.Earned += s.Credited
			m.FreeBurn += s.Burn
			if next.Count == 2 {
				prior := a.Balance.Available
				b, d, err := next.claim()
				if err != nil {
					return err
				}
				if err = g.e.apply(a, d); err != nil {
					return err
				}
				p.book = b
				m.Claimed += d.Available
				if prior < 10 && a.Balance.Available >= 10 {
					m.Rescue++
				}
			}
		}
		if a.Balance.Held != 0 || p.book.Profit > opt.cap ||
			a.Balance.NetWorth()+p.book.pending() != 1000+a.Payout-a.Stake+p.bonus+p.net {
			return fmt.Errorf("round, journal or hold mismatch: agent %d", a.ID)
		}
	}
	return nil
}

// #75 PR150 fee644f のV2を独立した反実仮想とする。通常群ではこの関数を
// 呼ばない。競馬純利益に無料・有料結果を加えず、返済の前に一度のみ付与。
func (g *bj107Economy) bonusWeek(a *p3Agent, p *bj107Agent, week int) error {
	var bonus int64
	switch profit := a.Payout - a.Stake - p.lastRacing; {
	case profit >= 5000:
		bonus = 1500
	case profit >= 1000:
		bonus = 500
	}
	if bonus > 0 {
		if err := g.e.apply(a, fgb.Delta{Available: bonus}); err != nil {
			return err
		}
		g.row.BonusWeeks++
		g.row.Bonus += bonus
		p.bonus += bonus
	}
	d := fgb.Repay(a.Balance)
	if d.Debt != 0 {
		if err := g.e.apply(a, d); err != nil {
			return err
		}
		a.Repayment -= d.Debt
	}
	if a.hasSettlement && a.lastSettlementWeek != week-1 {
		a.Role.Consecutive = 0
	}
	var err error
	a.Role, err = a.Role.Weekly(a.Balance.Debt)
	a.lastSettlementWeek, a.hasSettlement = week, true
	return err
}

func (g *bj107Economy) race(in racing.EngineInput, out racing.EngineResult, odds racing.OddsSnapshot, week, slot int) error {
	at := in.Race.Start
	id := bj107Week(at)
	// #106と同じフレーム単位の乱数。通常群の週末はP3自身に返済を任せる。
	g.e.random.Seed(g.e.seed ^ at.Unix() ^ 7000003)
	if err := g.e.replayRace(in, out, odds, p3RacePlan{final: slot == 13 && !g.opt.bonus}); err != nil {
		return err
	}
	for i := range g.e.agents {
		a, p := &g.e.agents[i], &g.players[i]
		active := fgb.Active(a.joined, a.opened, a.LastPurchase, at)
		if slot != 13 {
			if active {
				trial := uint64(((week*14+slot)*100 + i) * 64)
				if err := g.play(a, p, id, trial); err != nil {
					return err
				}
			}
			continue
		}
		if active {
			g.row.ActiveWeeks++
			if g.opt.bonus {
				if err := g.bonusWeek(a, p, week); err != nil {
					return err
				}
			}
		}
		var profit int64
		if p.played {
			g.row.UserWeeks++
			profit = p.book.Profit
			if p.book.Week != id {
				return fmt.Errorf("wrong week")
			}
		}
		if p.hit {
			g.row.CapWeeks++
		}
		g.weekly = append(g.weekly, profit)
		if a.Balance.Held != 0 || a.Balance.Debt != a.Loan-a.Repayment || a.Loan-p.lastLoan > 700 ||
			a.Balance.NetWorth()+p.book.pending() != 1000+a.Payout-a.Stake+p.bonus+p.net {
			return fmt.Errorf("week %d agent %d: invalid funding", week, a.ID)
		}
		p.lastRacing, p.lastLoan, p.played, p.hit = a.Payout-a.Stake, a.Loan, false, false
	}
	return nil
}

func (g *bj107Economy) summarize(t *testing.T, hash string) bj107Row {
	m := g.row
	m.SourceSHA = hash
	m.Entries = g.e.ledgerEntries
	var worth []int64
	var profits int64
	for _, v := range g.weekly {
		profits += v
	}
	for i, a := range g.e.agents {
		m.Pending += g.players[i].book.pending()
		m.RoleWeeks += a.Role.Total
		m.LoanDays += a.LoanDays
		m.Loans += a.Loan
		m.Repaid += a.Repayment
		m.Debt += a.Balance.Debt
		m.Cash += a.Balance.Available
		m.Bets += a.Bets
		m.Insufficient += a.Insufficient
		m.RacingNet += a.Payout - a.Stake
		worth = append(worth, a.Balance.NetWorth())
	}
	if len(g.weekly) != 100*m.Weeks || m.Earned != m.Claimed+m.Pending || m.FreeWins*5 != m.Earned+m.FreeBurn ||
		profits != m.Earned+m.PaidNet || m.Cash-m.Debt != 100000+m.RacingNet+m.Bonus+m.Claimed+m.PaidNet {
		t.Fatalf("unbalanced totals: %+v", m)
	}
	slices.Sort(worth)
	slices.Sort(g.weekly)
	q := func(p int) int64 { return g.weekly[(len(g.weekly)*p-1)/100] }
	m.Worth10, m.Worth50, m.Worth90 = worth[9], worth[49], worth[89]
	m.P05, m.P50, m.P95, m.Min, m.Max = q(5), q(50), q(95), g.weekly[0], q(100)
	return m
}

// TestGenerateWeeklyProfile のR00のみ。競走・単勝倍率は一度確定し全群で共有。
// 作り直した番組と保存入力を同一の展開後ダイジェストで比較する。
func bj107Replay(t *testing.T, src io.Reader, seed int64, weeks int) []bj107Row {
	t.Helper()
	if weeks < 1 || weeks > 520 {
		t.Fatal("invalid weeks")
	}
	master, err := racing.GenerateMasterVersion(seed, racing.V9MasterVersion)
	bj107Check(t, err)
	p := profileReplay{Horses: map[int]*profileHorse{}, Gaps: map[int]int{}, Streaks: map[int]int{}, exposed: map[int64]bool{}}
	for _, h := range master.Horses {
		p.Horses[h.ID] = &profileHorse{Division: h.Division}
	}
	var groups []*bj107Economy
	for _, v := range bj107Scenarios() {
		e, err := newP3Economy(seed)
		bj107Check(t, err)
		if len(e.agents) != 100 {
			t.Fatal("unexpected cohort")
		}
		groups = append(groups, &bj107Economy{opt: v, e: e, row: bj107Row{Seed: seed, Weeks: weeks, Scenario: v.name, Cap: v.cap}})
	}
	hash := sha256.New()
	dec := json.NewDecoder(io.TeeReader(src, hash))
	start := time.Date(2027, 1, 4, 0, 0, 0, 0, financeJST)
	rng := rand.New(rand.NewSource(seed))
	var history []racing.Schedule
	sales := racing.StandardSales{Profile: previewMarket, ProfileDigest: racing.StandardProfileDigest(previewMarket)}
	if sales.ProfileDigest != "23cde9d5f1440299507269873999fae31b8f4d2038f12520f58cb9c2fd00df13" {
		t.Fatal("changed market")
	}
	for week := range weeks {
		var s racing.Schedule
		bj107Check(t, dec.Decode(&s))
		if s.Version != racing.SlotScheduleVersion || len(s.Races) != 14 || !s.Week.Equal(start.AddDate(0, 0, week*7)) || s.Seed != rng.Int63() {
			t.Fatal("invalid scenario input", week)
		}
		bj107Check(t, racing.ValidateSchedule(master, s, history))
		history = append(history, s)
		if len(history) > 8 {
			history = history[1:]
		}
		for slot, r := range s.Races {
			if r.Cancelled {
				t.Fatal("requires separate cancellation study")
			}
			in, err := p.input(s, slot, master)
			bj107Check(t, err)
			odds, err := racing.CalculateOdds(in)
			bj107Check(t, err)
			bj107Check(t, racing.FreezeCertifiedOdds(&odds, sales, previewMarket))
			if odds.PurchaseLimit() != 1000 {
				t.Fatal("wrong racing ceiling")
			}
			out, err := racing.RunRace(in)
			bj107Check(t, err)
			for _, g := range groups {
				bj107Check(t, g.race(in, out, odds, week, slot))
			}
		}
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		t.Fatal("extra or corrupt data", err)
	}
	if p.InvalidStarts != 0 {
		t.Fatal("invalid starts")
	}
	var rows []bj107Row
	for _, g := range groups {
		rows = append(rows, g.summarize(t, fmt.Sprintf("%x", hash.Sum(nil))))
	}
	return rows
}

// 通常CIでは1週間。長期は既存#106の入力フラグを明示し、CSVを新規作成。
func TestBlackjack107Study(t *testing.T) {
	if *profileInput == "" {
		const seed = 25001
		m, err := racing.GenerateMasterVersion(seed, racing.V9MasterVersion)
		bj107Check(t, err)
		w := time.Date(2027, 1, 4, 0, 0, 0, 0, financeJST)
		s, err := racing.GenerateScheduleVersion(t.Context(), m, w, rand.New(rand.NewSource(seed)).Int63(), nil, racing.SlotScheduleVersion, nil)
		bj107Check(t, err)
		var buf bytes.Buffer
		bj107Check(t, json.NewEncoder(&buf).Encode(s))
		rows := bj107Replay(t, &buf, seed, 1)
		byName := map[string]bj107Row{}
		for _, row := range rows {
			byName[row.Scenario] = row
		}
		base, v2 := byName["racing"], byName["racingV2"]
		if base.Rounds != 0 || byName["free"].Free == 0 || byName["mixed"].Paid == 0 || base.Bets != v2.Bets || base.RacingNet != v2.RacingNet {
			t.Fatal("control divergence")
		}
		return
	}
	f, err := os.Open(*profileInput)
	bj107Check(t, err)
	defer f.Close()
	z, err := gzip.NewReader(f)
	bj107Check(t, err)
	defer z.Close()
	rows := bj107Replay(t, z, *profileSeed, *profileWeeks)
	dst, err := os.OpenFile(*profileResult, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	bj107Check(t, err)
	defer dst.Close()
	w := csv.NewWriter(dst)
	for i, r := range rows {
		v := reflect.ValueOf(r)
		var header, values []string
		for j := range v.NumField() {
			header = append(header, v.Type().Field(j).Name)
			values = append(values, fmt.Sprint(v.Field(j).Interface()))
		}
		if i == 0 {
			bj107Check(t, w.Write(header))
		}
		bj107Check(t, w.Write(values))
	}
	w.Flush()
	bj107Check(t, w.Error())
	bj107Check(t, dst.Sync())
}
