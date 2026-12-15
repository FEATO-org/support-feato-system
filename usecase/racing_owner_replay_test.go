package usecase

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"math/rand"
	"os"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// 全組合せから最良の事後成績を探さず、同じ対照から一要素だけを変更する。
// 分析対象は単勝。価格を使う口座への影響と、馬主だけの収支を区別する。
func ownerCases(calendar string) []ownerCase {
	base := ownerCase{Name: "bands", Accounts: 100, Market: "R4", Pricing: "bands", Scale: 2, Fee: 3, Cut: 30}
	cases := []ownerCase{base}
	add := func(name string, change func(*ownerCase)) {
		c := base
		c.Name = name
		change(&c)
		cases = append(cases, c)
	}
	add("off", func(c *ownerCase) { c.Pricing = "off" })
	add("off-bonus", func(c *ownerCase) { c.Pricing = "off"; c.Bonus = true })
	add("bands-bonus", func(c *ownerCase) { c.Bonus = true })
	add("small-off", func(c *ownerCase) { c.Accounts = 8; c.Pricing = "off" })
	add("small", func(c *ownerCase) { c.Accounts = 8 })
	add("specialist", func(c *ownerCase) { c.Accounts = 8; c.Specialist = true })
	add("floor150", func(c *ownerCase) { c.Pricing = "floor150" })
	add("protected", func(c *ownerCase) { c.Pricing = "floor150"; c.Scale = 1; c.Fee = 4 })
	add("small-floor150", func(c *ownerCase) { c.Accounts = 8; c.Pricing = "floor150" })
	add("floor150-bonus", func(c *ownerCase) { c.Pricing = "floor150"; c.Bonus = true })
	if calendar != "4" {
		return cases
	}
	add("small-floor150-bonus", func(c *ownerCase) { c.Accounts = 8; c.Pricing = "floor150"; c.Bonus = true })
	add("specialist-floor150", func(c *ownerCase) { c.Accounts = 8; c.Specialist = true; c.Pricing = "floor150" })
	add("buffer100", func(c *ownerCase) { c.Pricing = "floor150"; c.Buffer = 100 })
	add("small-buffer100", func(c *ownerCase) { c.Accounts = 8; c.Pricing = "floor150"; c.Buffer = 100 })
	add("crowd", func(c *ownerCase) { c.Specialist = true })
	add("small-off-bonus", func(c *ownerCase) { c.Accounts = 8; c.Pricing = "off"; c.Bonus = true })
	add("small-bonus", func(c *ownerCase) { c.Accounts = 8; c.Bonus = true })
	for _, market := range []string{"A0", "A9"} {
		add("off-"+market, func(c *ownerCase) { c.Market = market; c.Pricing = "off" })
		add("bands-"+market, func(c *ownerCase) { c.Market = market })
	}
	add("off-limit", func(c *ownerCase) { c.Pricing = "off"; c.Limit = true })
	add("bands-limit", func(c *ownerCase) { c.Limit = true })
	add("flat", func(c *ownerCase) { c.Pricing = "flat" })
	add("division", func(c *ownerCase) { c.Pricing = "division" })
	for _, n := range []int64{2, 4, 5} {
		add(fmt.Sprintf("fee%d", n), func(c *ownerCase) { c.Fee = n })
	}
	for _, n := range []int64{20, 40, 50} {
		add(fmt.Sprintf("cut%d", n), func(c *ownerCase) { c.Cut = n })
	}
	add("no-premium", func(c *ownerCase) { c.Scale = 0 })
	add("soft", func(c *ownerCase) { c.Scale = 1 })
	return cases
}

type ownerPerformance struct {
	Starts, Placed, Wins int
	Prize                [3]int
}

type ownerHorse struct {
	Division, Band int
	Weekly         [][3]int
	// 競走DIV/格別の出走・入着・賞金。個体の維持費を格別に重複計上しない。
	First52, Classes map[string]ownerPerformance
}

