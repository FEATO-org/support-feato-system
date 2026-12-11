package racing

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
)

func standardOddsFixture(n int) OddsSnapshot {
	odds := OddsSnapshot{RaceID: "example", Version: OddsVersion}
	for i := range n {
		odds.Entries = append(odds.Entries, OddsEntry{HorseID: 100 - i*3, Rating: float64(i*i + 30), Probability: 1 / float64(n), Tenths: 20 + i})
	}
	return odds
}

func TestStandardRankIdentities(t *testing.T) {
	for n := 4; n <= 8; n++ {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			odds := standardOddsFixture(n)
			dist, err := NewRankDistribution(odds.Entries, 7.5)
			if err != nil {
				t.Fatal(err)
			}
			check := func(got, want float64) {
				t.Helper()
				if math.Abs(got-want) > rankTolerance {
					t.Fatalf("probability %g, want %g", got, want)
				}
			}
			for depth, outcomes := range [][]RankOutcome{dist.First, dist.Second, dist.Third} {
				var sum float64
				for _, outcome := range outcomes {
					sum += outcome.Probability
					if depth < 2 {
						next := [][]RankOutcome{dist.Second, dist.Third}[depth]
						var marginal float64
						for _, child := range next {
							if slices.Equal(outcome.Horses[:depth+1], child.Horses[:depth+1]) {
								marginal += child.Probability
							}
						}
						check(marginal, outcome.Probability)
					}
				}
				check(sum, 1)
			}
			ids, _ := odds.winPrices()
			for _, places := range []int{2, 3} {
				var placeTotal float64
				for _, id := range ids {
					p, err := dist.Probability(TicketPlace, []int{id}, places)
					if err != nil {
						t.Fatal(err)
					}
					placeTotal += p
				}
				check(placeTotal, float64(places))
			}
			pairs, _ := StandardSelections(TicketQuinella, ids)
			var quinellaTotal, exactaTotal float64
			for _, pair := range pairs {
				q, err := dist.Probability(TicketQuinella, pair, 0)
				if err != nil {
					t.Fatal(err)
				}
				a, _ := dist.Probability(TicketExacta, pair, 0)
				b, _ := dist.Probability(TicketExacta, []int{pair[1], pair[0]}, 0)
				check(q, a+b)
				quinellaTotal += q
				exactaTotal += a + b
			}
			check(quinellaTotal, 1)
			check(exactaTotal, 1)
			trios := map[[3]int]float64{}
			wide := map[[2]int]float64{}
			for _, outcome := range dist.Third {
				ids := outcome.Horses
				slices.Sort(ids[:])
				trios[ids] += outcome.Probability
				for _, pair := range [][2]int{{ids[0], ids[1]}, {ids[0], ids[2]}, {ids[1], ids[2]}} {
					wide[pair] += outcome.Probability
				}
			}
			var trioTotal, wideTotal float64
			for _, p := range trios {
				trioTotal += p
			}
			for _, p := range wide {
				wideTotal += p
			}
			check(trioTotal, 1)
			check(wideTotal, 3)
		})
	}
}

func TestStandardRankExtremeAndRounding(t *testing.T) {
	odds := standardOddsFixture(4)
	odds.Entries[0].Rating = 200
	dist, err := NewRankDistribution(odds.Entries, 1)
	if err != nil {
		t.Fatal(err)
	}
	if dist.First[3].Probability != 1 {
		t.Fatal("expected dominant leader")
	}
	var sum float64
	for _, outcome := range dist.Second {
		if outcome.Horses[0] == odds.Entries[0].HorseID {
			sum += outcome.Probability
		}
	}
	if math.Abs(sum-1) > rankTolerance {
		t.Fatalf("remaining weights lost: %g", sum)
	}
	for _, malformed := range []float64{math.Inf(1), math.NaN(), 10000} {
		odds.Entries[0].Rating = malformed
		if _, err := NewRankDistribution(odds.Entries, 1); err == nil {
			t.Fatalf("accepted unsupported rating %g", malformed)
		}
	}
	for _, tc := range []struct {
		p    float64
		min  int
		want int
	}{{1, 11, 11}, {1, 10, 10}, {0.25, 11, 36}, {0.251, 11, 35}, {0.000001, 11, 10000}} {
		price, err := PriceTenths(tc.p, 0.90, tc.min, 10000)
		if err != nil || price != tc.want {
			t.Errorf("p=%g priced at %d, %v, want %d", tc.p, price, err, tc.want)
		}
	}
}

