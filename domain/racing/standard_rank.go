package racing

import (
	"errors"
	"math"
	"math/bits"
	"sort"
)

var ErrStandardTicket = errors.New("invalid standard racing ticket contract")

type RankOutcome struct {
	Horses      [3]int
	Probability float64
}

type RankDistribution struct {
	First, Second, Third []RankOutcome
}

// NewRankDistribution conditions on each prefix. Rescaling at every depth
// avoids subtracting a dominant weight and preserves the relative weights of
// the remaining horses even when the leader has probability close to one.
func NewRankDistribution(entries []OddsEntry, temperature float64) (RankDistribution, error) {
	return NewDepthRankDistribution(entries, [3]float64{temperature, temperature, temperature})
}

// NewDepthRankDistribution calculates successive conditional choices with
// independent, explicitly ordered temperatures.
func NewDepthRankDistribution(entries []OddsEntry, temperatures [3]float64) (RankDistribution, error) {
	if len(entries) < 4 || len(entries) > 8 {
		return RankDistribution{}, ErrStandardTicket
	}
	for _, temperature := range temperatures {
		if !finite(temperature) || temperature <= 0 {
			return RankDistribution{}, ErrStandardTicket
		}
	}
	entries = append([]OddsEntry(nil), entries...)
	sort.Slice(entries, func(i, j int) bool { return entries[i].HorseID < entries[j].HorseID })
	for i, entry := range entries {
		if entry.HorseID <= 0 || !finite(entry.Rating) || i > 0 && entry.HorseID == entries[i-1].HorseID {
			return RankDistribution{}, ErrStandardTicket
		}
	}
	n := len(entries)
	out := RankDistribution{
		First: make([]RankOutcome, 0, n), Second: make([]RankOutcome, 0, n*(n-1)),
		Third: make([]RankOutcome, 0, n*(n-1)*(n-2)),
	}
	// Precompute for the masks used by the top-three tree. Every denominator
	// contains a weight of one, independent of the relative rating spread.
	var conditional [3][256][8]float64
	for mask := range 1 << n {
		if bits.OnesCount(uint(mask)) > 2 {
			continue
		}
		highest := math.Inf(-1)
		for i, e := range entries {
			if mask&(1<<i) == 0 {
				highest = max(highest, e.Rating)
			}
		}
		var sum float64
		depth := bits.OnesCount(uint(mask))
		for i, e := range entries {
			if mask&(1<<i) != 0 {
				continue
			}
			weight := math.Exp((e.Rating - highest) / temperatures[depth])
			// An unrepresentable positive probability is outside this model's
			// usable numeric range. Do not admit a zero weight or an infinite price.
			if weight == 0 {
				return RankDistribution{}, ErrStandardTicket
			}
			conditional[depth][mask][i] = weight
			sum += weight
		}
		for i := range entries {
			conditional[depth][mask][i] /= sum
		}
	}
	for a, first := range entries {
		p1 := conditional[0][0][a]
		out.First = append(out.First, RankOutcome{[3]int{first.HorseID}, p1})
		for b, second := range entries {
			if b == a {
				continue
			}
			p2 := p1 * conditional[1][1<<a][b]
			out.Second = append(out.Second, RankOutcome{[3]int{first.HorseID, second.HorseID}, p2})
			for c, third := range entries {
				if c == a || c == b {
					continue
				}
				p3 := p2 * conditional[2][1<<a|1<<b][c]
				if p3 == 0 {
					return RankDistribution{}, ErrStandardTicket
				}
				out.Third = append(out.Third, RankOutcome{[3]int{first.HorseID, second.HorseID, third.HorseID}, p3})
			}
		}
	}
	return out, nil
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func (d RankDistribution) Probability(kind StandardKind, selection []int, places int) (float64, error) {
	selected, _, err := NormalizeStandardSelection(kind, selection)
	if err != nil || kind == TicketPlace && places != 2 && places != 3 || (kind == TicketTrifecta || kind == TicketTrio) && places != 0 ||
		kind == TicketWide && places != 3 {
		return 0, ErrStandardTicket
	}
	outcomes := d.Second
	switch {
	case kind == TicketWin:
		outcomes = d.First
	case kind == TicketPlace && places == 3, kind == TicketTrifecta, kind == TicketWide, kind == TicketTrio:
		outcomes = d.Third
	}
	var sum float64
	rule := StandardRule{Kind: kind, Places: places}
	for _, outcome := range outcomes {
		if rule.Hit(selected, outcome.Horses[:]) {
			sum += outcome.Probability
		}
	}
	if sum <= 0 || sum > 1+rankTolerance {
		return 0, ErrStandardTicket
	}
	return min(sum, 1), nil
}

// 三連複は全上位3着を排反な集合に分割する。丸め・上下限の適用前に
// 全組で質量1を検査する。入力順を維持し、精算と同じHitの判定だけで集約する。
func (d RankDistribution) trioProbabilities(selections [][]int) ([]float64, error) {
	probabilities := make([]float64, len(selections))
	var sum float64
	for i, ids := range selections {
		p, err := d.Probability(TicketTrio, ids, 0)
		if err != nil {
			return nil, err
		}
		probabilities[i] = p
		sum += p
	}
	if !finite(sum) || math.Abs(sum-1) > rankTolerance {
		return nil, ErrStandardTicket
	}
	return probabilities, nil
}

const rankTolerance = 1e-12

// PriceTenths applies bounds to the floored gross multiplier in tenths. The
// relative error window corrects binary arithmetic at integer boundaries.
func PriceTenths(probability, coefficient float64, minimum, maximum int) (int, error) {
	if !finite(probability) || probability <= 0 || probability > 1 || !finite(coefficient) ||
		coefficient <= 0 || coefficient > 1 || minimum < 10 || maximum < minimum || maximum > 10000 {
		return 0, ErrStandardTicket
	}
	raw := coefficient * 10 / probability
	if raw >= float64(maximum) {
		return maximum, nil
	}
	nearest := math.Round(raw)
	if math.Abs(raw-nearest) <= rankTolerance*max(1, raw) {
		raw = nearest
	}
	return max(minimum, int(math.Floor(raw))), nil
}