type ownerAccountRow struct {
	ownerStats
	Strategy                                              string
	Money, Debt, Stake, Payout, Loan, LoanDays, Repayment int64
	RoleWeeks, Insufficient, Bets, Leaves, Rejoins        int64
}

type ownerPeriod struct {
	Accounts []ownerAccountRow
	Months   map[string]ownerFlow
	Ledger   int64
}

type ownerStudyCase struct {
	Rules      ownerCase
	Weekly     []ownerFlow
	Periods    map[int]ownerPeriod
	monthStart ownerFlow
	month      string
	months     map[string]ownerFlow
	book       *ownerBook
}

func (c *ownerStudyCase) monthAt(date string) {
	if date != c.month {
		if c.month != "" {
			c.months[c.month] = c.book.cash.minus(c.monthStart)
		}
		c.month, c.monthStart = date, c.book.cash
	}
}

func (c *ownerStudyCase) snapshot(week int) {
	b := c.book
	r := ownerPeriod{Months: map[string]ownerFlow{}, Ledger: b.model.ledgerEntries}
	for k, v := range c.months {
		r.Months[k] = v
	}
	r.Months[c.month] = b.cash.minus(c.monthStart)
	for i, p := range b.players {
		a := b.model.agents[i]
		stats := p.ownerStats
		for h, l := range b.stock {
			if l.uid == i+1 {
				stats.Liquidation += b.proceeds(h)
			}
		}
		r.Accounts = append(r.Accounts, ownerAccountRow{ownerStats: stats, Strategy: a.Strategy, Money: a.Balance.Available,
			Debt: a.Balance.Debt, Stake: a.Stake, Payout: a.Payout, Loan: a.Loan, LoanDays: a.LoanDays, Repayment: a.Repayment,
			RoleWeeks: a.Role.Total, Insufficient: a.Insufficient, Bets: a.Bets, Leaves: a.Leaves, Rejoins: a.Rejoins})
	}
	c.Periods[week] = r
}

type ownerReport struct {
	Version, SourceSHA, FinishSHA string
	Seed                          int64
	Weeks, Races, WinDifferences  int
	Horses                        map[int]*ownerHorse
	Cases                         []ownerStudyCase
}

// 4週分の公式着順だけで提示価格を一度固定。初期には選定根拠が無いので
// この観察中は全ケース馬主なし。成績点は後続の公開確定分だけを追記する。
func ownerRanking(score [41]int) []int {
	ids := make([]int, 40)
	for i := range ids {
		ids[i] = i + 1
	}
	sort.SliceStable(ids, func(i, j int) bool { return score[ids[i]] > score[ids[j]] })
	return ids
}

func (r *ownerReport) price(ids []int) {
	for i, h := range ids {
		v := r.Horses[h]
		v.Band = []int{500, 350, 250, 150, 100}[i/8]
		for _, c := range r.Cases {
			price := v.Band
			switch c.Rules.Pricing {
			case "off":
				price = 0
			case "flat":
				price = 300
			case "division":
				price = 250
				if v.Division == 1 {
					price = 350
				}
			case "floor150":
				price = max(150, price)
			}
			c.book.stock[h].price = int64(price)
		}
	}
}

func (r *ownerReport) observe(race racing.Race, finish []racing.EngineFinish, week int, score *[41]int) {
	class := fmt.Sprintf("%d/%s", race.Division, race.Grade)
	for _, f := range finish {
		h := r.Horses[f.HorseID]
		v := h.Classes[class]
		v.Starts++
		if f.Rank <= 5 {
			v.Placed++
			score[f.HorseID]++
			if f.Rank == 1 {
				v.Wins++
				score[f.HorseID] += 4
			}
			for j, p := range profilePrizes(race, f.Rank) {
				v.Prize[j] += p
				h.Weekly[week-1][j] += p
			}
		}
		h.Classes[class] = v
		if week <= 52 {
			h.First52[class] = v
		}
	}
}