func TestStandardSnapshot(t *testing.T) {
	for n := 4; n <= 8; n++ {
		odds := standardOddsFixture(n)
		ids, prices := odds.winPrices()
		if err := FreezeStandardOdds(&odds, StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true}); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(odds)
		if err != nil {
			t.Fatal(err)
		}
		var loaded OddsSnapshot
		if err := json.Unmarshal(raw, &loaded); err != nil {
			t.Fatal(err)
		}
		if err := loaded.ValidateStandardOdds(ids); err != nil {
			t.Fatal(err)
		}
		want := 2*n + 3*n*(n-1)/2
		if len(loaded.Standard.Prices) != want {
			t.Fatalf("%d starters produced %d prices, want %d", n, len(loaded.Standard.Prices), want)
		}
		_, key, _ := NormalizeStandardSelection(TicketWin, ids[:1])
		_, price, ok := loaded.StandardQuote(TicketWin, key)
		if !ok || price != prices[ids[0]] {
			t.Fatal("legacy win price changed")
		}
		rule := loaded.Standard.Rules[1]
		if !rule.Hit(ids[1:2], ids) || rule.Hit(ids[2:3], ids) != (n == 8) {
			t.Fatalf("wrong place rule for %d starters", n)
		}
		public, _ := json.Marshal(loaded.StandardPublic())
		for _, private := range []string{"Temperature", "Coefficient", "Rating", "Probability", "Integrity"} {
			if strings.Contains(string(public), private) {
				t.Fatalf("private pricing input in public snapshot: %s", private)
			}
		}
		for i := range loaded.Standard.Prices {
			price := &loaded.Standard.Prices[i]
			if price.Kind == TicketPlace {
				before := price.Tenths
				price.Tenths = 11
				if before == 11 {
					price.Tenths = 12
				}
				if err := loaded.ValidateStandardOdds(ids); err == nil {
					t.Fatal("tampered price accepted")
				}
				price.Tenths = before
				break
			}
		}
		loaded.Standard.Prices[0] = loaded.Standard.Prices[1]
		if err := loaded.ValidateStandardOdds(ids); err == nil {
			t.Fatal("duplicate price accepted")
		}
	}
}

func TestStandardSelectionAndSettlement(t *testing.T) {
	first, second, third := 30, 10, 20
	order := []int{first, second, third, 40}
	q, qKey, _ := NormalizeStandardSelection(TicketQuinella, []int{first, second})
	reverse, eKey, _ := NormalizeStandardSelection(TicketExacta, []int{second, first})
	if qKey != "10:30" || eKey != "10:30" || !(StandardRule{Kind: TicketQuinella}).Hit(q, order) ||
		(StandardRule{Kind: TicketExacta}).Hit(reverse, order) {
		t.Fatal("unordered and ordered two-horse selections were conflated")
	}
	for _, invalid := range [][]int{nil, {0, 1}, {1, 1}, {1, 2, 3}} {
		if _, _, err := NormalizeStandardSelection(TicketExacta, invalid); err == nil {
			t.Fatalf("accepted selection %v", invalid)
		}
	}
}

func BenchmarkStandardFreeze(b *testing.B) {
	for _, tc := range []struct {
		name  string
		sales StandardSales
	}{{"multi-win", StandardSales{MultiWin: true}}, {"all-markets", StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true}}} {
		b.Run(tc.name, func(b *testing.B) {
			base := standardOddsFixture(8)
			b.ReportAllocs()
			for b.Loop() {
				odds := base
				if err := FreezeStandardOdds(&odds, tc.sales); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkStandardOddsValidation(b *testing.B) {
	for _, tc := range []struct {
		name  string
		sales StandardSales
	}{{"legacy", StandardSales{}}, {"all-markets", StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true}}} {
		b.Run(tc.name, func(b *testing.B) {
			base := standardOddsFixture(8)
			if err := FreezeStandardOdds(&base, tc.sales); err != nil {
				b.Fatal(err)
			}
			raw, err := json.Marshal(base)
			if err != nil {
				b.Fatal(err)
			}
			ids, _ := base.winPrices()
			b.ReportAllocs()
			for b.Loop() {
				if err := base.ValidateStandardOdds(ids); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(raw)), "snapshot_B")
		})
	}
}
