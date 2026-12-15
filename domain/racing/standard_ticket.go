package racing

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"sort"
	"strconv"
)

type StandardKind string

const (
	TicketWin      StandardKind = "win"
	TicketPlace    StandardKind = "place"
	TicketQuinella StandardKind = "quinella"
	TicketExacta   StandardKind = "exacta"
	TicketTrifecta StandardKind = "trifecta"
	TicketWide     StandardKind = "wide"
	TicketTrio     StandardKind = "trio"

	StandardSnapshotVersion = "2"
	StandardRuleVersion     = "1"
	StandardPLModelVersion  = "pl-1"
)

const (
	standardTemperature = 7.5
	standardCoefficient = 0.90
	placeCeiling        = 1000
	quinellaCeiling     = 2500
	exactaCeiling       = 5000
)

type StandardSales struct {
	MultiWin, Place, Quinella, Exacta bool
	Trifecta                          bool `json:",omitempty"`
	Wide                              bool `json:",omitempty"`
	Trio                              bool `json:",omitempty"`
	Profile                           StandardProfile
	ProfileDigest                     string
}

type StandardRule struct {
	Kind                  StandardKind
	Version, ModelVersion string
	Places                int
	MinTenths, MaxTenths  int
}

type StandardPrice struct {
	Kind      StandardKind
	Selection []int
	Key       string
	Tenths    int
}

type PublicStandardOdds struct {
	Multi       bool
	Rules       []StandardRule
	Prices      []StandardPrice
	Limit       int64                 `json:",omitempty"`
	Unavailable []StandardUnavailable `json:",omitempty"`
}

type StandardOdds struct {
	PublicStandardOdds
	Temperature   float64
	Coefficient   float64
	Integrity     string               `json:",omitempty"`
	Profile       StandardProfile      `json:",omitempty"`
	ProfileDigest string               `json:",omitempty"`
	Certificate   *StandardCertificate `json:",omitempty"`
	OriginalWin   []OriginalWinPrice   `json:",omitempty"`
}

func LegacyWinRule() StandardRule {
	return StandardRule{Kind: TicketWin, Version: StandardRuleVersion, ModelVersion: OddsVersion, MinTenths: 11, MaxTenths: 1000}
}

// SelectionSize は買い目とDiscordで必要な頭数の共通契約。未知の券種は発売できない。
func (kind StandardKind) SelectionSize() int {
	switch kind {
	case TicketWin, TicketPlace:
		return 1
	case TicketQuinella, TicketExacta, TicketWide:
		return 2
	case TicketTrifecta, TicketTrio:
		return 3
	}
	return 0
}

// Ordered は着順指定の連系券。馬番と内部IDの大小で正規化しない。
func (kind StandardKind) Ordered() bool {
	return kind == TicketExacta || kind == TicketTrifecta
}

func NormalizeStandardSelection(kind StandardKind, horseIDs []int) ([]int, string, error) {
	if len(horseIDs) == 0 || len(horseIDs) != kind.SelectionSize() {
		return nil, "", ErrStandardTicket
	}
	for i, id := range horseIDs {
		if id <= 0 || slices.Contains(horseIDs[:i], id) {
			return nil, "", ErrStandardTicket
		}
	}
	ids := slices.Clone(horseIDs)
	if len(ids) > 1 && !kind.Ordered() {
		slices.Sort(ids)
	}
	key := strconv.Itoa(ids[0])
	for _, id := range ids[1:] {
		key += ":" + strconv.Itoa(id)
	}
	return ids, key, nil
}

func StandardSelections(kind StandardKind, horseIDs []int) ([][]int, error) {
	if len(horseIDs) < 4 || len(horseIDs) > 8 {
		return nil, ErrStandardTicket
	}
	ids := slices.Clone(horseIDs)
	sort.Ints(ids)
	if ids[0] <= 0 || len(slices.Compact(slices.Clone(ids))) != len(ids) {
		return nil, ErrStandardTicket
	}
	size := kind.SelectionSize()
	if size == 0 {
		return nil, ErrStandardTicket
	}
	// 馬IDの辞書順で列挙する。順不同の券は次のIDを現在より大きくし、
	// 馬単・三連単だけは未選択の全頭を次の着順の候補にする。
	var prefix [3]int
	out := make([][]int, 0, len(ids))
	var walk func(int, int)
	walk = func(depth, start int) {
		if depth == size {
			out = append(out, slices.Clone(prefix[:size]))
			return
		}
		for i := start; i < len(ids); i++ {
			prefix[depth] = ids[i]
			if !kind.Ordered() {
				walk(depth+1, i+1)
			} else if !slices.Contains(prefix[:depth], ids[i]) {
				walk(depth+1, 0)
			}
		}
	}
	walk(0, 0)
	return out, nil
}

