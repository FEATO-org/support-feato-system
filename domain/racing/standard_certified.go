package racing

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"sort"
	"strings"
)

const (
	CertifiedSnapshotVersion                 = "3"
	CertifiedRuleVersion                     = "2"
	CertifiedModelVersion                    = "rank-2"
	CertifiedWinModelVersion                 = "safe-win-1"
	StandardProfileR2C       StandardProfile = "r2-c-v1"
	certificateDenominator   int64           = 1_000_000_000_000
)

type StandardProfile string

type OriginalWinPrice struct {
	HorseID int
	Tenths  int
}

type StandardUnavailable struct {
	Kind   StandardKind
	Reason string
}

type CertifiedOutcome struct {
	Horses [3]int
	Weight int64
}

type StandardCertificate struct {
	Version     string
	Denominator int64
	Outcomes    []CertifiedOutcome
}

type StandardProfileSpec struct {
	ID                     StandardProfile
	Temperatures           [3]float64
	Ceilings               [3]int
	Coefficients           [3]float64
	SafetyVersion          string
	CertificateDenominator int64
	RuleVersion            string
	WinModelVersion        string
	WinCoefficient         float64
	PurchaseLimit          int64
	PlaceMinimumField      int
	RoundingVersion        string `json:",omitempty"`
	// 旧profileのJSONと承認digestはバイト単位で維持する。
	TrifectaCeiling     int     `json:",omitempty"`
	TrifectaCoefficient float64 `json:",omitempty"`
	WideCeiling         int     `json:",omitempty"`
	WideMinimumField    int     `json:",omitempty"`
	WideCoefficient     float64 `json:",omitempty"`
	TrioCeiling         int     `json:",omitempty"`
	TrioCoefficient     float64 `json:",omitempty"`
}

// NewStandardProfile returns a fixed, versioned comparison candidate.
func NewStandardProfile(model, caps string) (StandardProfile, error) {
	id := StandardProfile(strings.ToLower(model + "-" + caps + "-v1"))
	if _, err := StandardProfileSpecification(id); err != nil {
		return "", err
	}
	return id, nil
}

type r4Design struct {
	temperatures [3]float64
	coefficients [3]float64
	fromForecast bool
}

var r4Designs = map[string]r4Design{
	"r4t1": {[3]float64{5, 10, 10}, [3]float64{.90, .875, .85}, false},
	"r4t2": {[3]float64{5, 7.5, 10}, [3]float64{.90, .875, .85}, false},
	"r4t3": {[3]float64{7.5, 10, 12.5}, [3]float64{.90, .875, .85}, false},
	"r4t4": {[3]float64{7.5, 5, 7.5}, [3]float64{.90, .875, .85}, false},
	"r4t5": {[3]float64{10, 5, 7.5}, [3]float64{.90, .875, .85}, false},
	"r4t6": {[3]float64{10, 15, 20}, [3]float64{.90, .875, .85}, false},
	"r4m":  {[3]float64{7.5, 7.5, 7.5}, [3]float64{.925, .925, .90}, false},
	"r4h":  {[3]float64{7.5, 7.5, 7.5}, [3]float64{.925, .95, .95}, false},
	"r4hq": {[3]float64{7.5, 7.5, 7.5}, [3]float64{.925, .95, .95}, true},
	"r4y":  {[3]float64{5, 7.5, 10}, [3]float64{.925, .925, .90}, false},
	"r4yq": {[3]float64{5, 7.5, 10}, [3]float64{.925, .925, .90}, true},
	"r4z":  {[3]float64{7.5, 5, 7.5}, [3]float64{.925, .925, .90}, false},
	"r4zq": {[3]float64{7.5, 5, 7.5}, [3]float64{.925, .925, .90}, true},
	"r4lq": {[3]float64{7.5, 7.5, 7.5}, [3]float64{.925, .925, .90}, true},
	"r4x1": {[3]float64{8.5, 6.5, 7.5}, [3]float64{.925, .925, .90}, true},
	"r4x2": {[3]float64{8.5, 7, 7.5}, [3]float64{.925, .925, .90}, true},
	"r4x3": {[3]float64{9.5, 6.5, 7.5}, [3]float64{.90, .90, .875}, true},
	"r4x4": {[3]float64{8, 6.75, 7.5}, [3]float64{.925, .925, .90}, true},
}

