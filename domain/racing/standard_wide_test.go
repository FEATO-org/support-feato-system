package racing

import (
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"testing"
)

func TestWideProbabilityAndPayoutSets(t *testing.T) {
	for n := 4; n <= 8; n++ {
		base := standardOddsFixture(n)
		ids, _ := base.winPrices()
		pairs, err := StandardSelections(TicketWide, ids)
		if err != nil || len(pairs) != n*(n-1)/2 {
			t.Fatalf("%d頭: %v %v", n, pairs, err)
		}
		spec, _ := StandardProfileSpecification("r4x1-b-w4c250-v1")
		d, err := NewDepthRankDistribution(base.Entries, spec.Temperatures)
		if err != nil {
			t.Fatal(err)
		}
		// 部分集合の和は本体の判定とは独立に全6順列から作る。
		sets := map[[3]int]float64{}
		for _, event := range d.Third {
			h := event.Horses
			slices.Sort(h[:])
			sets[h] += event.Probability
		}
		sum := 0.0
		rule := StandardRule{Kind: TicketWide, Places: 3}
		for _, pair := range pairs {
			ordered, key, err := NormalizeStandardSelection(TicketWide, []int{pair[1], pair[0]})
			_, other, _ := NormalizeStandardSelection(TicketWide, pair)
			if err != nil || !slices.Equal(ordered, pair) || key != other || pair[0] >= pair[1] {
				t.Fatal("逆順の正規化", pair)
			}
			p, err := d.Probability(TicketWide, pair, 3)
			if err != nil {
				t.Fatal(err)
			}
			q, err := d.Probability(TicketQuinella, pair, 0)
			if err != nil || q > p+rankTolerance {
				t.Fatalf("馬連との包含 %v, %g/%g", pair, p, q)
			}
			var subset float64
			for h, mass := range sets {
				if slices.Contains(h[:], pair[0]) && slices.Contains(h[:], pair[1]) {
					subset += mass
				}
			}
			if math.Abs(subset-p) > rankTolerance {
				t.Fatalf("3頭集合和 %.16g / %.16g", subset, p)
			}
			sum += p
		}
		if math.Abs(sum-3) > rankTolerance {
			t.Fatalf("%d頭の確率和 %g", n, sum)
		}
		for _, event := range d.Third {
			h := event.Horses
			won := 0
			for _, pair := range pairs {
				if rule.Hit(pair, h[:]) {
					won++
				}
			}
			if won != 3 || !rule.Hit([]int{h[0], h[1]}, h[:]) || !rule.Hit([]int{h[2], h[0]}, h[:]) || !rule.Hit([]int{h[1], h[2]}, h[:]) {
				t.Fatalf("上位3頭の3組 %v: %d", h, won)
			}
		}
		if rule.Hit(ids[:2], ids[:2]) || rule.Hit([]int{ids[0], ids[3]}, ids) || rule.Hit([]int{ids[0], ids[0]}, ids) {
			t.Fatal("着順不足・4着・重複")
		}
		for _, places := range []int{0, 1, 2, 4} {
			if _, err := d.Probability(TicketWide, pairs[0], places); err == nil {
				t.Fatal("着順条件が固定されていない")
			}
		}
		for _, bad := range [][]int{nil, {1}, {1, 2, 3}, {ids[0], ids[0]}, {ids[0], 999}, {0, ids[1]}} {
			if _, err := d.Probability(TicketWide, bad, 3); err == nil {
				t.Fatal("不正選択", bad)
			}
		}
	}
}