// Hit uses a previously validated selection and complete finish order (or the
// needed prefix of it when projecting probabilities).
func (r StandardRule) Hit(selection, finish []int) bool {
	switch r.Kind {
	case TicketWin:
		return finish[0] == selection[0]
	case TicketPlace:
		return slices.Contains(finish[:r.Places], selection[0])
	case TicketQuinella:
		return finish[0] == selection[0] && finish[1] == selection[1] ||
			finish[1] == selection[0] && finish[0] == selection[1]
	case TicketWide:
		// 複勝の対象着順とは独立。上位3頭から異なる2頭を選ぶ3組すべてが的中する。
		return r.Places == 3 && len(finish) >= 3 && len(selection) == 2 && selection[0] != selection[1] &&
			slices.Contains(finish[:3], selection[0]) && slices.Contains(finish[:3], selection[1])
	case TicketExacta:
		return finish[0] == selection[0] && finish[1] == selection[1]
	case TicketTrio:
		// 順不同でも重複馬は認めない。3着までの集合と完全一致するのは1組だけ。
		if len(selection) != 3 || len(finish) < 3 || r.Places != 0 {
			return false
		}
		a, b, c := selection[0], selection[1], selection[2]
		return a > 0 && b > 0 && c > 0 && a != b && a != c && b != c &&
			slices.Contains(finish[:3], a) && slices.Contains(finish[:3], b) && slices.Contains(finish[:3], c)
	case TicketTrifecta:
		return len(selection) == 3 && len(finish) >= 3 && slices.Equal(selection, finish[:3])
	}
	return false
}

func (r StandardRule) Accepts(tenths int) bool {
	return tenths >= r.MinTenths && tenths <= r.MaxTenths
}

// FreezeStandardOdds upgrades a freshly calculated v1 snapshot only when its
// sales contract changes. The new markets use the first evaluation profile,
// with explicit opt-in and independent release flags.
func FreezeStandardOdds(snapshot *OddsSnapshot, sales StandardSales) error {
	if sales.Trifecta || sales.Wide || sales.Trio {
		return ErrStandardTicket // 形式2に新規券種を混入させない。
	}
	if !sales.MultiWin && !sales.Place && !sales.Quinella && !sales.Exacta {
		return nil
	}
	standard := &StandardOdds{Temperature: standardTemperature, Coefficient: standardCoefficient}
	standard.Multi = sales.MultiWin
	standard.Rules = []StandardRule{LegacyWinRule()}
	places := 2
	if len(snapshot.Entries) == 8 {
		places = 3
	}
	if sales.Place {
		standard.Rules = append(standard.Rules, candidateRule(TicketPlace, places, placeCeiling))
	}
	if sales.Quinella {
		standard.Rules = append(standard.Rules, candidateRule(TicketQuinella, 0, quinellaCeiling))
	}
	if sales.Exacta {
		standard.Rules = append(standard.Rules, candidateRule(TicketExacta, 0, exactaCeiling))
	}
	ids, winPrices := snapshot.winPrices()
	var distribution RankDistribution
	if len(standard.Rules) > 1 {
		var err error
		distribution, err = NewRankDistribution(snapshot.Entries, standard.Temperature)
		if err != nil {
			return err
		}
	}
	for _, rule := range standard.Rules {
		selections, err := StandardSelections(rule.Kind, ids)
		if err != nil {
			return err
		}
		for _, selection := range selections {
			_, key, err := NormalizeStandardSelection(rule.Kind, selection)
			if err != nil {
				return err
			}
			price := winPrices[selection[0]]
			if rule.Kind != TicketWin {
				probability, err := distribution.Probability(rule.Kind, selection, rule.Places)
				if err != nil {
					return err
				}
				price, err = PriceTenths(probability, standard.Coefficient, rule.MinTenths, rule.MaxTenths)
				if err != nil {
					return err
				}
			}
			standard.Prices = append(standard.Prices, StandardPrice{Kind: rule.Kind, Selection: selection, Key: key, Tenths: price})
		}
	}
	next := *snapshot
	next.Version, next.Standard = StandardSnapshotVersion, standard
	integrity, err := next.standardDigest()
	if err != nil {
		return err
	}
	standard.Integrity = integrity
	if err := next.ValidateStandardOdds(ids); err != nil {
		return err
	}
	*snapshot = next
	return nil
}

func candidateRule(kind StandardKind, places, ceiling int) StandardRule {
	return StandardRule{Kind: kind, Version: StandardRuleVersion, ModelVersion: StandardPLModelVersion, Places: places, MinTenths: 11, MaxTenths: ceiling}
}

func (s OddsSnapshot) winPrices() ([]int, map[int]int) {
	ids := make([]int, 0, len(s.Entries))
	prices := make(map[int]int, len(s.Entries))
	for _, e := range s.Entries {
		ids = append(ids, e.HorseID)
		prices[e.HorseID] = e.Tenths
	}
	return ids, prices
}

