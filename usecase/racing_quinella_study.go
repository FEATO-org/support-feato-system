package usecase

import (
	"io"
	"math"
	"slices"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// AnalyzeQuinella は試験運用の4券種から馬連の上限だけを反実仮想で比較する。
// 100/250/500倍の発売profileは追加せず、発券・精算経路にも接続しない。
func AnalyzeQuinella(in io.Reader) (LinkedStudy, error) {
	return analyzePair(in, racing.TicketQuinella, []int{1000, 2000, 2500, 5000})
}

func analyzePair(in io.Reader, market racing.StandardKind, ceilings []int) (LinkedStudy, error) {
	const profile racing.StandardProfile = "r4x1-b-v1"
	report := LinkedStudy{
		Cutoffs: map[int]map[int]LinkedSample{},
		Digests: map[racing.StandardProfile]string{profile: racing.StandardProfileDigest(profile)},
	}
	var caps []*linkedCap
	for _, ceiling := range ceilings {
		caps = append(caps, newLinkedCap(market, ceiling))
	}
	return analyzeLinked(in, report, profile, market, caps)
}

// 馬単の両順序を丸める前に合計する。共通Qの的中質量は精算と同じHitで
// 検算し、既存の上限で凍結価格と一致しない試行を集計対象にしない。
func observeQuinella(d racing.RankDistribution, spec racing.StandardProfileSpec, cert *racing.StandardCertificate, price racing.StandardPrice, q *linkedQuote, top [3]int, keys []string, caps []*linkedCap) (float64, error) {
	p, err := d.Probability(price.Kind, price.Selection, 0)
	if err != nil {
		return 0, err
	}
	var ab, ba float64
	a, b := price.Selection[0], price.Selection[1]
	for _, order := range d.Second {
		switch [2]int(order.Horses[:2]) {
		case [2]int{a, b}:
			ab = order.Probability
		case [2]int{b, a}:
			ba = order.Probability
		}
	}
	if ab <= 0 || ba <= 0 || math.Abs(p-(ab+ba)) > 1e-12 {
		return 0, ErrFinanceInvariant
	}
	pop := "other"
	if slices.Contains(price.Selection, top[0]) {
		pop = "favoriteIncluded"
		if slices.Contains(price.Selection, top[1]) {
			pop = "favorite12"
		}
	}
	return observePairPrice(p, spec, cert, price, q, append(keys, pop, linkedBand(p)), caps)
}

// 馬連と馬単で同じQ、切捨て、係数の対照、口座用の価格補正を使う。
// 昇順の候補のうち最大の上限で計算し、小さい上限は集計時に適用する。
func observePairPrice(p float64, spec racing.StandardProfileSpec, cert *racing.StandardCertificate, price racing.StandardPrice, q *linkedQuote, keys []string, caps []*linkedCap) (float64, error) {
	coefficient := spec.PriceCoefficient(price.Kind)
	maximum := caps[len(caps)-1].ceiling
	raw, err := racing.PriceTenths(p, coefficient, 11, maximum)
	if err != nil {
		return 0, err
	}
	base90, err := racing.PriceTenths(p, .90, 11, maximum)
	if err != nil {
		return 0, err
	}
	var weight int64
	for _, outcome := range cert.Outcomes {
		if q.rule.Hit(price.Selection, outcome.Horses[:]) {
			weight += outcome.Weight
		}
	}
	safe := maximum
	if weight > 0 {
		safe = min(safe, int(10*cert.Denominator/weight))
	}
	// q は試算用のコピー。価格表も他券種の上限も変更しない。
	q.tenths = min(raw, safe)
	if min(q.tenths, q.rule.MaxTenths) != price.Tenths || int64(q.tenths)*weight > 10*cert.Denominator {
		return 0, ErrFinanceInvariant
	}
	for _, cap := range caps {
		cap.observe(keys, p, *q, raw)
		all := cap.bins["all"]
		if q.hit {
			all.Base90Tenths += int64(min(cap.ceiling, safe, base90))
			all.UnroundedTenths += min(float64(min(cap.ceiling, safe)), max(11.0, coefficient*10/p))
		}
		switch min(q.tenths, cap.ceiling) {
		case 10:
			all.Even++
		case 11:
			all.PlusOne++
		}
		cap.bins["all"] = all
	}
	return p, nil
}