func StandardProfileSpecification(profile StandardProfile) (StandardProfileSpec, error) {
	// 未採用の比較候補。試験運用中の4券種・共通Qには手を加えない。
	if ceiling := trioCeiling(profile); ceiling != 0 {
		// 上位3頭を共有する混在試験用。既存の三連単・ワイドの価格版自体は変更しない。
		spec, err := StandardProfileSpecification("r4x1-b-w4c250-v1")
		if err != nil {
			return StandardProfileSpec{}, err
		}
		spec.TrifectaCeiling, spec.TrifectaCoefficient = trifectaCeiling("r4x1-b-t1000-v1"), .90
		spec.ID, spec.TrioCeiling, spec.TrioCoefficient = profile, ceiling, .90
		return spec, nil
	}
	if ceiling, minimum := wideTerms(profile); ceiling != 0 {
		spec, err := StandardProfileSpecification("r4x1-b-v1")
		if err != nil {
			return StandardProfileSpec{}, err
		}
		spec.ID, spec.WideCeiling, spec.WideMinimumField, spec.WideCoefficient = profile, ceiling, minimum, .90
		return spec, nil
	}
	if ceiling := trifectaCeiling(profile); ceiling != 0 {
		spec, err := StandardProfileSpecification("r4x1-b-v1")
		if err != nil {
			return StandardProfileSpec{}, err
		}
		spec.ID, spec.TrifectaCeiling, spec.TrifectaCoefficient = profile, ceiling, 0.90
		return spec, nil
	}
	var spec StandardProfileSpec
	model, suffix, ok := strings.Cut(string(profile), "-")
	if !ok || len(suffix) != 4 || suffix[1:] != "-v1" {
		return spec, ErrStandardTicket
	}
	spec.ID = profile
	spec.Coefficients = [3]float64{0.90, 0.875, 0.85}
	spec.SafetyVersion, spec.CertificateDenominator = "q1-proportional-cap", certificateDenominator
	spec.RuleVersion, spec.WinModelVersion = CertifiedRuleVersion, CertifiedWinModelVersion
	spec.WinCoefficient, spec.PurchaseLimit, spec.PlaceMinimumField = 0.90, 1000, 5
	switch model {
	case "r1":
		spec.Temperatures = [3]float64{15, 15, 15}
	case "r2":
		spec.Temperatures = [3]float64{15, 7.5, 7.5}
	case "r3":
		spec.Temperatures = [3]float64{7.5, 7.5, 7.5}
	default:
		design, ok := r4Designs[model]
		if !ok || suffix[0] != 'b' && suffix[0] != 'c' {
			return spec, ErrStandardTicket
		}
		spec.Temperatures, spec.Coefficients = design.temperatures, design.coefficients
		spec.RoundingVersion = "tenths-floor-v1"
		if design.fromForecast {
			spec.SafetyVersion = "q2-forecast-proportional-cap"
		}
	}
	switch suffix[0] {
	case 'a':
		spec.Ceilings = [3]int{500, 1500, 2500}
	case 'b':
		spec.Ceilings = [3]int{1000, 2000, 4000}
	case 'c':
		spec.Ceilings = [3]int{1000, 2500, 5000}
	case 'd':
		spec.Ceilings = [3]int{1000, 5000, 10000}
	default:
		return spec, ErrStandardTicket
	}
	return spec, nil
}

// ワイドは上限ごと、4頭発売の有無ごとに価格版を分ける。採用レジストリには含めない。
func wideTerms(profile StandardProfile) (ceiling, minimumField int) {
	switch profile {
	case "r4x1-b-w4c100-v1":
		return 1000, 4
	case "r4x1-b-w4c250-v1":
		return 2500, 4
	case "r4x1-b-w5c100-v1":
		return 1000, 5
	case "r4x1-b-w5c250-v1":
		return 2500, 5
	}
	return 0, 0
}

func trifectaCeiling(profile StandardProfile) int {
	switch profile {
	case "r4x1-b-t100-v1":
		return 1000
	case "r4x1-b-t500-v1":
		return 5000
	case "r4x1-b-t1000-v1":
		return 10000
	}
	return 0
}

