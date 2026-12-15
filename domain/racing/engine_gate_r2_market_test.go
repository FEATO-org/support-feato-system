package racing

import (
	"fmt"
	"math"
	"reflect"
	"slices"
	"sort"
	"testing"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
)

// 試験運用承認済みの価格方式。発売中の競走・台帳は取得しない。
const gateR2TrialProfile StandardProfile = "r4x1-b-v1"
const gateR2TrialDigest = "23cde9d5f1440299507269873999fae31b8f4d2038f12520f58cb9c2fd00df13"

type gateR2Quote struct {
	ID, Tenths  int
	Probability float64
}

type gateR2Market struct {
	Name   string
	Limit  int64
	Floor  int
	Quotes []gateR2Quote
}

func gateR2Quotes(in EngineInput, verifyFull bool) ([2]gateR2Market, error) {
	var out [2]gateR2Market
	legacy, err := CalculateOdds(in)
	if err != nil {
		return out, err
	}
	certified := legacy
	sales := StandardSales{Profile: gateR2TrialProfile, ProfileDigest: gateR2TrialDigest}
	if err := FreezeCertifiedOdds(&certified, sales, gateR2TrialProfile); err != nil {
		return out, err
	}
	if verifyFull {
		all := legacy
		sales.MultiWin, sales.Place, sales.Quinella, sales.Exacta = true, true, true, true
		if err := FreezeCertifiedOdds(&all, sales, gateR2TrialProfile); err != nil {
			return out, err
		}
		if !slices.Equal(certified.Entries, all.Entries) || !reflect.DeepEqual(certified.Standard.Certificate, all.Standard.Certificate) {
			return out, fmt.Errorf("win-only certification changed prices or certificate")
		}
	}
	byHorse := make(map[int]int64, len(in.Entries))
	cert := certified.Standard.Certificate
	for _, outcome := range cert.Outcomes {
		byHorse[outcome.Horses[0]] += outcome.Weight
	}
	for i, s := range []OddsSnapshot{legacy, certified} {
		quote := gateR2Market{Name: s.Version, Floor: 11, Limit: fgb.LegacyStakeLimit}
		if i == 1 {
			quote.Floor, quote.Limit = 10, s.PurchaseLimit()
		}
		for _, e := range s.Entries {
			prob := e.Probability
			if i == 1 {
				prob = float64(byHorse[e.HorseID]) / float64(cert.Denominator)
			}
			quote.Quotes = append(quote.Quotes, gateR2Quote{e.HorseID, e.Tenths, prob})
		}
		sort.Slice(quote.Quotes, func(i, j int) bool {
			a, b := quote.Quotes[i], quote.Quotes[j]
			if a.Tenths != b.Tenths {
				return a.Tenths < b.Tenths
			}
			return a.ID < b.ID
		})
		out[i] = quote
	}
	return out, nil
}

type gateR2ChoiceEntry struct{ id, number, primary int }

type gateR2PublicProfiles map[int][4]int

func (p gateR2PublicProfiles) confidentlyFront(id int) bool {
	c := p[id]
	// #94で表示される確定済み通算の序盤脚質。小標本と後方脚質との最多同点は見送る。
	return c[0]+c[1]+c[2]+c[3] >= 5 && max(c[0], c[1]) > max(c[2], c[3])
}

func (p gateR2PublicProfiles) observe(hs []gateR2Observation) {
	for _, h := range hs {
		counts := p[h.id]
		counts[h.actual]++
		p[h.id] = counts
	}
}

// 予測に当該レースの実脚質・着順・実況を渡さない。private の第一脚質は
// 選んだseedで確定した非公開値なので、情報優位の診断だけに使う。
func gateR2Choices(entries []gateR2ChoiceEntry, random int, history, fixedHistory map[int]int, profiles, fixedProfiles gateR2PublicProfiles) map[string]int {
	n := len(entries)
	parity := n + 1
	picks := map[string]int{"random": random, "favorite": entries[0].id}
	type proxy struct {
		key   string
		prior map[int]int
	}
	proxies := []proxy{{"public_front_", history}, {"public_control_history_", fixedHistory}}
	for _, e := range entries {
		if e.number == 1 {
			picks["innermost"] = e.id
		}
		if e.number == n {
			picks["outermost"] = e.id
		}
		side := "inner"
		if 2*e.number == parity {
			continue
		}
		if 2*e.number > parity {
			side = "outer"
		}
		key := "private_front_" + side
		if e.primary <= 1 && picks[key] == 0 {
			picks[key] = e.id
		}
		key = "public_profile_" + side
		if profiles.confidentlyFront(e.id) && picks[key] == 0 {
			picks[key] = e.id
		}
		key = "public_control_profile_" + side
		if fixedProfiles.confidentlyFront(e.id) && picks[key] == 0 {
			picks[key] = e.id
		}
		for _, p := range proxies {
			key := p.key + side
			if p.prior[e.id] > p.prior[picks[key]] {
				picks[key] = e.id
			}
		}
	}
	return picks
}

const gateR2Stake = fgb.StakeUnit

type gateR2MarketBin struct {
	Stake, Returned, Hits int64
	Expected              float64
}

func (b *gateR2MarketBin) tally(quote gateR2Quote, win bool) {
	b.Stake += gateR2Stake
	b.Expected += quote.Probability * float64(quote.Tenths)
	if win {
		b.Hits++
		b.Returned += int64(quote.Tenths)
	}
}

