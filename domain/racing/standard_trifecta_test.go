package racing

import (
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"testing"
)

func TestTrifectaContracts(t *testing.T) {
	sales := StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true, Trifecta: true}
	invalid := standardOddsFixture(8)
	if FreezeStandardOdds(&invalid, sales) == nil || FreezeCertifiedOdds(&invalid, sales, "r4x1-b-v1") == nil || invalid.Standard != nil {
		t.Fatal("旧価格版で三連単を凍結した")
	}
	for _, release := range StandardReleaseManifest() {
		if release.CanSell(TicketTrifecta) || release.Trifecta {
			t.Fatal("未承認の三連単が発売対象")
		}
	}
	for _, ids := range [][]int{nil, {1, 2}, {1, 2, 3, 4}, {1, 2, 1}, {2, 1, 1}, {2, 2, 1}, {-1, 2, 3}, {1, 2, 0}} {
		if _, _, err := NormalizeStandardSelection(TicketTrifecta, ids); err == nil {
			t.Fatalf("不正な買い目 %v", ids)
		}
	}
	for _, ids := range [][]int{{1, 2, 3}, {1, 2, 3, 4, 5, 6, 7, 8, 9}, {1, 2, 3, 3}} {
		if _, err := StandardSelections(TicketTrifecta, ids); err == nil {
			t.Fatalf("不正な出走表 %v", ids)
		}
	}
	for n := 4; n <= 8; n++ {
		base := standardOddsFixture(n)
		ids, _ := base.winPrices()
		selections, err := StandardSelections(TicketTrifecta, ids)
		if err != nil || len(selections) != n*(n-1)*(n-2) {
			t.Fatalf("%d頭の順列: %v", n, err)
		}
		spec, _ := StandardProfileSpecification("r4x1-b-v1")
		dist, err := NewDepthRankDistribution(base.Entries, spec.Temperatures)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := dist.Probability(TicketTrifecta, []int{100, 97, 999}, 0); err == nil {
			t.Fatal("未出走馬の確率")
		}
		if _, err := dist.Probability(TicketTrifecta, selections[0], 2); err == nil {
			t.Fatal("三連単で着順範囲の指定を許可")
		}
		pairs := map[[2]int]float64{}
		trios := map[[3]int]float64{}
		wide := map[[2]int]float64{}
		var sum float64
		for i, selection := range selections {
			p, err := dist.Probability(TicketTrifecta, selection, 0)
			if err != nil || p <= 0 || p != dist.Third[i].Probability || [3]int(selection) != dist.Third[i].Horses {
				t.Fatalf("PLと発売順列が不一致: %v", selection)
			}
			sum += p
			pairs[[2]int(selection)] += p
			sorted := [3]int(selection)
			slices.Sort(sorted[:])
			trios[sorted] += p
			for _, k := range [][2]int{{sorted[0], sorted[1]}, {sorted[0], sorted[2]}, {sorted[1], sorted[2]}} {
				wide[k] += p
			}
		}
		near := func(got, want float64) {
			t.Helper()
			if math.Abs(got-want) > rankTolerance {
				t.Fatalf("丸め前の事象確率 %g != %g", got, want)
			}
		}
		near(sum, 1)
		for k, p := range pairs {
			a, err := dist.Probability(TicketExacta, k[:], 0)
			if err != nil {
				t.Fatal(err)
			}
			near(p, a)
			q, err := dist.Probability(TicketQuinella, k[:], 0)
			if err != nil {
				t.Fatal(err)
			}
			near(q, p+pairs[[2]int{k[1], k[0]}])
		}
		var wideSum float64
		for k, p := range wide {
			var subset float64
			for h, v := range trios {
				if slices.Contains(h[:], k[0]) && slices.Contains(h[:], k[1]) {
					subset += v
				}
			}
			near(p, subset)
			wideSum += p
		}
		near(wideSum, 3)
		if len(trios) != len(selections)/6 || len(wide) != n*(n-1)/2 {
			t.Fatal("部分集合の数")
		}

		old := base
		control := sales
		control.Trifecta = false
		if err := FreezeCertifiedOdds(&old, control, "r4x1-b-v1"); err != nil {
			t.Fatal(err)
		}
		var full []StandardPrice
		for _, id := range []StandardProfile{"r4x1-b-t1000-v1", "r4x1-b-t500-v1", "r4x1-b-t100-v1"} {
			frozen := base
			if err := FreezeCertifiedOdds(&frozen, sales, id); err != nil {
				t.Fatal(err)
			}
			prefix := len(old.Standard.Prices)
			if !reflect.DeepEqual(old.Standard.Prices, frozen.Standard.Prices[:prefix]) || !reflect.DeepEqual(old.Standard.Certificate, frozen.Standard.Certificate) {
				t.Fatal("既存4券種またはQが変化")
			}
			actual := frozen.Standard.Prices[prefix:]
			if full == nil {
				full = slices.Clone(actual)
			}
			if len(actual) != len(selections) {
				t.Fatal("価格表の欠落")
			}
			for i, price := range actual {
				rule, odds, ok := frozen.StandardQuote(TicketTrifecta, price.Key)
				p := dist.Third[i].Probability
				want, err := PriceTenths(p, .90, 11, trifectaCeiling(id))
				if err != nil {
					t.Fatal(err)
				}
				c := frozen.Standard.Certificate
				if w := c.Outcomes[i].Weight; w > 0 {
					want = min(want, int(10*c.Denominator/w))
				}
				if !ok || rule.ModelVersion != string(id) || odds != price.Tenths || odds != want || odds != min(full[i].Tenths, trifectaCeiling(id)) || !rule.Hit(price.Selection, selections[i]) || rule.Hit(price.Selection, price.Selection[:2]) {
					t.Fatalf("価格・上限・的中判定 %s %v %d/%d", id, price, odds, want)
				}
				h := price.Selection
				if rule.Hit([]int{h[1], h[0], h[2]}, h) || rule.Hit([]int{h[0], h[2], h[1]}, h) {
					t.Fatal("逆順で的中")
				}
			}
			raw, err := json.Marshal(frozen)
			if err != nil {
				t.Fatal(err)
			}
			var loaded OddsSnapshot
			if json.Unmarshal(raw, &loaded) != nil || loaded.ValidateStandardOdds(ids) != nil {
				t.Fatal("凍結後の再読込")
			}
			repeated := base
			if FreezeCertifiedOdds(&repeated, sales, id) != nil || !reflect.DeepEqual(frozen, repeated) {
				t.Fatal("再現不能な価格")
			}
			loaded.Standard.Profile = "r4x1-b-v1"
			loaded.Standard.ProfileDigest = StandardProfileDigest(loaded.Standard.Profile)
			loaded.Standard.Integrity, _ = loaded.standardDigest()
			if loaded.ValidateStandardOdds(ids) == nil {
				t.Fatal("旧版への三連単混入")
			}
			frozen.Standard.Prices[prefix].Tenths = trifectaCeiling(id) + 1
			frozen.Standard.Integrity, _ = frozen.standardDigest()
			if frozen.ValidateStandardOdds(ids) == nil {
				t.Fatal("CHECK上限超過")
			}
		}
	}
}

func TestTrifectaFallbackAndEqualWeights(t *testing.T) {
	sales := StandardSales{Trifecta: true}
	for _, n := range []int{4, 6, 8} {
		o := standardOddsFixture(n)
		for i := range o.Entries {
			o.Entries[i].Rating = 1
		}
		if err := FreezeCertifiedOdds(&o, sales, "r4x1-b-t1000-v1"); err != nil {
			t.Fatal(err)
		}
		for _, p := range o.Standard.Prices {
			if p.Kind == TicketTrifecta && p.Tenths != 9*n*(n-1)*(n-2) {
				t.Fatalf("等重みの切捨て: %+v", p)
			}
		}
	}
	bad := standardOddsFixture(6)
	bad.Entries[0].Rating = 100000
	if err := FreezeCertifiedOdds(&bad, sales, "r4x1-b-t500-v1"); err != nil || len(bad.Standard.Rules) != 1 || !slices.Contains(bad.Standard.Unavailable, StandardUnavailable{TicketTrifecta, "calculation"}) {
		t.Fatalf("数値異常時の単勝縮退: %v", err)
	}
}
