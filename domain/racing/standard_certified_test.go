package racing

import (
	"encoding/json"
	"math"
	"reflect"
	"testing"
)

func TestCertifiedOddsEveryMarketAndFieldSize(t *testing.T) {
	for n := 4; n <= 8; n++ {
		for mask := 0; mask < 16; mask++ {
			odds := standardOddsFixture(n)
			original := append([]OddsEntry(nil), odds.Entries...)
			sales := StandardSales{MultiWin: mask&1 != 0, Place: mask&2 != 0, Quinella: mask&4 != 0, Exacta: mask&8 != 0}
			for _, model := range []string{"R1", "R2", "R3", "R4X1"} {
				profile, err := NewStandardProfile(model, "C")
				if err != nil {
					t.Fatal(err)
				}
				out := odds
				if err := FreezeCertifiedOdds(&out, sales, profile); err != nil {
					t.Fatalf("n=%d mask=%d model=%s: %v", n, mask, model, err)
				}
				ids, _ := out.winPrices()
				if out.PurchaseLimit() != 1000 || out.ValidateStandardOdds(ids) != nil {
					t.Fatal("invalid contract")
				}
				for i, e := range out.Entries {
					if e.Tenths > original[i].Tenths {
						t.Fatal("legacy win price increased")
					}
				}
				p := out.StandardPublic()
				body, _ := json.Marshal(p)
				for _, forbidden := range []string{"Outcomes", "Denominator", "Rating", "Probability", "ProfileDigest"} {
					if containsString(string(body), forbidden) {
						t.Fatalf("private data published: %s", body)
					}
				}
				_, _, found := out.StandardQuote(TicketPlace, "100")
				if found != (sales.Place && n >= 5) {
					t.Fatalf("place field condition n=%d found=%v", n, found)
				}
				var total int64
				for _, outcome := range out.Standard.Certificate.Outcomes {
					total += outcome.Weight
				}
				if total != out.Standard.Certificate.Denominator {
					t.Fatal("certificate mass")
				}
			}
		}
	}
}

func containsString(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestCertifiedTamperingAndVersionedCompatibility(t *testing.T) {
	original := standardOddsFixture(6)
	legacy := original
	if err := FreezeStandardOdds(&legacy, StandardSales{MultiWin: true, Place: true}); err != nil {
		t.Fatal(err)
	}
	legacyBytes, _ := json.Marshal(legacy)
	ids, _ := legacy.winPrices()
	if err := legacy.ValidateStandardOdds(ids); err != nil || legacy.PurchaseLimit() != 300 {
		t.Fatal(err)
	}
	var v2 OddsSnapshot
	if err := json.Unmarshal(legacyBytes, &v2); err != nil {
		t.Fatal(err)
	}
	if err := v2.ValidateStandardOdds(ids); err != nil {
		t.Fatalf("v2 hash changed: %v", err)
	}
	for _, mutate := range []func(*OddsSnapshot){
		func(s *OddsSnapshot) { s.Standard.Prices[0].Tenths++ },
		func(s *OddsSnapshot) { s.Standard.Certificate.Outcomes[0].Weight++ },
		func(s *OddsSnapshot) {
			s.Standard.Certificate.Outcomes[0].Horses = s.Standard.Certificate.Outcomes[1].Horses
		},
		func(s *OddsSnapshot) { s.Standard.Certificate.Outcomes = s.Standard.Certificate.Outcomes[1:] },
		func(s *OddsSnapshot) { s.Standard.Certificate.Denominator++ },
		func(s *OddsSnapshot) { s.Standard.ProfileDigest = "wrong" },
		func(s *OddsSnapshot) { s.Standard.Limit = 300 },
	} {
		var s OddsSnapshot
		s = original
		if err := FreezeCertifiedOdds(&s, StandardSales{MultiWin: true, Place: true, Exacta: true, Quinella: true}, StandardProfileR2C); err != nil {
			t.Fatal(err)
		}
		mutate(&s)
		// Recompute the storage checksum so that the integer validation,
		// rather than merely the checksum, must reject invalid contracts.
		s.Standard.Integrity, _ = s.standardDigest()
		if err := s.ValidateStandardOdds(ids); err == nil {
			t.Fatal("tampering accepted")
		}
	}
}

func TestCertifiedRankMarginals(t *testing.T) {
	odds := standardOddsFixture(8)
	d, err := NewDepthRankDistribution(odds.Entries, [3]float64{15, 7.5, 7.5})
	if err != nil {
		t.Fatal(err)
	}
	for _, first := range d.First {
		var sum float64
		for _, second := range d.Second {
			if second.Horses[0] == first.Horses[0] {
				sum += second.Probability
			}
		}
		if math.Abs(sum-first.Probability) > rankTolerance {
			t.Fatalf("marginal %g != %g", sum, first.Probability)
		}
	}
	for _, second := range d.Second {
		var sum float64
		for _, third := range d.Third {
			if third.Horses[0] == second.Horses[0] && third.Horses[1] == second.Horses[1] {
				sum += third.Probability
			}
		}
		if math.Abs(sum-second.Probability) > rankTolerance {
			t.Fatal("third marginal")
		}
	}
}

func TestCertifiedDeterminismAndFailureIsolation(t *testing.T) {
	a, b := standardOddsFixture(8), standardOddsFixture(8)
	sales := StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true}
	if err := FreezeCertifiedOdds(&a, sales, StandardProfileR2C); err != nil {
		t.Fatal(err)
	}
	if err := FreezeCertifiedOdds(&b, sales, StandardProfileR2C); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatal("non-deterministic certificate")
	}
	bad := standardOddsFixture(6)
	bad.Entries[0].Rating = math.Inf(1)
	raw, _ := json.Marshal(bad.Entries[1:])
	if err := FreezeCertifiedOdds(&bad, sales, StandardProfileR2C); err == nil {
		t.Fatal("invalid rating")
	}
	after, _ := json.Marshal(bad.Entries[1:])
	if string(raw) != string(after) || bad.Standard != nil {
		t.Fatal("partial mutation")
	}
}

