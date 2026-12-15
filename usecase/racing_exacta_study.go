package usecase

import (
	"io"
	"math"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// AnalyzeExacta は既存の試験運用400倍を対照に馬単の上限だけを変える。
// 追加候補はこの検証でのみ使い、発売設定や価格の承認対象にしない。
func AnalyzeExacta(in io.Reader) (LinkedStudy, error) {
	return analyzePair(in, racing.TicketExacta, []int{1000, 2500, 4000, 5000, 10000})
}

// 馬単は同じ2頭でも順序で別の確率を持つ。丸める前に、逆順との和を
// 馬連に、順序を固定したまま3着だけを動かした周辺確率を馬単に照合する。
func observeExacta(d racing.RankDistribution, spec racing.StandardProfileSpec, cert *racing.StandardCertificate, price racing.StandardPrice, q *linkedQuote, top [3]int, keys []string, caps []*linkedCap) (float64, error) {
	p, err := d.Probability(racing.TicketExacta, price.Selection, 0)
	if err != nil {
		return 0, err
	}
	a, b := price.Selection[0], price.Selection[1]
	reverse, err := d.Probability(racing.TicketExacta, []int{b, a}, 0)
	if err != nil {
		return 0, err
	}
	pair, err := d.Probability(racing.TicketQuinella, price.Selection, 0)
	if err != nil {
		return 0, err
	}
	var marginal float64
	for _, order := range d.Third {
		if order.Horses[0] == a && order.Horses[1] == b {
			marginal += order.Probability
		}
	}
	if math.Abs(p-marginal) > 1e-12 || math.Abs(p+reverse-pair) > 1e-12 {
		return 0, ErrFinanceInvariant
	}
	pop := "other"
	switch {
	case a == top[0] && b == top[1]:
		pop = "favorite12"
	case a == top[1] && b == top[0]:
		pop = "favorite21"
	}
	if p > reverse {
		keys = append(keys, "order/higher")
	} else if p < reverse {
		keys = append(keys, "order/lower")
	}
	return observePairPrice(p, spec, cert, price, q, append(keys, pop, linkedBand(p)), caps)
}