// 既知の三連複候補だけを受け付ける。IDの数値部から任意の上限を生成しない。
func trioCeiling(profile StandardProfile) int {
	switch profile {
	case "r4x1-b-u100-v1":
		return 1000
	case "r4x1-b-u250-v1":
		return 2500
	case "r4x1-b-u500-v1":
		return 5000
	case "r4x1-b-u1000-v1":
		return 10000
	}
	return 0
}

func (s StandardProfileSpec) PriceCoefficient(kind StandardKind) float64 {
	switch kind {
	case TicketWin:
		return s.WinCoefficient
	case TicketPlace:
		return s.Coefficients[0]
	case TicketQuinella:
		return s.Coefficients[1]
	case TicketExacta:
		return s.Coefficients[2]
	case TicketWide:
		return s.WideCoefficient
	case TicketTrifecta:
		return s.TrifectaCoefficient
	case TicketTrio:
		return s.TrioCoefficient
	default:
		return 0
	}
}

func StandardProfileDigest(profile StandardProfile) string {
	spec, err := StandardProfileSpecification(profile)
	if err != nil {
		return ""
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return ""
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

func (s OddsSnapshot) PurchaseLimit() int64 {
	if s.Version == CertifiedSnapshotVersion && s.Standard != nil {
		return s.Standard.Limit
	}
	return 300
}

// FreezeCertifiedOdds derives a private common outcome distribution, then
// bounds every integer fixed price by the common distribution. The resulting
// certificate is checked against the saved price table before publication.
func FreezeCertifiedOdds(snapshot *OddsSnapshot, sales StandardSales, profile StandardProfile) error {
	if snapshot == nil || snapshot.Version != OddsVersion || snapshot.Standard != nil {
		return ErrStandardTicket
	}
	spec, err := StandardProfileSpecification(profile)
	if err != nil {
		return err
	}
	if sales.Trifecta && spec.TrifectaCeiling == 0 || sales.Wide && spec.WideCeiling == 0 || sales.Trio && spec.TrioCeiling == 0 {
		return ErrStandardTicket
	}
	ids, _ := snapshot.winPrices()
	if err := snapshot.ValidateStandardOdds(ids); err != nil {
		return err
	}
	forecast, forecastErr := NewDepthRankDistribution(snapshot.Entries, spec.Temperatures)
	safety, err := forecast, forecastErr
	if spec.SafetyVersion != "q2-forecast-proportional-cap" {
		safety, err = NewDepthRankDistribution(snapshot.Entries, [3]float64{15, 7.5, 7.5})
	}
	if err != nil {
		// A common numeric failure may still permit a provable win-only
		// contract. Use independent equal conditional weights, then enforce
		// the original win-price caps during certificate construction.
		uniform := append([]OddsEntry(nil), snapshot.Entries...)
		for i := range uniform {
			uniform[i].Rating = 0
		}
		safety, err = NewDepthRankDistribution(uniform, [3]float64{15, 7.5, 7.5})
		if err != nil {
			return err
		}
		probability := make(map[int]float64, len(uniform))
		var total float64
		for _, entry := range uniform {
			probability[entry.HorseID] = entry.Probability
			total += entry.Probability
		}
		if !finite(total) || total <= 0 {
			return ErrStandardTicket
		}
		for i := range safety.First {
			safety.First[i].Probability = probability[safety.First[i].Horses[0]] / total
		}
		for i := range safety.Third {
			safety.Third[i].Probability = probability[safety.Third[i].Horses[0]] / total /
				float64((len(uniform)-1)*(len(uniform)-2))
		}
		forecastErr = ErrStandardTicket
	}
	// Work on a separate copy: failures must not mutate the original v1 odds.
	next := *snapshot
	next.Entries = append([]OddsEntry(nil), snapshot.Entries...)
	certificate, err := buildStandardCertificate(next.Entries, safety)
	if err != nil {
		return err
	}
	standard := &StandardOdds{PublicStandardOdds: PublicStandardOdds{Multi: sales.MultiWin, Limit: 1000},
		Profile: profile, ProfileDigest: StandardProfileDigest(profile), Certificate: certificate}
	for _, original := range snapshot.Entries {
		standard.OriginalWin = append(standard.OriginalWin, OriginalWinPrice{HorseID: original.HorseID, Tenths: original.Tenths})
	}
	standard.Rules = append(standard.Rules, StandardRule{Kind: TicketWin, Version: CertifiedRuleVersion, ModelVersion: CertifiedWinModelVersion, MinTenths: 10, MaxTenths: 1000})
	places := 2
	if len(ids) == 8 {
		places = 3
	}
	if forecastErr != nil {
		if sales.Place && len(ids) >= 5 {
			standard.Unavailable = append(standard.Unavailable, StandardUnavailable{TicketPlace, "calculation"})
			sales.Place = false
		}
		if sales.Quinella {
			standard.Unavailable = append(standard.Unavailable, StandardUnavailable{TicketQuinella, "calculation"})
			sales.Quinella = false
		}
		if sales.Exacta {
			standard.Unavailable = append(standard.Unavailable, StandardUnavailable{TicketExacta, "calculation"})
			sales.Exacta = false
		}
		if sales.Trifecta {
			standard.Unavailable = append(standard.Unavailable, StandardUnavailable{TicketTrifecta, "calculation"})
			sales.Trifecta = false
		}
	}
	if sales.Place && len(ids) >= 5 {
		standard.Rules = append(standard.Rules, StandardRule{Kind: TicketPlace, Version: CertifiedRuleVersion, ModelVersion: CertifiedModelVersion, Places: places, MinTenths: 10, MaxTenths: spec.Ceilings[0]})
	} else if len(ids) < 5 {
		standard.Unavailable = append(standard.Unavailable, StandardUnavailable{TicketPlace, "field-size"})
	}
	if sales.Quinella {
		standard.Rules = append(standard.Rules, StandardRule{Kind: TicketQuinella, Version: CertifiedRuleVersion, ModelVersion: CertifiedModelVersion, MinTenths: 10, MaxTenths: spec.Ceilings[1]})
	}
	if sales.Exacta {
		standard.Rules = append(standard.Rules, StandardRule{Kind: TicketExacta, Version: CertifiedRuleVersion, ModelVersion: CertifiedModelVersion, MinTenths: 10, MaxTenths: spec.Ceilings[2]})
	}
	if sales.Trifecta {
		// 確認token・発券記録でも上限違いを識別できるように価格版を凍結。
		standard.Rules = append(standard.Rules, StandardRule{Kind: TicketTrifecta, Version: CertifiedRuleVersion, ModelVersion: string(spec.ID), MinTenths: 10, MaxTenths: spec.TrifectaCeiling})
	}
	if sales.Wide {
		switch {
		case len(ids) < spec.WideMinimumField:
			standard.Unavailable = append(standard.Unavailable, StandardUnavailable{TicketWide, "field-size"})
		case forecastErr != nil:
			standard.Unavailable = append(standard.Unavailable, StandardUnavailable{TicketWide, "calculation"})
		default:
			standard.Rules = append(standard.Rules, StandardRule{Kind: TicketWide, Version: CertifiedRuleVersion, ModelVersion: string(spec.ID), Places: 3, MinTenths: 10, MaxTenths: spec.WideCeiling})
		}
	}
	if sales.Trio {
		if forecastErr != nil {
			standard.Unavailable = append(standard.Unavailable, StandardUnavailable{TicketTrio, "calculation"})
		} else {
			standard.Rules = append(standard.Rules, StandardRule{Kind: TicketTrio, Version: CertifiedRuleVersion, ModelVersion: string(spec.ID), MinTenths: 10, MaxTenths: spec.TrioCeiling})
		}
	}
	var availableRules []StandardRule
	for _, rule := range standard.Rules {
		selections, err := StandardSelections(rule.Kind, ids)
		if err != nil {
			return err
		}
		var kindPrices []StandardPrice
		var trio []float64
		if rule.Kind == TicketTrio {
			trio, err = forecast.trioProbabilities(selections)
			if err != nil {
				standard.Unavailable = append(standard.Unavailable, StandardUnavailable{rule.Kind, "calculation"})
				continue
			}
		}
		failed := false
		for i, selection := range selections {
			_, key, _ := NormalizeStandardSelection(rule.Kind, selection)
			var price int
			if rule.Kind == TicketWin {
				for _, e := range next.Entries {
					if e.HorseID == selection[0] {
						price = e.Tenths
					}
				}
			} else {
				var p float64
				if rule.Kind == TicketTrio {
					p = trio[i]
				} else {
					p, err = forecast.Probability(rule.Kind, selection, rule.Places)
					if err != nil {
						failed = true
						break
					}
				}
				price, err = PriceTenths(p, spec.PriceCoefficient(rule.Kind), 11, rule.MaxTenths)
				if err != nil {
					failed = true
					break
				}
			}
			hit := certificate.hitWeight(rule, selection)
			if hit > 0 {
				safe := int(10 * certificate.Denominator / hit)
				if safe < 11 {
					price = 10
				} else if price > safe {
					price = safe
				}
			}
			kindPrices = append(kindPrices, StandardPrice{Kind: rule.Kind, Selection: selection, Key: key, Tenths: price})
		}
		if failed {
			if rule.Kind == TicketWin {
				return ErrStandardTicket
			}
			standard.Unavailable = append(standard.Unavailable, StandardUnavailable{rule.Kind, "calculation"})
			continue
		}
		availableRules = append(availableRules, rule)
		standard.Prices = append(standard.Prices, kindPrices...)
	}
	standard.Rules = availableRules
	next.Version, next.Standard = CertifiedSnapshotVersion, standard
	standard.Integrity, err = next.standardDigest()
	if err != nil {
		return err
	}
	if err := next.ValidateStandardOdds(ids); err != nil {
		return err
	}
	*snapshot = next
	return nil
}

// buildStandardCertificate projects P(first) onto the win-price caps, using
// proportional redistribution of remaining mass, then apportions each first
// horse's integer mass over conditional ordered second and third places.
func buildStandardCertificate(entries []OddsEntry, d RankDistribution) (*StandardCertificate, error) {
	const D = certificateDenominator
	byID := make(map[int]int, len(entries))
	for i, e := range entries {
		byID[e.HorseID] = i
	}
	capacity := func() int64 {
		var sum int64
		for _, entry := range entries {
			sum += 10 * D / int64(entry.Tenths)
		}
		return sum
	}
	for capacity() < D {
		best, gain := -1, int64(-1)
		for i, e := range entries {
			if e.Tenths <= 10 {
				continue
			}
			delta := 10*D/int64(e.Tenths-1) - 10*D/int64(e.Tenths)
			if delta > gain || delta == gain && best >= 0 && e.HorseID < entries[best].HorseID {
				best, gain = i, delta
			}
		}
		if best < 0 {
			return nil, ErrStandardTicket
		}
		entries[best].Tenths--
	}
	caps := make([]int64, len(entries))
	proportions := make([]float64, len(entries))
	for _, outcome := range d.First {
		i, ok := byID[outcome.Horses[0]]
		if !ok || !finite(outcome.Probability) || outcome.Probability <= 0 {
			return nil, ErrStandardTicket
		}
		proportions[i] = outcome.Probability
	}
	for i, e := range entries {
		caps[i] = 10 * D / int64(e.Tenths)
	}
	mass := make([]int64, len(entries))
	remaining := D
	pool := make([]bool, len(entries))
	for i := range pool {
		pool[i] = true
	}
	for {
		if remaining == 0 {
			break
		}
		var total float64
		for i := range entries {
			if pool[i] {
				total += proportions[i]
			}
		}
		if total <= 0 {
			return nil, ErrStandardTicket
		}
		clipped := false
		for i := range entries {
			if pool[i] && float64(remaining)*proportions[i]/total > float64(caps[i]) {
				pool[i], mass[i], remaining = false, caps[i], remaining-caps[i]
				clipped = true
			}
		}
		if !clipped {
			for i := range entries {
				if pool[i] {
					mass[i] = int64(math.Floor(float64(remaining) * proportions[i] / total))
				}
			}
			break
		}
	}
	var allocated int64
	for _, n := range mass {
		allocated += n
	}
	for allocated < D {
		progress := false
		for i := range entries {
			if mass[i] < caps[i] && allocated < D {
				mass[i]++
				allocated++
				progress = true
			}
		}
		if !progress {
			return nil, ErrStandardTicket
		}
	}
	cert := &StandardCertificate{Version: "q1", Denominator: D, Outcomes: make([]CertifiedOutcome, len(d.Third))}
	type remainder struct {
		index      int
		fractional float64
	}
	groups := make([][]remainder, len(entries))
	used := make([]int64, len(entries))
	for i, outcome := range d.Third {
		first := byID[outcome.Horses[0]]
		raw := float64(mass[first]) * outcome.Probability / proportions[first]
		n := int64(math.Floor(raw))
		if n < 0 || n > mass[first] {
			return nil, ErrStandardTicket
		}
		cert.Outcomes[i] = CertifiedOutcome{Horses: outcome.Horses, Weight: n}
		used[first] += n
		groups[first] = append(groups[first], remainder{i, raw - float64(n)})
	}
	for first := range entries {
		rem := mass[first] - used[first]
		if rem < 0 || rem > int64(len(groups[first])) {
			return nil, ErrStandardTicket
		}
		sort.SliceStable(groups[first], func(i, j int) bool { return groups[first][i].fractional > groups[first][j].fractional })
		for i := int64(0); i < rem; i++ {
			cert.Outcomes[groups[first][i].index].Weight++
		}
	}
	return cert, nil
}

func (c *StandardCertificate) hitWeight(rule StandardRule, selection []int) int64 {
	var sum int64
	for _, outcome := range c.Outcomes {
		if rule.Hit(selection, outcome.Horses[:]) {
			sum += outcome.Weight
		}
	}
	return sum
}

// validateCertifiedOdds checks the exact rational certificate and every
// normalized selection, using the same Hit predicate as actual settlement.
func (s OddsSnapshot) validateCertifiedOdds(horseIDs []int) error {
	snap := s.Standard
	if snap == nil || snap.Limit != 1000 || snap.Certificate == nil ||
		snap.Temperature != 0 || snap.Coefficient != 0 {
		return ErrStandardTicket
	}
	spec, err := StandardProfileSpecification(snap.Profile)
	if err != nil || snap.ProfileDigest != StandardProfileDigest(snap.Profile) {
		return ErrStandardTicket
	}
	cert := snap.Certificate
	n := len(horseIDs)
	if n < 4 || n > 8 || cert.Version != "q1" || cert.Denominator != certificateDenominator ||
		len(cert.Outcomes) != n*(n-1)*(n-2) {
		return ErrStandardTicket
	}
	ids := make(map[int]bool, n)
	prices := make(map[int]int, n)
	for _, e := range s.Entries {
		if e.HorseID <= 0 || ids[e.HorseID] || e.Tenths < 10 || e.Tenths > 1000 ||
			!finite(e.Rating) || !finite(e.Probability) || e.Probability <= 0 || e.Probability > 1 {
			return ErrStandardTicket
		}
		ids[e.HorseID] = true
		prices[e.HorseID] = e.Tenths
	}
	for _, id := range horseIDs {
		if !ids[id] {
			return ErrStandardTicket
		}
		delete(ids, id)
	}
	if len(ids) != 0 {
		return ErrStandardTicket
	}
	originalWin := make(map[int]int, n)
	for _, original := range snap.OriginalWin {
		if prices[original.HorseID] == 0 || originalWin[original.HorseID] != 0 ||
			original.Tenths < 11 || original.Tenths > 1000 || prices[original.HorseID] > original.Tenths {
			return ErrStandardTicket
		}
		originalWin[original.HorseID] = original.Tenths
	}
	if len(originalWin) != n {
		return ErrStandardTicket
	}
	seen := make(map[[3]int]bool, len(cert.Outcomes))
	var total int64
	for _, outcome := range cert.Outcomes {
		h := outcome.Horses
		if seen[h] || prices[h[0]] == 0 || prices[h[1]] == 0 || prices[h[2]] == 0 ||
			h[0] == h[1] || h[0] == h[2] || h[1] == h[2] || outcome.Weight < 0 ||
			outcome.Weight > cert.Denominator-total {
			return ErrStandardTicket
		}
		total += outcome.Weight
		seen[h] = true
	}
	if total != cert.Denominator {
		return ErrStandardTicket
	}
	rules := make(map[StandardKind]StandardRule, len(snap.Rules))
	places := 2
	if n == 8 {
		places = 3
	}
	for _, rule := range snap.Rules {
		if _, exists := rules[rule.Kind]; exists {
			return ErrStandardTicket
		}
		expected := StandardRule{Kind: rule.Kind, Version: CertifiedRuleVersion, ModelVersion: CertifiedModelVersion, MinTenths: 10}
		switch rule.Kind {
		case TicketWin:
			expected.ModelVersion, expected.MaxTenths = CertifiedWinModelVersion, 1000
		case TicketPlace:
			if n < 5 {
				return ErrStandardTicket
			}
			expected.Places, expected.MaxTenths = places, spec.Ceilings[0]
		case TicketQuinella:
			expected.MaxTenths = spec.Ceilings[1]
		case TicketExacta:
			expected.MaxTenths = spec.Ceilings[2]
		case TicketWide:
			if spec.WideCeiling == 0 || n < spec.WideMinimumField {
				return ErrStandardTicket
			}
			expected.Places, expected.ModelVersion, expected.MaxTenths = 3, string(spec.ID), spec.WideCeiling
		case TicketTrifecta:
			if spec.TrifectaCeiling == 0 {
				return ErrStandardTicket
			}
			expected.ModelVersion, expected.MaxTenths = string(spec.ID), spec.TrifectaCeiling
		case TicketTrio:
			if spec.TrioCeiling == 0 {
				return ErrStandardTicket
			}
			expected.ModelVersion, expected.MaxTenths = string(spec.ID), spec.TrioCeiling
		default:
			return ErrStandardTicket
		}
		if rule != expected {
			return ErrStandardTicket
		}
		rules[rule.Kind] = rule
	}
	if _, ok := rules[TicketWin]; !ok {
		return ErrStandardTicket
	}
	unavailable := make(map[StandardKind]bool, len(snap.Unavailable))
	for _, item := range snap.Unavailable {
		if unavailable[item.Kind] || rules[item.Kind].Kind != "" {
			return ErrStandardTicket
		}
		switch item.Kind {
		case TicketPlace:
			if item.Reason != "calculation" && !(n < 5 && item.Reason == "field-size") {
				return ErrStandardTicket
			}
		case TicketWide:
			reason := "calculation"
			if n < spec.WideMinimumField {
				reason = "field-size"
			}
			if spec.WideCeiling == 0 || item.Reason != reason {
				return ErrStandardTicket
			}
		case TicketQuinella, TicketExacta, TicketTrifecta, TicketTrio:
			if item.Reason != "calculation" || item.Kind == TicketTrifecta && spec.TrifectaCeiling == 0 ||
				item.Kind == TicketTrio && spec.TrioCeiling == 0 {
				return ErrStandardTicket
			}
		default:
			return ErrStandardTicket
		}
		unavailable[item.Kind] = true
	}
	if n < 5 && !unavailable[TicketPlace] {
		return ErrStandardTicket
	}
	keys := make(map[StandardKind]map[string]bool, len(rules))
	expectedCount := 0
	for kind := range rules {
		keys[kind] = make(map[string]bool)
		selections, err := StandardSelections(kind, horseIDs)
		if err != nil {
			return err
		}
		expectedCount += len(selections)
	}
	if len(snap.Prices) != expectedCount {
		return ErrStandardTicket
	}
	for _, price := range snap.Prices {
		rule, ok := rules[price.Kind]
		normalized, key, err := NormalizeStandardSelection(price.Kind, price.Selection)
		if !ok || err != nil || key != price.Key || len(normalized) != len(price.Selection) ||
			keys[price.Kind][key] || !rule.Accepts(price.Tenths) {
			return ErrStandardTicket
		}
		for i, id := range normalized {
			if id != price.Selection[i] || prices[id] == 0 {
				return ErrStandardTicket
			}
		}
		if price.Kind == TicketWin && price.Tenths != prices[normalized[0]] {
			return ErrStandardTicket
		}
		hit := cert.hitWeight(rule, normalized)
		// Denominator and price are bounded above by 1e12 and 10000,
		// respectively, so both products fit into signed int64.
		if int64(price.Tenths)*hit > 10*cert.Denominator {
			return ErrStandardTicket
		}
		keys[price.Kind][key] = true
	}
	integrity, err := s.standardDigest()
	if err != nil || integrity != snap.Integrity {
		return ErrStandardTicket
	}
	return nil
}
