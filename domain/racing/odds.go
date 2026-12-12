package racing

import (
	"math"
	"math/big"
	"sort"
)

// OddsVersion identifies the rating, probability and fixed-price calculation.
const OddsVersion = "1"

// OddsSnapshot contains private rating and probability values. Persist it as
// part of the private race snapshot and use Public when publishing odds.
type OddsSnapshot struct {
	RaceID   string
	Version  string
	Entries  []OddsEntry
	Standard *StandardOdds `json:",omitempty"`
}

type OddsEntry struct {
	HorseID     int
	Rating      float64
	Probability float64
	Rank        string
	Tenths      int
}

type PublicOddsSnapshot struct {
	RaceID  string
	Entries []PublicOddsEntry
}

type PublicOddsEntry struct {
	HorseID int
	Rank    string
	Tenths  int
}

func (s OddsSnapshot) Public() PublicOddsSnapshot {
	out := PublicOddsSnapshot{RaceID: s.RaceID, Entries: make([]PublicOddsEntry, 0, len(s.Entries))}
	for _, entry := range s.Entries {
		out.Entries = append(out.Entries, PublicOddsEntry{HorseID: entry.HorseID, Rank: entry.Rank, Tenths: entry.Tenths})
	}
	return out
}

// CalculateOdds uses the locked race input. Race results and bets are not
// inputs. The returned snapshot must be saved before betting is opened.
func CalculateOdds(in EngineInput) (OddsSnapshot, error) {
	if err := validateEngineInput(in); err != nil {
		return OddsSnapshot{}, err
	}
	entries := append([]EngineEntry(nil), in.Entries...)
	sort.Slice(entries, func(i, j int) bool { return entries[i].Number < entries[j].Number })
	group := DistanceGroup(in.Race.Distance)
	weights := [4][5]int{{35, 10, 30, 10, 15}, {30, 15, 25, 15, 15}, {25, 25, 20, 15, 15}, {15, 40, 15, 15, 15}}
	ratings := make([]int64, len(entries))
	var maximum int64
	for i, entry := range entries {
		h := entry.Horse
		base := 0
		for j, ability := range h.Abilities {
			base += ability * weights[group][j]
		}
		// Condition factors are hundredths in the approved condition version.
		multiplier, _ := entry.Condition.Multiplier()
		factor := int(math.Round(multiplier * 100))
		style := h.Style[0]
		for _, value := range h.Style[1:] {
			if value > style {
				style = value
			}
		}
		direction := h.Right
		if in.Course.Direction == "left" {
			direction = h.Left
		}
		// A tied first style is chosen randomly by the engine, but all tied
		// styles have the same aptitude and thus contribute the same value.
		ratings[i] = int64(base*factor + 15000*h.Distance[group] + 8000*direction - 20000 + 6000*style + 10000*h.Turf - 25000)
		if i == 0 || ratings[i] > maximum {
			maximum = ratings[i]
		}
	}
	values := make([]float64, len(entries))
	sum := 0.0
	for i, rating := range ratings {
		values[i] = math.Exp(float64(rating-maximum) / 150000)
		sum += values[i]
	}
	out := OddsSnapshot{RaceID: in.RaceID, Version: OddsVersion, Entries: make([]OddsEntry, 0, len(entries))}
	for i, entry := range entries {
		probability := values[i] / sum
		rawTenths := 9 * sum / values[i]
		price := int(math.Floor(rawTenths))
		// Re-evaluate values near an integer with higher precision. Directly
		// flooring a binary float can turn an exact 3.6 into 3.5.
		if rawTenths >= 11 && rawTenths < 1001 && math.Abs(rawTenths-math.Round(rawTenths)) < 1e-9 {
			price = preciseOddsTenths(ratings, i)
		}
		if price < 11 {
			price = 11
		} else if price > 1000 {
			price = 1000
		}
		out.Entries = append(out.Entries, OddsEntry{HorseID: entry.Horse.ID, Rating: float64(ratings[i]) / 10000, Probability: probability, Rank: oddsRank(ratings[i]), Tenths: price})
	}
	return out, nil
}

func oddsRank(rating int64) string {
	switch {
	case rating >= 850000:
		return "S"
	case rating >= 750000:
		return "A"
	case rating >= 650000:
		return "B"
	case rating >= 550000:
		return "C"
	case rating >= 450000:
		return "D"
	case rating >= 350000:
		return "E"
	default:
		return "F"
	}
}

// preciseOddsTenths evaluates 9*sum(exp((Rj-Ri)/15)). Rating values
// are exact integers in units of 1/10000. Higher precision is only needed
// around a price boundary, where binary rounding could change the floor.
func preciseOddsTenths(ratings []int64, index int) int {
	const precision = 320
	newFloat := func() *big.Float { return new(big.Float).SetPrec(precision) }
	sum := newFloat()
	for _, rating := range ratings {
		difference := rating - ratings[index]
		negative := difference < 0
		if negative {
			difference = -difference
		}
		x := newFloat().Quo(newFloat().SetInt64(difference), newFloat().SetInt64(150000))
		term := newFloat().SetInt64(1)
		exp := newFloat().SetInt64(1)
		for n := int64(1); n <= 512; n++ {
			term.Mul(term, x)
			term.Quo(term, newFloat().SetInt64(n))
			exp.Add(exp, term)
			if term.Sign() == 0 || term.MantExp(nil) < -300 {
				break
			}
		}
		if negative {
			exp.Quo(newFloat().SetInt64(1), exp)
		}
		sum.Add(sum, exp)
	}
	sum.Mul(sum, newFloat().SetInt64(9))
	value, _ := sum.Int64()
	return int(value)
}
