package racing

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"testing"
)

// 馬ID順と馬番順が異なるfixtureで、順位分布の恒等式と精算判定を別々に検証する。
func TestTrioSixOrdersAndWideProjection(t *testing.T) {
	spec, err := StandardProfileSpecification("r4x1-b-u1000-v1")
	if err != nil {
		t.Fatal(err)
	}
	for n := 4; n <= 8; n++ {
		base := standardOddsFixture(n)
		ids, _ := base.winPrices()
		sets, err := StandardSelections(TicketTrio, ids)
		if err != nil || len(sets) != n*(n-1)*(n-2)/6 {
			t.Fatalf("%d頭 %d組: %v", n, len(sets), err)
		}
		d, err := NewDepthRankDistribution(base.Entries, spec.Temperatures)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.trioProbabilities(sets[:len(sets)-1]); err == nil {
			t.Fatal("確率和不足を許容")
		}
		if _, err := d.trioProbabilities(append(slices.Clone(sets), sets[0])); err == nil {
			t.Fatal("確率和超過を許容")
		}
		rule := StandardRule{Kind: TicketTrio}
		wide := map[[2]int]float64{}
		total := 0.0
		for _, set := range sets {
			a, b, c := set[0], set[1], set[2]
			p, err := d.Probability(TicketTrio, set, 0)
			if err != nil || a >= b || b >= c {
				t.Fatal("未正規化", set, err)
			}
			sum := 0.0
			for _, order := range [][]int{{a, b, c}, {a, c, b}, {b, a, c}, {b, c, a}, {c, a, b}, {c, b, a}} {
				normalized, key, err := NormalizeStandardSelection(TicketTrio, order)
				if err != nil || !slices.Equal(normalized, set) || key != fmt.Sprintf("%d:%d:%d", a, b, c) || !rule.Hit(order, set) || !rule.Hit(set, order) {
					t.Fatal("順序依存", set, order, key)
				}
				q, err := d.Probability(TicketTrifecta, order, 0)
				if err != nil || q <= 0 || q >= p {
					t.Fatal("三連単との包含", order, p, q)
				}
				sum += q
			}
			if math.Abs(p-sum) > rankTolerance {
				t.Fatal("6順列和不一致", p, sum)
			}
			wide[[2]int{a, b}] += p
			wide[[2]int{b, c}] += p
			wide[[2]int{a, c}] += p
			total += p
		}
		if math.Abs(1-total) > rankTolerance {
			t.Fatalf("%d頭の確率和 %g", n, total)
		}
		for pair, mass := range wide {
			p, err := d.Probability(TicketWide, pair[:], 3)
			if err != nil || math.Abs(p-mass) > rankTolerance {
				t.Fatalf("ワイド%vの部分集合和 %g / %g", pair, p, mass)
			}
		}
		for _, order := range d.Third {
			hits := 0
			for _, set := range sets {
				if rule.Hit(set, order.Horses[:]) {
					hits++
				}
			}
			if hits != 1 {
				t.Fatal("的中組数", order, hits)
			}
		}
		for _, bad := range [][]int{nil, ids[:2], ids[:4], {ids[0], ids[1], ids[1]}, {ids[0], ids[1], 999}, {0, ids[0], ids[1]}} {
			if _, err := d.Probability(TicketTrio, bad, 0); err == nil || rule.Hit(bad, ids) {
				t.Fatal("不正な買い目", bad)
			}
		}
		if rule.Hit(ids[:3], ids[:2]) || rule.Hit([]int{ids[0], ids[1], ids[3]}, ids) || rule.Hit(ids[:3], []int{ids[0], ids[1], ids[1]}) {
			t.Fatal("着順不足、4着以下または重複")
		}
		if _, err := d.Probability(TicketTrio, ids[:3], 3); err == nil {
			t.Fatal("可変の対象着順を許容")
		}
	}
}