func ownerMarkets(in racing.EngineInput, includeA9 bool) (map[string]racing.OddsSnapshot, error) {
	legacy, err := racing.CalculateOdds(in)
	if err != nil {
		return nil, err
	}
	odds := legacy
	const digest = "23cde9d5f1440299507269873999fae31b8f4d2038f12520f58cb9c2fd00df13"
	if racing.StandardProfileDigest(previewMarket) != digest {
		return nil, fmt.Errorf("changed certified profile")
	}
	if err := racing.FreezeCertifiedOdds(&odds, racing.StandardSales{Profile: previewMarket, ProfileDigest: digest}, previewMarket); err != nil {
		return nil, err
	}
	out := map[string]racing.OddsSnapshot{"A0": legacy, "R4": odds}
	if includeA9 {
		// P3.1 の比較候補 A9。単勝だけを温度7、係数0.9、1.1〜100倍で
		// 再計算する。丸め境界の近傍が出たら高精度照合が済むまで停止する。
		a9 := legacy
		a9.Entries = slices.Clone(legacy.Entries)
		for i, e := range legacy.Entries {
			sum := 0.0
			for _, other := range legacy.Entries {
				sum += math.Exp((other.Rating - e.Rating) / 7)
			}
			raw := 9 * sum
			if raw >= 11 && raw < 1001 && math.Abs(raw-math.Round(raw)) < 1e-9 {
				return nil, fmt.Errorf("A9 price boundary")
			}
			a9.Entries[i].Probability = 1 / sum
			a9.Entries[i].Tenths = max(11, min(1000, int(math.Floor(raw))))
		}
		out["A9"] = a9
	}
	return out, nil
}

func (r *ownerReport) runWeek(s racing.Schedule, week int, m racing.Master, inputs *profileReplay, score *[41]int, trace *json.Encoder) error {
	ranked := ownerRanking(*score)
	if week == 5 {
		r.price(ranked)
	}
	start := make([]ownerFlow, len(r.Cases))
	for i := range r.Cases {
		c := &r.Cases[i]
		start[i] = c.book.cash
		c.monthAt(s.Week.In(financeJST).Format("2006-01"))
		if err := c.book.begin(week); err != nil {
			return err
		}
	}
	for slot, race := range s.Races {
		expected := s.Week.AddDate(0, 0, slot/2).Add([]time.Duration{12*time.Hour + 30*time.Minute, 21 * time.Hour}[slot%2])
		if !race.Start.Equal(expected) || race.Cancelled || race.Division < 1 || race.Division > 2 || len(race.Entries) != [3]int{0, 8, 6}[race.Division] {
			return fmt.Errorf("nonstandard saved race")
		}
		in, err := inputs.input(s, slot, m)
		if err != nil {
			return err
		}
		markets, err := ownerMarkets(in, s.Version == "4")
		if err != nil {
			return err
		}
		if !slices.Equal(markets["R4"].Entries, markets["A0"].Entries) {
			r.WinDifferences++
		}
		// 入力・オッズ・全着順を1回だけ作り、全対照へ読み取り専用で渡す。
		result, err := racing.RunRace(in)
		if err != nil {
			return err
		}
		if err := trace.Encode(result.Finish); err != nil {
			return err
		}
		r.Races++
		month := race.Start.In(financeJST).Format("2006-01")
		for i := range r.Cases {
			c := &r.Cases[i]
			b := c.book
			c.monthAt(month)
			b.cutoff(race, race.Start, false)
			snapshot := b.start(race)
			plan := p3RacePlan{}
			if c.Rules.Specialist {
				plan.absent = func(int) bool { return true }
			}
			if err := b.model.replayRace(in, result, markets[c.Rules.Market], plan); err != nil {
				return err
			}
			if err := b.settle(&snapshot, result.Finish); err != nil {
				return err
			}
			b.cutoff(race, race.Start, true)
			// 月曜昼精算後に前週までの公開順位で買う。短期組は日曜昼精算後、
			// 最終レース前に売ってもその週の維持費を免れない。
			if slot == 0 && week >= 5 {
				if err := b.trade(ranked); err != nil {
					return err
				}
			}
			if slot == 12 {
				if err := b.divestShort(); err != nil {
					return err
				}
			}
			if slot == 13 {
				if err := b.closeWeek(race.Start); err != nil {
					return err
				}
				c.Weekly = append(c.Weekly, b.cash.minus(start[i]))
				if week == 52 || week == r.Weeks {
					c.snapshot(week)
				}
			}
		}
		r.observe(race, result.Finish, week, score)
	}
	return nil
}

