package usecase

import (
	"io"
	"slices"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// AnalyzeTrio は共通の上位3着を使い、三連複の上限だけを変える。
// 現行4券種との混合と、未採用3券種を同時に持つ負荷試験を区別する。
func AnalyzeTrio(in io.Reader) (LinkedStudy, error) {
	const profile racing.StandardProfile = "r4x1-b-u1000-v1"
	report := LinkedStudy{Cutoffs: map[int]map[int]LinkedSample{}, Digests: map[racing.StandardProfile]string{}}
	var caps []*linkedCap
	for _, id := range []racing.StandardProfile{"r4x1-b-u100-v1", "r4x1-b-u250-v1", "r4x1-b-u500-v1", profile} {
		spec, err := racing.StandardProfileSpecification(id)
		if err != nil {
			return report, err
		}
		report.Digests[id] = racing.StandardProfileDigest(id)
		caps = append(caps, newLinkedCap(racing.TicketTrio, spec.TrioCeiling))
	}
	return analyzeLinked(in, report, profile, racing.TicketTrio, caps)
}

type trioStudyQuote struct {
	linkedQuote
	probability float64
}

// 順不同3頭の価格を、丸め前の6順列の合計とQの的中質量から再検算する。
// 共通分布も価格表も馬ID順なので、順序または組数の不一致は集計しない。
func observeTrio(sets []racing.RankOutcome, index int, spec racing.StandardProfileSpec, cert *racing.StandardCertificate, price racing.StandardPrice, q *linkedQuote, top [3]int, keys []string, caps []*linkedCap) (float64, error) {
	if index >= len(sets) || sets[index].Horses != [3]int(price.Selection) {
		return 0, ErrFinanceInvariant
	}
	p := sets[index].Probability
	pop := "other"
	if slices.Contains(price.Selection, top[0]) {
		pop = "favoriteIncluded"
		slices.Sort(top[:])
		if sets[index].Horses == top {
			pop = "favorite123"
		}
	}
	return observeTopThreePrice(p, spec, cert, price, q, append(keys, pop, linkedBand(p)), caps)
}

// 1頭ずつの価格を足したり、三連単の丸め済み倍率を確率に戻したりしない。
// 同一上限なら三連複側の確率・Q質量が大きく、価格の逆転は起こり得ない。
// 三連単の上限だけが低い場合を含めて、比較の分母は全順列とする。
func compareTrioOrders(orders []racing.RankOutcome, ordered []linkedQuote, trios map[[3]int]trioStudyQuote, caps []*linkedCap) error {
	if len(orders) != len(ordered) || len(orders) != 6*len(trios) {
		return ErrFinanceInvariant
	}
	for i, order := range orders {
		h := order.Horses
		slices.Sort(h[:])
		trio, ok := trios[h]
		if !ok || trio.probability < order.Probability || ordered[i].hit && !trio.hit || ordered[i].rule.MaxTenths != 10000 {
			return ErrFinanceInvariant
		}
		for _, cap := range caps {
			quote := min(trio.tenths, cap.ceiling)
			if quote > ordered[i].tenths {
				return ErrFinanceInvariant
			}
			all := cap.bins["all"]
			all.OrderedComparisons++
			if quote > min(ordered[i].tenths, 1000) {
				all.AboveTrifecta100++
			}
			if quote > min(ordered[i].tenths, 5000) {
				all.AboveTrifecta500++
			}
			cap.bins["all"] = all
		}
	}
	return nil
}
