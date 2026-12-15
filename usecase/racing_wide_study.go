package usecase

import (
	"context"
	"io"
	"math"
	"slices"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// GenerateWideFourDataset は母集団に4頭立てがない場合の感度試験。
// 元の開催履歴・調子は変えず、馬番1〜4だけで通常エンジンを再実行する。
// 元の着順から5番以降を消したものでも、実際の4頭番組でもない。
func GenerateWideFourDataset(ctx context.Context, out io.Writer, seed int64, weeks int, source string) (StandardDatasetSummary, error) {
	if source == "" {
		return StandardDatasetSummary{}, ErrFinanceInvariant
	}
	return generateStandardDataset(ctx, out, seed, weeks, "wide-four/"+source, racing.SlotScheduleVersion, true)
}

// AnalyzeWide は形式3の既存4券種と同じQにワイドだけを追加する。
// 4頭を除く比較では、その競走でワイドを追加しない既存券種の口座を使う。
func AnalyzeWide(in io.Reader) (LinkedStudy, error) {
	const profile racing.StandardProfile = "r4x1-b-w4c250-v1"
	report := LinkedStudy{Cutoffs: map[int]map[int]LinkedSample{}, Digests: map[racing.StandardProfile]string{}}
	var caps []*linkedCap
	for _, id := range []racing.StandardProfile{"r4x1-b-w4c100-v1", profile, "r4x1-b-w5c100-v1", "r4x1-b-w5c250-v1"} {
		spec, err := racing.StandardProfileSpecification(id)
		if err != nil {
			return report, err
		}
		report.Digests[id] = racing.StandardProfileDigest(id)
		if spec.WideMinimumField == 4 {
			caps = append(caps, newLinkedCap(racing.TicketWide, spec.WideCeiling))
		}
	}
	return analyzeLinked(in, report, profile, racing.TicketWide, caps)
}

// 3頭の集合ごとに6順列を一度だけ合算。浮動小数点の加算順が変わらないよう、
// mapは添字の検索にだけ使い、列挙は共通PLが生成した順を維持する。
func linkedThirdSets(d racing.RankDistribution) ([]racing.RankOutcome, error) {
	sets := make([]racing.RankOutcome, 0, len(d.Third)/6)
	index := make(map[[3]int]int, cap(sets))
	counts := make([]int, 0, cap(sets))
	for _, event := range d.Third {
		key := event.Horses
		slices.Sort(key[:])
		i, ok := index[key]
		if !ok {
			i = len(sets)
			index[key] = i
			counts = append(counts, 0)
			sets = append(sets, racing.RankOutcome{Horses: key})
		}
		sets[i].Probability += event.Probability
		counts[i]++
	}
	if len(sets)*6 != len(d.Third) || slices.ContainsFunc(counts, func(n int) bool { return n != 6 }) {
		return nil, ErrFinanceInvariant
	}
	return sets, nil
}

func observeWide(d racing.RankDistribution, sets []racing.RankOutcome, spec racing.StandardProfileSpec, cert *racing.StandardCertificate, price racing.StandardPrice, q *linkedQuote, top [3]int, keys []string, caps []*linkedCap) (float64, error) {
	p, err := d.Probability(price.Kind, price.Selection, q.rule.Places)
	if err != nil {
		return 0, err
	}
	pair, err := d.Probability(racing.TicketQuinella, price.Selection, 0)
	if err != nil {
		return 0, err
	}
	var subset float64
	for _, set := range sets {
		if slices.Contains(set.Horses[:], price.Selection[0]) && slices.Contains(set.Horses[:], price.Selection[1]) {
			subset += set.Probability
		}
	}
	if p+1e-12 < pair || math.Abs(subset-p) > 1e-12 {
		return 0, ErrFinanceInvariant
	}
	pop := "other"
	if slices.Contains(price.Selection, top[0]) {
		pop = "favoriteIncluded"
		if slices.Contains(price.Selection, top[1]) {
			pop = "favorite12"
		}
	}
	return observeTopThreePrice(p, spec, cert, price, q, append(keys, pop, linkedBand(p)), caps)
}

// ワイド・三連複とも、通常下限とQが拮抗する高確率帯を共通の条件で観測する。
func observeTopThreePrice(p float64, spec racing.StandardProfileSpec, cert *racing.StandardCertificate, price racing.StandardPrice, q *linkedQuote, keys []string, caps []*linkedCap) (float64, error) {
	if p >= .5 {
		keys = append(keys, "p>=.5")
	}
	if p > 9.0/11 {
		keys = append(keys, "floor")
	}
	if p > 10.0/11 {
		keys = append(keys, "p>10/11")
	}
	if _, err := observePairPrice(p, spec, cert, price, q, keys, caps); err != nil {
		return 0, err
	}
	// Qが元返しを要求しても1.1倍に引き上げる危険と、下限なし（最低1.0倍）
	// との差を集計するだけで、証明を満たさない価格で購入・精算しない。
	for _, cap := range caps {
		all := cap.bins["all"]
		if q.hit {
			actual := min(q.tenths, cap.ceiling)
			all.ForcedPlusOneTenths += int64(max(11, actual))
			floorless, err := racing.PriceTenths(p, spec.PriceCoefficient(price.Kind), 10, cap.ceiling)
			if err != nil {
				return 0, err
			}
			all.NoPlusOneTenths += int64(min(actual, floorless))
		}
		cap.bins["all"] = all
	}
	return p, nil
}

// 1組だけの抽選と、同じ3頭の異なる3組を同時に持つ口座を同じ乱数で比較。
// 順列を一様抽出すれば、先頭2頭の順不同の組も一様。重複購入は生じない。
func widePairPlan(h [3]int, prices map[[2]int]linkedQuote) ([]linkedQuote, error) {
	selected := make([]linkedQuote, 0, 3)
	for _, pair := range [][2]int{{h[0], h[1]}, {h[0], h[2]}, {h[1], h[2]}} {
		slices.Sort(pair[:])
		quote, ok := prices[pair]
		if !ok {
			return nil, ErrFinanceInvariant
		}
		selected = append(selected, quote)
	}
	return selected, nil
}
