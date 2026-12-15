package racing

import (
	"fmt"
	"math"
	"sort"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
)

// 公開面の試作。馬詳細・競馬新聞・結果で同じ行を使い、基準・内部走法・
// seed・調子・補正率を持つ構造体を埋め込まない。旧版はゼロ値のまま。
type publicBody struct {
	KG     int
	Change *int
	Gait   string
}

func (v bodyMeasure) public() publicBody {
	if !v.Profile.valid() || !validKG(v.Profile.Base, v.KG) {
		return publicBody{}
	}
	label := []string{"ピッチ型", "ややピッチ型", "中間型", "ややストライド型", "ストライド型"}
	idx := 0
	for _, threshold := range []int{-3, -1, 2, 4} {
		if v.Profile.Gait >= threshold {
			idx++
		}
	}
	p := publicBody{KG: v.KG, Gait: label[idx]}
	if v.PreviousKG != 0 {
		d := v.KG - v.PreviousKG
		p.Change = &d
	}
	return p
}

func (p publicBody) line() string {
	if p.KG == 0 {
		return "馬体重 ―／走法 ―"
	}
	d := "―"
	if p.Change != nil {
		d = fmt.Sprintf("%+dkg", *p.Change)
	}
	return fmt.Sprintf("%dkg（%s）／%s", p.KG, d, p.Gait)
}

// 競走の公開情報だけを引数にする。直近5走の平均を基準の代理とし、
// 5走未満・同点は単勝価格昇順、馬ID昇順。今回を観測履歴に入れるのは選択後。
func bodyPicks(ordered []PublicOddsEntry, now map[int]publicBody, history map[int][]int, straight int) map[string]PublicOddsEntry {
	picks := map[string]PublicOddsEntry{}
	scores := map[string]float64{}
	for _, e := range ordered {
		observe := func(name string, score float64) {
			if best, ok := scores[name]; !ok || score > best {
				scores[name] = score
				picks[name] = e
			}
		}
		observe("favorite", 0)
		id := e.HorseID
		p := now[id]
		gait := map[string]int{"ピッチ型": -2, "ややピッチ型": -1, "ややストライド型": 1, "ストライド型": 2}[p.Gait]
		observe("gait", float64(gait*(straight-400)))
		past := history[id]
		if len(past) < 5 {
			continue
		}
		sum := 0
		for _, kg := range past[len(past)-5:] {
			sum += kg
		}
		shift := float64(5*p.KG-sum) / float64(sum)
		observe("gain", shift)
		observe("loss", -shift)
		observe("near", -math.Abs(shift))
	}
	for _, name := range []string{"gain", "loss", "near"} {
		if _, ok := picks[name]; !ok {
			picks[name] = picks["favorite"]
		}
	}
	return picks
}

const bodyMarketDigest = "23cde9d5f1440299507269873999fae31b8f4d2038f12520f58cb9c2fd00df13"

type bodyQuote struct {
	Rule  StandardRule
	Price StandardPrice
	P     float64
}

type bodyMarket struct {
	Ordered []PublicOddsEntry
	Quotes  []bodyQuote
}

// 全方式で同じ発売時価格を使う。R4 の整数上限・証明・発売可否は既存計算に委ねる。
func freezeBodyMarket(in EngineInput) (bodyMarket, error) {
	const profile StandardProfile = "r4x1-b-v1"
	sales := StandardSales{Profile: profile, ProfileDigest: bodyMarketDigest, MultiWin: true, Place: true, Quinella: true, Exacta: true}
	if StandardProfileDigest(profile) != bodyMarketDigest {
		return bodyMarket{}, fmt.Errorf("changed market definition")
	}
	odds, err := CalculateOdds(in)
	if err != nil {
		return bodyMarket{}, err
	}
	if err = FreezeCertifiedOdds(&odds, sales, profile); err != nil {
		return bodyMarket{}, err
	}
	if odds.Version != CertifiedSnapshotVersion || odds.PurchaseLimit() != fgb.StandardStakeLimit || len(odds.Standard.Unavailable) > 0 {
		return bodyMarket{}, fmt.Errorf("unexpected R00 market")
	}
	market := bodyMarket{Ordered: odds.Public().Entries}
	sort.Slice(market.Ordered, func(i, j int) bool {
		a, b := market.Ordered[i], market.Ordered[j]
		if a.Tenths != b.Tenths {
			return a.Tenths < b.Tenths
		}
		return a.HorseID < b.HorseID
	})
	spec, err := StandardProfileSpecification(profile)
	if err != nil {
		return bodyMarket{}, err
	}
	forecast, err := NewDepthRankDistribution(odds.Entries, spec.Temperatures)
	if err != nil {
		return bodyMarket{}, err
	}
	for _, rule := range odds.Standard.Rules {
		for _, price := range odds.Standard.Prices {
			if price.Kind != rule.Kind {
				continue
			}
			var p float64
			if rule.Kind == TicketWin {
				for _, o := range odds.Entries {
					if o.HorseID == price.Selection[0] {
						p = o.Probability
					}
				}
			} else {
				p, err = forecast.Probability(rule.Kind, price.Selection, rule.Places)
				if err != nil {
					return bodyMarket{}, err
				}
			}
			if !finite(p) || p <= 0 || p >= 1 {
				return bodyMarket{}, fmt.Errorf("bad prediction")
			}
			market.Quotes = append(market.Quotes, bodyQuote{rule, price, p})
		}
	}
	return market, nil
}