func TestTrioFrozenMixedMarkets(t *testing.T) {
	sales := StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true, Trifecta: true, Wide: true, Trio: true}
	for _, release := range StandardReleaseManifest() {
		if release.Trio || release.CanSell(TicketTrio) {
			t.Fatal("採用前の発売")
		}
	}
	base := standardOddsFixture(8)
	only := StandardSales{Trio: true}
	if FreezeStandardOdds(&base, only) == nil || FreezeCertifiedOdds(&base, only, "r4x1-b-v1") == nil ||
		FreezeCertifiedOdds(&base, only, "r4x1-b-w4c250-v1") == nil || FreezeCertifiedOdds(&base, only, "r4x1-b-t1000-v1") == nil ||
		FreezeCertifiedOdds(&base, only, "r4x1-b-u750-v1") == nil || base.Standard != nil {
		t.Fatal("未定義の価格表または既存版への混入")
	}
	for n := 4; n <= 8; n++ {
		base = standardOddsFixture(n)
		ids, _ := base.winPrices()
		maximum := base
		if err := FreezeCertifiedOdds(&maximum, sales, "r4x1-b-u1000-v1"); err != nil {
			t.Fatal(err)
		}
		for _, ceiling := range []int{100, 250, 500, 1000} {
			profile := StandardProfile(fmt.Sprintf("r4x1-b-u%d-v1", ceiling))
			o := base
			if err := FreezeCertifiedOdds(&o, sales, profile); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(o.Standard.Certificate, maximum.Standard.Certificate) || !reflect.DeepEqual(o.Entries, base.Entries) {
				t.Fatal("Qまたは単勝価格が変化")
			}
			raw, _ := json.Marshal(o)
			var copy OddsSnapshot
			if json.Unmarshal(raw, &copy) != nil || copy.ValidateStandardOdds(ids) != nil || !reflect.DeepEqual(o, copy) {
				t.Fatal("凍結表の再読込")
			}
			spec, _ := StandardProfileSpecification(profile)
			d, _ := NewDepthRankDistribution(base.Entries, spec.Temperatures)
			count := 0
			for i, price := range o.Standard.Prices {
				want := maximum.Standard.Prices[i]
				if price.Kind == TicketTrio {
					count++
					want.Tenths = min(want.Tenths, ceiling*10)
					r, odds, ok := o.StandardQuote(TicketTrio, price.Key)
					p, err := d.Probability(TicketTrio, price.Selection, 0)
					if !ok || err != nil || r.ModelVersion != string(profile) || r.Version != CertifiedRuleVersion || r.MaxTenths != ceiling*10 || r.Places != 0 {
						t.Fatal("価格版・ルール", r)
					}
					manual, err := PriceTenths(p, .9, 11, ceiling*10)
					if weight := o.Standard.Certificate.hitWeight(r, price.Selection); weight > 0 {
						manual = min(manual, int(10*certificateDenominator/weight))
					}
					if err != nil || odds != manual {
						t.Fatal("固定倍率", odds, manual)
					}
				}
				if !reflect.DeepEqual(price, want) {
					t.Fatal("上限だけを変えた対照との差", price, want)
				}
			}
			if count != n*(n-1)*(n-2)/6 || n == 8 && len(o.Standard.Prices) != 520 {
				t.Fatal("同居時の組数", count)
			}
			if n != 8 || ceiling != 1000 {
				continue
			}
			// 保存ハッシュが一致しても壊れた契約・非正規のキー・未知版は拒否する。
			last := len(o.Standard.Prices) - 1
			for _, alter := range []func(*StandardOdds){
				func(s *StandardOdds) { s.Rules[len(s.Rules)-1].Version = "unknown" },
				func(s *StandardOdds) { s.Rules[len(s.Rules)-1].ModelVersion = "r4x1-b-u100-v1" },
				func(s *StandardOdds) { s.Rules[len(s.Rules)-1].Places = 3 },
				func(s *StandardOdds) { s.Prices[last].Tenths = 10001 },
				func(s *StandardOdds) { s.Prices[last].Selection[1] = 999 },
				func(s *StandardOdds) { slices.Reverse(s.Prices[last].Selection) },
				func(s *StandardOdds) { s.Prices[last] = s.Prices[last-1] },
				func(s *StandardOdds) { s.Prices = s.Prices[:last] },
				func(s *StandardOdds) { s.Profile = "r4x1-b-v1"; s.ProfileDigest = StandardProfileDigest(s.Profile) },
			} {
				var broken OddsSnapshot
				if err := json.Unmarshal(raw, &broken); err != nil {
					t.Fatal(err)
				}
				alter(broken.Standard)
				broken.Standard.Integrity, _ = broken.standardDigest()
				if broken.ValidateStandardOdds(ids) == nil {
					t.Fatal("破損した凍結表")
				}
			}
		}
	}
}