type gateR2Wallet struct {
	gateR2MarketBin
	Balance fgb.Balances
}

func (w *gateR2Wallet) settle(m gateR2Market, q gateR2Quote, win bool, initial int64) error {
	before := w.Balance
	reserved, err := fgb.Apply(w.Balance, fgb.Reserve(gateR2Stake))
	if err != nil || reserved.NetWorth() != before.NetWorth() || reserved.Held != gateR2Stake {
		return fmt.Errorf("invalid reserve: %v", err)
	}
	var returned int64
	if win {
		returned, err = fgb.PayoutForStandardContract(gateR2Stake, q.Tenths, m.Floor, 1000, m.Limit)
		if err != nil {
			return err
		}
	}
	w.Balance, err = fgb.Apply(reserved, fgb.Delta{Available: returned, Held: -gateR2Stake})
	w.tally(q, win)
	if err != nil || w.Balance.Held != 0 || w.Balance.Debt != 0 ||
		w.Balance.Available != initial-w.Stake+w.Returned ||
		w.Balance.Available != before.Available-gateR2Stake+returned {
		return fmt.Errorf("balance reconciliation failed: %v", err)
	}
	return nil
}

type gateR2MarketTally struct {
	Name                           string
	Popularity                     [9]gateR2MarketBin
	InnerHalf, OuterHalf           gateR2MarketBin
	UniformExpected, UniformActual float64
	Strategies                     map[string]*gateR2Wallet
}

func (m *gateR2MarketTally) record(market gateR2Market, hs []gateR2Observation, random, winner int, history, fixedHistory map[int]int, profiles, fixedProfiles gateR2PublicProfiles, limit int) error {
	m.Name = market.Name
	if m.Strategies == nil {
		m.Strategies = make(map[string]*gateR2Wallet)
	}
	n := len(hs)
	entries := make([]gateR2ChoiceEntry, 0, n)
	for _, q := range market.Quotes {
		for _, h := range hs {
			if h.id == q.ID {
				entries = append(entries, gateR2ChoiceEntry{q.ID, h.number, h.primary})
				break
			}
		}
	}
	if len(entries) != n {
		return fmt.Errorf("incomplete market")
	}
	picks := gateR2Choices(entries, random, history, fixedHistory, profiles, fixedProfiles)
	for i, q := range market.Quotes {
		hit := q.ID == winner
		m.Popularity[i+1].tally(q, hit)
		number := entries[i].number
		switch {
		case 2*number < n+1:
			m.InnerHalf.tally(q, hit)
		case 2*number > n+1:
			m.OuterHalf.tally(q, hit)
		}
		m.UniformExpected += q.Probability * float64(q.Tenths) / float64(n)
		if hit {
			m.UniformActual += float64(q.Tenths) / float64(n)
		}
		for strategy, pick := range picks {
			if pick != q.ID {
				continue
			}
			w := m.Strategies[strategy]
			initial := int64(limit) * gateR2Stake
			if w == nil {
				w = &gateR2Wallet{Balance: fgb.Balances{Available: initial}}
				m.Strategies[strategy] = w
			}
			if err := w.settle(market, q, hit, initial); err != nil {
				return fmt.Errorf("%s: %w", strategy, err)
			}
		}
	}
	return nil
}

func TestGateR2StudyMarketControls(t *testing.T) {
	for n := 4; n <= 8; n++ {
		in := gateR2Fixture(t, n, 0)
		prices, err := gateR2Quotes(in, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, market := range prices {
			total := 0.0
			for _, q := range market.Quotes {
				total += q.Probability
			}
			if math.Abs(total-1) > 1e-12 {
				t.Fatalf("unbalanced probabilities: %s %.12f", market.Name, total)
			}
		}
	}
	entries := []gateR2ChoiceEntry{{1, 1, 3}, {2, 5, 0}, {3, 2, 0}, {4, 3, 0}, {5, 4, 3}}
	picks := gateR2Choices(entries, 5, nil, nil, nil, nil)
	if picks["private_front_inner"] != 3 || picks["private_front_outer"] != 2 || picks["random"] != 5 ||
		picks["favorite"] != 1 || picks["public_front_inner"] != 0 || picks["public_front_outer"] != 0 {
		t.Fatal("incorrect untrained selection")
	}
	prior := map[int]int{1: 1, 2: 1, 3: 1, 4: 99, 5: 2} // 中央の4は選ばない。
	picks = gateR2Choices(entries, 5, prior, nil, nil, nil)
	if picks["public_front_inner"] != 1 || picks["public_front_outer"] != 5 ||
		picks["public_control_history_inner"] != 0 {
		t.Fatal("incorrect prior-only selection or mismatched history")
	}
	profiles := gateR2PublicProfiles{1: {4, 0, 0, 0}, 2: {2, 1, 2, 0}, 3: {0, 5, 0, 0}, 5: {5, 0, 0, 0}}
	picks = gateR2Choices(entries, 5, nil, nil, profiles, nil)
	if picks["public_profile_inner"] != 3 || picks["public_profile_outer"] != 5 ||
		picks["public_control_profile_inner"] != 0 {
		t.Fatal("invalid historical style eligibility, or isolated control contains results")
	}
}