func TestCertifiedMinimumReturnAndPlusOne(t *testing.T) {
	odds := standardOddsFixture(8)
	odds.Entries[0].Rating = 500
	if err := FreezeCertifiedOdds(&odds, StandardSales{Place: true, MultiWin: true}, StandardProfileR2C); err != nil {
		t.Fatal(err)
	}
	var foundRefund bool
	for _, price := range odds.Standard.Prices {
		if price.Kind == TicketPlace && price.Selection[0] == odds.Entries[0].HorseID {
			foundRefund = price.Tenths == 10
		}
	}
	if !foundRefund {
		t.Fatal("expected 1.0x place when 1.1x violates common Q")
	}
	rule := StandardRule{Kind: TicketPlace, Places: 3}
	if !rule.Hit([]int{odds.Entries[0].HorseID}, []int{odds.Entries[0].HorseID, 1, 2}) {
		t.Fatal("a minimum-return winning ticket must remain a win")
	}
	p, err := PriceTenths(1, 0.90, 11, 1000)
	if err != nil || p != 11 {
		t.Fatalf("plus one %d %v", p, err)
	}
}

func TestCertifiedProjectionWinAdjustment(t *testing.T) {
	odds := standardOddsFixture(4)
	// Four high legacy prices have insufficient reciprocal capacity. The
	// projection must reduce them until the exact integer capacities cover D.
	for i := range odds.Entries {
		odds.Entries[i].Tenths = 1000
	}
	original := append([]OddsEntry(nil), odds.Entries...)
	if err := FreezeCertifiedOdds(&odds, StandardSales{MultiWin: true}, StandardProfileR2C); err != nil {
		t.Fatal(err)
	}
	changed := 0
	for i, e := range odds.Entries {
		if e.Tenths > original[i].Tenths {
			t.Fatal("win price increased")
		}
		if e.Tenths < original[i].Tenths {
			changed++
		}
	}
	if changed == 0 {
		t.Fatal("required correction absent")
	}
	ids, _ := odds.winPrices()
	if err := odds.ValidateStandardOdds(ids); err != nil {
		t.Fatal(err)
	}
}

func TestCertifiedCommonFailureFallsBackToWin(t *testing.T) {
	odds := standardOddsFixture(8)
	odds.Entries[0].Rating = 100000
	sales := StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true}
	if err := FreezeCertifiedOdds(&odds, sales, StandardProfileR2C); err != nil {
		t.Fatalf("independent win-only proof failed: %v", err)
	}
	if len(odds.Standard.Rules) != 1 || odds.Standard.Rules[0].Kind != TicketWin ||
		len(odds.Standard.Unavailable) != 3 || odds.Standard.Limit != 1000 {
		t.Fatalf("unexpected fallback: %+v", odds.Standard.PublicStandardOdds)
	}
	ids, _ := odds.winPrices()
	if err := odds.ValidateStandardOdds(ids); err != nil {
		t.Fatalf("fallback certificate: %v", err)
	}
	for _, unavailable := range odds.Standard.Unavailable {
		if unavailable.Reason != "calculation" {
			t.Fatalf("fallback reason: %+v", unavailable)
		}
	}
}

func BenchmarkCertifiedFreeze(b *testing.B) {
	base := standardOddsFixture(8)
	sales := StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true}
	b.ReportAllocs()
	for b.Loop() {
		odds := base
		if err := FreezeCertifiedOdds(&odds, sales, StandardProfileR2C); err != nil {
			b.Fatal(err)
		}
	}
}

func TestR4DoesNotChangeFeasibleLegacyWinOrPreviousDigest(t *testing.T) {
	if got := StandardProfileDigest(StandardProfileR2C); got != "8d0df6f2bf62f78222a1a4df14d7a41da4b0bd5e62337630bd5553afec0dacbc" {
		t.Fatalf("R2/C contract identity changed: %s", got)
	}
	base := standardOddsFixture(8)
	for i := range base.Entries {
		base.Entries[i].Tenths = 20
	}
	for _, id := range []StandardProfile{"r4x1-b-v1", "r4x1-c-v1", "r4t1-c-v1"} {
		out := base
		sales := StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true}
		if err := FreezeCertifiedOdds(&out, sales, id); err != nil {
			t.Fatal(err)
		}
		for _, entry := range out.Entries {
			if entry.Tenths != 20 {
				t.Fatalf("%s modified feasible legacy win: %+v", id, entry)
			}
		}
		if (StandardRelease{Profile: id, Digest: StandardProfileDigest(id), State: StandardCandidate, Default: true}).CanLaunch() {
			t.Fatalf("candidate is launchable: %s", id)
		}
	}
}