func TestTrioEqualAndExtremePrices(t *testing.T) {
	for n, want := range map[int]int{4: 36, 6: 180, 8: 504} {
		o := standardOddsFixture(n)
		for i := range o.Entries {
			o.Entries[i].Rating, o.Entries[i].Tenths = 50, 9*n
		}
		if err := FreezeCertifiedOdds(&o, StandardSales{Trio: true}, "r4x1-b-u100-v1"); err != nil {
			t.Fatal(err)
		}
		for _, price := range o.Standard.Prices {
			if price.Kind == TicketTrio && price.Tenths != want {
				t.Fatal("等能力", n, price)
			}
		}
	}
	for _, cap := range []int{100, 250, 500, 1000} {
		o := standardOddsFixture(8)
		for i := range o.Entries {
			o.Entries[i].Rating, o.Entries[i].Tenths = 10, 1000
			if i < 3 {
				o.Entries[i].Rating, o.Entries[i].Tenths = 100, 27
			}
		}
		if err := FreezeCertifiedOdds(&o, StandardSales{Trio: true}, StandardProfile(fmt.Sprintf("r4x1-b-u%d-v1", cap))); err != nil {
			t.Fatal(err)
		}
		_, low, ok := o.StandardQuote(TicketTrio, "94:97:100")
		_, high, _ := o.StandardQuote(TicketTrio, "79:82:85")
		if !ok || low != 10 || high != 10*cap {
			t.Fatal("上下限", low, high, cap)
		}
		o.Standard.Prices[len(o.Standard.Prices)-1].Tenths = 11
		o.Standard.Integrity, _ = o.standardDigest()
		ids, _ := o.winPrices()
		if o.ValidateStandardOdds(ids) == nil {
			t.Fatal("Q違反の1.1倍")
		}
	}
	bad := standardOddsFixture(4)
	bad.Entries[0].Rating = 1e5
	if err := FreezeCertifiedOdds(&bad, StandardSales{Trio: true}, "r4x1-b-u100-v1"); err != nil || len(bad.Standard.Rules) != 1 || !slices.Contains(bad.Standard.Unavailable, StandardUnavailable{TicketTrio, "calculation"}) {
		t.Fatal("数値異常時の縮退", err)
	}
}

// #88終了時の8頭fixture。旧profileのdigest・全発売価格・共通Qを一括で固定する。
func TestTrioKeepsPriorDigests(t *testing.T) {
	for id, want := range map[StandardProfile]string{
		"r4x1-b-v1":        "64e8947e73cabd36f043b4c1611360ef5182683798f113c412503ac8f29c911d",
		"r4x1-b-w4c250-v1": "9a5bd46a6626fa30a5838c7db121ec8a834c6135befa451e75ac7c2f1e88edb0",
		"r4x1-b-t1000-v1":  "8578526f0138badd028c4eec7011a207abd950c249714a235bba58c20a1cc837",
		"r2-c-v1":          "bd5559df02588917825ee11c1f8011581cdf42e61455fc7fba77e637d9c6affc",
	} {
		o := standardOddsFixture(8)
		s := StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true, Wide: id == "r4x1-b-w4c250-v1", Trifecta: id == "r4x1-b-t1000-v1"}
		if err := FreezeCertifiedOdds(&o, s, id); err != nil || o.Standard.Integrity != want {
			t.Fatal(id, err)
		}
	}
}