func (s OddsSnapshot) ValidateStandardOdds(horseIDs []int) error {
	ids, winPrices := s.winPrices()
	if len(ids) < 4 || len(ids) > 8 || len(ids) != len(horseIDs) || len(ids) != len(winPrices) {
		return ErrStandardTicket
	}
	if s.Version == CertifiedSnapshotVersion {
		return s.validateCertifiedOdds(horseIDs)
	}
	for _, e := range s.Entries {
		if e.HorseID <= 0 || !LegacyWinRule().Accepts(e.Tenths) || !finite(e.Rating) ||
			!finite(e.Probability) || e.Probability <= 0 || e.Probability > 1 {
			return ErrStandardTicket
		}
	}
	seen := make(map[int]bool, len(horseIDs))
	for _, id := range horseIDs {
		if winPrices[id] == 0 || seen[id] {
			return ErrStandardTicket
		}
		seen[id] = true
	}
	switch {
	case s.Version == OddsVersion && s.Standard == nil:
		return nil
	case s.Version != StandardSnapshotVersion || s.Standard == nil:
		return ErrStandardTicket
	}
	snapshot := s.Standard
	if len(snapshot.Rules) == 0 || snapshot.Rules[0] != LegacyWinRule() ||
		!snapshot.Multi && len(snapshot.Rules) == 1 ||
		snapshot.Temperature != standardTemperature || snapshot.Coefficient != standardCoefficient ||
		snapshot.Limit != 0 || snapshot.Profile != "" || snapshot.ProfileDigest != "" ||
		snapshot.Certificate != nil || len(snapshot.OriginalWin) != 0 || len(snapshot.Unavailable) != 0 {
		return ErrStandardTicket
	}
	rules := make(map[StandardKind]StandardRule, len(snapshot.Rules))
	places := 2
	if len(ids) == 8 {
		places = 3
	}
	for _, rule := range snapshot.Rules {
		if _, exists := rules[rule.Kind]; exists {
			return ErrStandardTicket
		}
		switch rule.Kind {
		case TicketWin:
		case TicketPlace:
			if rule != candidateRule(TicketPlace, places, placeCeiling) {
				return ErrStandardTicket
			}
		case TicketQuinella:
			if rule != candidateRule(TicketQuinella, 0, quinellaCeiling) {
				return ErrStandardTicket
			}
		case TicketExacta:
			if rule != candidateRule(TicketExacta, 0, exactaCeiling) {
				return ErrStandardTicket
			}
		default:
			return ErrStandardTicket
		}
		rules[rule.Kind] = rule
	}
	keys := make(map[StandardKind]map[string]bool, len(rules))
	expected := 0
	for kind := range rules {
		keys[kind] = map[string]bool{}
		selections, err := StandardSelections(kind, ids)
		if err != nil {
			return err
		}
		expected += len(selections)
	}
	if len(snapshot.Prices) != expected {
		return ErrStandardTicket
	}
	for _, price := range snapshot.Prices {
		rule, ok := rules[price.Kind]
		ids, key, err := NormalizeStandardSelection(price.Kind, price.Selection)
		if !ok || err != nil || key != price.Key || !slices.Equal(ids, price.Selection) ||
			keys[price.Kind][key] || !rule.Accepts(price.Tenths) {
			return ErrStandardTicket
		}
		for _, id := range ids {
			if !seen[id] {
				return ErrStandardTicket
			}
		}
		if price.Kind == TicketWin && price.Tenths != winPrices[ids[0]] {
			return ErrStandardTicket
		}
		keys[price.Kind][key] = true
	}
	integrity, err := s.standardDigest()
	if err != nil || snapshot.Integrity != integrity {
		return ErrStandardTicket
	}
	return nil
}

// standardDigest binds the exact frozen prices and pricing inputs together.
// Reading validates the saved price without running the model again.
func (s OddsSnapshot) standardDigest() (string, error) {
	snapshot := *s.Standard
	snapshot.Integrity = ""
	s.Standard = &snapshot
	raw, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]), nil
}

// StandardQuote looks up a normalized key in a validated snapshot.
func (s OddsSnapshot) StandardQuote(kind StandardKind, key string) (StandardRule, int, bool) {
	if s.Standard == nil {
		if kind == TicketWin {
			for _, entry := range s.Entries {
				if strconv.Itoa(entry.HorseID) == key {
					return LegacyWinRule(), entry.Tenths, true
				}
			}
		}
		return StandardRule{}, 0, false
	}
	for _, price := range s.Standard.Prices {
		if price.Kind != kind || price.Key != key {
			continue
		}
		for _, rule := range s.Standard.Rules {
			if rule.Kind == kind {
				return rule, price.Tenths, true
			}
		}
	}
	return StandardRule{}, 0, false
}

func (s OddsSnapshot) StandardPublic() *PublicStandardOdds {
	if s.Standard == nil {
		return nil
	}
	out := s.Standard.PublicStandardOdds
	out.Rules, out.Prices = slices.Clone(out.Rules), slices.Clone(out.Prices)
	out.Unavailable = slices.Clone(out.Unavailable)
	for i := range out.Prices {
		out.Prices[i].Selection = slices.Clone(out.Prices[i].Selection)
	}
	return &out
}