func replayOwners(src io.Reader, seed int64, version string, weeks int) (*ownerReport, error) {
	if (version != "4" && version != "test-91-A") || weeks < 1 || weeks > 520 {
		return nil, fmt.Errorf("invalid owner experiment settings")
	}
	m, err := racing.GenerateMasterVersion(seed, racing.V9MasterVersion)
	if err != nil {
		return nil, err
	}
	report := &ownerReport{Seed: seed, Version: version, Weeks: weeks, Horses: map[int]*ownerHorse{}}
	p := profileReplay{Horses: map[int]*profileHorse{}, Gaps: map[int]int{}, Streaks: map[int]int{}, exposed: map[int64]bool{}}
	for _, h := range m.Horses {
		p.Horses[h.ID] = &profileHorse{Division: h.Division}
		report.Horses[h.ID] = &ownerHorse{Division: h.Division, Weekly: make([][3]int, weeks), First52: map[string]ownerPerformance{}, Classes: map[string]ownerPerformance{}}
	}
	for _, c := range ownerCases(version) {
		b, err := newOwnerBook(seed, c)
		if err != nil {
			return nil, err
		}
		report.Cases = append(report.Cases, ownerStudyCase{Rules: c, book: b, Periods: map[int]ownerPeriod{}, months: map[string]ownerFlow{}})
	}
	rng := rand.New(rand.NewSource(seed))
	hash, finish := sha256.New(), sha256.New()
	decoder := json.NewDecoder(io.TeeReader(src, hash))
	decoder.DisallowUnknownFields()
	trace := json.NewEncoder(finish)
	start := time.Date(2027, 1, 4, 0, 0, 0, 0, financeJST)
	var score [41]int
	for w := 1; w <= weeks; w++ {
		var row struct {
			racing.Schedule
			CalendarSHA string
			SeriesIDs   []string
		}
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		if row.Version != version || !row.Week.Equal(start.AddDate(0, 0, 7*(w-1))) || row.Seed != rng.Int63() || len(row.Races) != 14 {
			return nil, fmt.Errorf("misaligned schedule at week %d", w)
		}
		if version == "4" && (row.CalendarSHA != "" || row.SeriesIDs != nil) ||
			version != "4" && (row.CalendarSHA != "029d29ef3234e0a749841c97efa1983d6a01021e594c67cb27a0b48bef7abc6e" || len(row.SeriesIDs) != 14) {
			return nil, fmt.Errorf("mixed calendar")
		}
		if err := report.runWeek(row.Schedule, w, m, &p, &score, trace); err != nil {
			return nil, fmt.Errorf("week %d: %w", w, err)
		}
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF || p.InvalidStarts != 0 {
		return nil, fmt.Errorf("extra data or invalid starts: %v / %d", err, p.InvalidStarts)
	}
	report.SourceSHA = fmt.Sprintf("%x", hash.Sum(nil))
	report.FinishSHA = fmt.Sprintf("%x", finish.Sum(nil))
	return report, nil
}

var ownerInputSHA = flag.String("owner-source-sha", "", "decompressed #91 schedule SHA-256")

func TestReplayOwnerEconomy(t *testing.T) {
	if *ownerInputSHA == "" {
		t.Skip("requires synthetic schedules and -owner-source-sha")
	}
	in, err := os.Open(*profileInput)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	z, err := gzip.NewReader(in)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	report, err := replayOwners(z, *profileSeed, *profileVersion, *profileWeeks)
	if err != nil {
		t.Fatal(err)
	}
	if report.SourceSHA != *ownerInputSHA {
		t.Fatal("wrong schedule digest")
	}
	out, err := os.OpenFile(*profileResult, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(out).Encode(report); err != nil {
		out.Close()
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}