type bodyReturns struct {
	N, Hits, Tenths int
	Brier, LogLoss  float64
}

type bodyAccount struct {
	Balance                   fgb.Balances
	Stake, Paid, Loan, Repaid int64
	FixedTenths, Short        int
}

// 1戦100 F$の合成口座。資金不足に関係なく選ぶ仮想指標と実際の残高を分ける。
func (a *bodyAccount) play(slot int, choice PublicOddsEntry, winner int) error {
	apply := func(d fgb.Delta) error {
		b, err := fgb.Apply(a.Balance, d)
		if err == nil {
			a.Balance = b
		}
		return err
	}
	if slot%2 == 0 {
		d := fgb.Loan(a.Balance)
		if err := apply(d); err != nil {
			return err
		}
		a.Loan += d.Debt
	}
	won := choice.HorseID == winner
	if won {
		a.FixedTenths += choice.Tenths
	}
	stake := min(100, a.Balance.Available/10*10)
	if stake < 100 {
		a.Short++
	}
	if stake > 0 {
		if err := apply(fgb.Reserve(stake)); err != nil {
			return err
		}
		a.Stake += stake
		d := fgb.Forfeit(stake)
		if won {
			payout, err := fgb.PayoutForStandardContract(stake, choice.Tenths, 10, 1000, fgb.StandardStakeLimit)
			if err != nil {
				return err
			}
			d.Available = payout
			a.Paid += payout
		}
		if err := apply(d); err != nil {
			return err
		}
	}
	if slot == 13 {
		d := fgb.Repay(a.Balance)
		if err := apply(d); err != nil {
			return err
		}
		a.Repaid -= d.Debt
	}
	if a.Balance.Held != 0 || a.Balance.Debt != a.Loan-a.Repaid ||
		a.Balance.NetWorth() != fgb.InitialGrant().Available+a.Paid-a.Stake {
		return fmt.Errorf("economic mismatch")
	}
	return nil
}

func (r *bodyStudy) settle(slot int, result EngineResult, market bodyMarket, picks map[string]PublicOddsEntry) error {
	var finish [8]int
	for i, f := range result.Finish {
		finish[i] = f.HorseID
	}
	for _, q := range market.Quotes {
		m := r.Markets[q.Rule.Kind]
		m.N++
		if q.Rule.Hit(q.Price.Selection, finish[:]) {
			m.Hits++
			m.Tenths += q.Price.Tenths
			m.Brier += (1 - q.P) * (1 - q.P)
			m.LogLoss -= math.Log(q.P)
			if q.Rule.Kind == TicketWin {
				r.Random += float64(q.Price.Tenths) / float64(len(result.Finish)) / 10
				r.LogLoss -= math.Log(q.P)
			}
		} else {
			m.Brier += q.P * q.P
			m.LogLoss -= math.Log1p(-q.P)
		}
		r.Markets[q.Rule.Kind] = m
	}
	for name, choice := range picks {
		a, ok := r.Accounts[name]
		if !ok {
			a.Balance.Available = fgb.InitialGrant().Available
		}
		if err := a.play(slot, choice, finish[0]); err != nil {
			return err
		}
		r.Accounts[name] = a
	}
	return nil
}