func TestWideCertifiedContracts(t *testing.T) {
	sales := StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true, Wide: true}
	control := sales
	control.Wide = false
	for _, r := range StandardReleaseManifest() {
		if r.CanSell(TicketWide) || r.Wide {
			t.Fatal("未承認のワイドを発売")
		}
	}
	invalid := standardOddsFixture(8)
	if FreezeStandardOdds(&invalid, sales) == nil || FreezeCertifiedOdds(&invalid, sales, "r4x1-b-v1") == nil || FreezeCertifiedOdds(&invalid, sales, "r4x1-b-t1000-v1") == nil || invalid.Standard != nil {
		t.Fatal("既存の発売表に混入")
	}
	if StandardProfileDigest("r4x1-b-v1") != "23cde9d5f1440299507269873999fae31b8f4d2038f12520f58cb9c2fd00df13" || StandardProfileDigest("r4x1-b-w4c500-v1") != "" {
		t.Fatal("承認済みdigestまたは未知版")
	}
	for n := 4; n <= 8; n++ {
		base := standardOddsFixture(n)
		ids, _ := base.winPrices()
		old := base
		if err := FreezeCertifiedOdds(&old, control, "r4x1-b-v1"); err != nil {
			t.Fatal(err)
		}
		prefix := len(old.Standard.Prices)
		for _, profile := range []StandardProfile{"r4x1-b-w4c100-v1", "r4x1-b-w4c250-v1", "r4x1-b-w5c100-v1", "r4x1-b-w5c250-v1"} {
			spec, err := StandardProfileSpecification(profile)
			if err != nil {
				t.Fatal(err)
			}
			next := base
			if err := FreezeCertifiedOdds(&next, sales, profile); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(old.Standard.Prices, next.Standard.Prices[:prefix]) || !reflect.DeepEqual(old.Standard.Certificate, next.Standard.Certificate) {
				t.Fatal("4券種またはQの変更")
			}
			again := base
			if err := FreezeCertifiedOdds(&again, sales, profile); err != nil || !reflect.DeepEqual(next, again) {
				t.Fatal("決定性", err)
			}
			raw, _ := json.Marshal(next)
			var saved OddsSnapshot
			if json.Unmarshal(raw, &saved) != nil || saved.ValidateStandardOdds(ids) != nil {
				t.Fatal("凍結表の再読込")
			}
			place, _, placeOK := next.StandardQuote(TicketPlace, "100")
			if placeOK != (n >= 5) || n >= 5 && n < 8 && place.Places != 2 || n == 8 && place.Places != 3 {
				t.Fatal("複勝と混同")
			}
			prices := next.Standard.Prices[prefix:]
			if n < spec.WideMinimumField {
				if len(prices) != 0 || !slices.Contains(next.Standard.Unavailable, StandardUnavailable{TicketWide, "field-size"}) {
					t.Fatal("4頭の発売外比較")
				}
				continue
			}
			if len(prices) != n*(n-1)/2 {
				t.Fatal("組数", len(prices))
			}
			d, _ := NewDepthRankDistribution(base.Entries, spec.Temperatures)
			for _, price := range prices {
				r, odds, ok := next.StandardQuote(TicketWide, price.Key)
				p, err := d.Probability(TicketWide, price.Selection, 3)
				if err != nil {
					t.Fatal(err)
				}
				want, _ := PriceTenths(p, .90, 11, spec.WideCeiling)
				if w := next.Standard.Certificate.hitWeight(r, price.Selection); w > 0 {
					want = min(want, int(10*certificateDenominator/w))
				}
				if !ok || r.Places != 3 || r.ModelVersion != string(profile) || r.Version != CertifiedRuleVersion || odds != want || r.MaxTenths != spec.WideCeiling {
					t.Fatalf("凍結価格 %v: %d/%d", r, odds, want)
				}
			}
			// 価格表のハッシュも作り直し、ルールと共通Qの独立した検証を通す。
			for _, change := range []func(*StandardOdds){
				func(s *StandardOdds) { s.Rules[len(s.Rules)-1].Places = 2 },
				func(s *StandardOdds) { s.Rules[len(s.Rules)-1].Version = "unknown" },
				func(s *StandardOdds) { s.Rules[len(s.Rules)-1].ModelVersion = "unknown" },
				func(s *StandardOdds) { s.Prices[prefix].Tenths = spec.WideCeiling + 1 },
				func(s *StandardOdds) { s.Prices[prefix].Selection[0] = 999 },
				func(s *StandardOdds) { s.Prices = s.Prices[:len(s.Prices)-1] },
				func(s *StandardOdds) { s.Profile = "r4x1-b-v1"; s.ProfileDigest = StandardProfileDigest(s.Profile) },
			} {
				var broken OddsSnapshot
				if err := json.Unmarshal(raw, &broken); err != nil {
					t.Fatal(err)
				}
				change(broken.Standard)
				broken.Standard.Integrity, _ = broken.standardDigest()
				if broken.ValidateStandardOdds(ids) == nil {
					t.Fatal("破損した凍結表")
				}
			}
		}
	}
}

func TestWideFloorAndEqualFields(t *testing.T) {
	sales := StandardSales{Wide: true}
	for n, want := range map[int]int{4: 18, 6: 45, 8: 84} {
		o := standardOddsFixture(n)
		for i := range o.Entries {
			o.Entries[i].Rating = 50
			o.Entries[i].Tenths = 9 * n
		}
		if err := FreezeCertifiedOdds(&o, sales, "r4x1-b-w4c250-v1"); err != nil {
			t.Fatal(err)
		}
		for _, price := range o.Standard.Prices {
			if price.Kind == TicketWide && price.Tenths != want {
				t.Fatal("等能力の価格", n, price)
			}
		}
	}
	for _, profile := range []StandardProfile{"r4x1-b-w4c100-v1", "r4x1-b-w4c250-v1"} {
		o := standardOddsFixture(8)
		for i := range o.Entries {
			o.Entries[i].Rating = 10
			o.Entries[i].Tenths = 1000
		}
		for i := range 2 {
			o.Entries[i].Rating = 100
			o.Entries[i].Tenths = 18
		}
		if err := FreezeCertifiedOdds(&o, sales, profile); err != nil {
			t.Fatal(err)
		}
		r, low, ok := o.StandardQuote(TicketWide, "97:100")
		_, high, _ := o.StandardQuote(TicketWide, "79:82")
		if !ok || low != 10 || high != r.MaxTenths {
			t.Fatalf("極端な能力差 %d/%d", low, high)
		}
		for i := range o.Standard.Prices {
			if o.Standard.Prices[i].Kind == TicketWide && o.Standard.Prices[i].Key == "97:100" {
				o.Standard.Prices[i].Tenths = 11
			}
		}
		o.Standard.Integrity, _ = o.standardDigest()
		ids, _ := o.winPrices()
		if o.ValidateStandardOdds(ids) == nil {
			t.Fatal("共通Qが許さない1.1倍")
		}
	}
	bad := standardOddsFixture(6)
	bad.Entries[0].Rating = 1e5
	if err := FreezeCertifiedOdds(&bad, sales, "r4x1-b-w4c100-v1"); err != nil || len(bad.Standard.Rules) != 1 || !slices.Contains(bad.Standard.Unavailable, StandardUnavailable{TicketWide, "calculation"}) {
		t.Fatal("数値異常時の縮退", err)
	}
}
