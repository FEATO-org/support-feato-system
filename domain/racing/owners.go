package racing

import (
	"cmp"
	"errors"
	"math/rand"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// 表示名義と競走・通貨を分離する。馬の能力や調教師は抽選に入力しない。
const (
	OwnerSystem        = "system"
	OwnerNPC           = "npc"
	FRAOwnerID         = 1
	OwnerAlgorithm     = "npc-v1"
	MaxGeneratedOwners = 20
)

var (
	ErrOwnerInput      = errors.New("invalid owner operation")
	ErrOwnerName       = errors.New("invalid or duplicate owner identity")
	ErrOwnerLocked     = errors.New("horse is locked for racing")
	ErrOwnerCandidates = errors.New("owner name candidates exhausted")
	ErrOwnerIntegrity  = errors.New("owner record inconsistent")
)

type OwnerIdentity struct {
	Name, Crown, Placement string
}

type Owner struct {
	OwnerIdentity
	ID       int
	Kind     string
	Revision int64
}

type OwnedHorse struct {
	ID, OwnerID          int
	Name, LockedRace     string
	OwnershipID, SinceUS int64
}

type OwnerBook struct {
	Revision int64
	NextID   int
	Owners   []Owner
	Horses   []OwnedHorse
}

// Count=nil は全対象、0 は配分なし。生成時にだけ NewOnly を使える。
// Replacements のキーはプレビューの生成順（1始まり）。編集時は明示した
// 名前・冠名だけを上書きし、冠名の解除は ClearCrown で区別する。
type OwnerRequest struct {
	Action, Reason string
	ID             int
	Identity       OwnerIdentity
	ClearCrown     bool
	Horses         []int
	Generate       int
	NewOnly        bool
	Targets        []int
	Count          *int
	Seed           int64
	Replacements   map[int]OwnerIdentity
}

type OwnerMove struct {
	Horse      OwnedHorse
	To         int
	Match      bool
	Candidates int
}

type OwnerCount struct {
	Owner         Owner
	Before, After int
}

type OwnerPlan struct {
	Version             string
	Revision            int64
	NextID              int
	Before, Changes     []Owner
	Moves               []OwnerMove
	Excluded            []OwnedHorse
	Counts              []OwnerCount
	Eligible, Remaining int
	Suggestions         []OwnerIdentity
}

func NormalizeOwnerIdentity(raw OwnerIdentity) (OwnerIdentity, error) {
	// NFKC より先に制御文字を拒否し、名称そのものをメンション等にしない。
	normalized := func(v string, minimum, maximum int, spaces bool) (string, bool) {
		if !utf8.ValidString(v) || strings.IndexFunc(v, unicode.IsControl) >= 0 {
			return "", false
		}
		v = norm.NFKC.String(v)
		n := utf8.RuneCountInString(v)
		if n < minimum || n > maximum || strings.TrimSpace(v) != v || strings.Contains(v, "  ") {
			return "", false
		}
		hasLetter := false
		for _, ch := range v {
			if unicode.IsLetter(ch) && ch != '\u3164' && ch != '\u1160' && ch != '\u115f' {
				hasLetter = true
			} else if !unicode.IsDigit(ch) && !(spaces && (ch == ' ' || ch == '・' || ch == '-')) {
				return "", false
			}
		}
		return v, hasLetter
	}
	name, ok := normalized(raw.Name, 2, 24, true)
	if !ok {
		return OwnerIdentity{}, ErrOwnerName
	}
	raw.Name = name
	if raw.Crown == "" {
		if raw.Placement != "" {
			return OwnerIdentity{}, ErrOwnerName
		}
		return raw, nil
	}
	if raw.Placement == "" {
		raw.Placement = "prefix"
	}
	if raw.Placement != "prefix" && raw.Placement != "suffix" {
		return OwnerIdentity{}, ErrOwnerName
	}
	raw.Crown, ok = normalized(raw.Crown, 1, 9, false)
	if !ok {
		return OwnerIdentity{}, ErrOwnerName
	}
	return raw, nil
}

func (o OwnerIdentity) Matches(horse string) bool {
	if o.Crown == "" {
		return false
	}
	horse = norm.NFKC.String(horse)
	return o.Placement == "prefix" && strings.HasPrefix(horse, o.Crown) ||
		o.Placement == "suffix" && strings.HasSuffix(horse, o.Crown)
}

// 2頭以上が共有する語頭・語尾を候補にする。同じ頭数なら長い語幹が優先。
func crownSuggestions(horses []OwnedHorse) []OwnerIdentity {
	freq := map[OwnerIdentity]int{}
	for _, horse := range horses {
		runes := []rune(norm.NFKC.String(horse.Name))
		for n := 2; n <= 5 && n < len(runes); n++ {
			freq[OwnerIdentity{Crown: string(runes[:n]), Placement: "prefix"}]++
			freq[OwnerIdentity{Crown: string(runes[len(runes)-n:]), Placement: "suffix"}]++
		}
	}
	var choices []OwnerIdentity
	for key, n := range freq {
		if n > 1 {
			choices = append(choices, key)
		}
	}
	slices.SortFunc(choices, func(a, b OwnerIdentity) int {
		return cmp.Or(cmp.Compare(freq[b], freq[a]), cmp.Compare(utf8.RuneCountInString(b.Crown), utf8.RuneCountInString(a.Crown)), cmp.Compare(a.Placement, b.Placement), cmp.Compare(a.Crown, b.Crown))
	})
	var out []OwnerIdentity
	for _, c := range choices {
		if !slices.ContainsFunc(out, func(p OwnerIdentity) bool {
			return p.Placement == c.Placement && (c.Matches(p.Crown) || p.Matches(c.Crown))
		}) {
			out = append(out, c)
		}
	}
	return out
}

func ownerNamePool(seed int64) []string {
	var pool []string
	for _, top := range []string{"風原", "星野路", "朝凪", "空谷", "花岬", "雲井", "桜森", "冬月", "青波", "緑崎", "白砂", "水羽"} {
		for _, bottom := range []string{" 遥", " 紬", " 奏太", " 澪", "レーシング", "ホースクラブ", "興業", "牧場", "ファーム", "スタッド"} {
			pool = append(pool, top+bottom)
		}
	}
	// この乱数列と版は馬・番組・レースの乱数列から独立。
	rng := rand.New(rand.NewSource(seed))
	rng.Shuffle(len(pool), func(i, j int) { pool[i], pool[j] = pool[j], pool[i] })
	return pool
}

func PlanOwners(book OwnerBook, req OwnerRequest) (OwnerPlan, error) {
	var empty OwnerPlan
	if strings.TrimSpace(req.Reason) == "" || !utf8.ValidString(req.Reason) || utf8.RuneCountInString(req.Reason) > 100 ||
		strings.IndexFunc(req.Reason, func(r rune) bool {
			return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '@' || r == '<' || r == '>'
		}) >= 0 {
		return empty, ErrOwnerInput
	}
	plan := OwnerPlan{Version: OwnerAlgorithm, Revision: book.Revision, NextID: book.NextID}
	owners := map[int]Owner{}
	names := map[string]int{"fra": FRAOwnerID}
	before, after := map[int]int{}, map[int]int{}
	byHorse := map[int]OwnedHorse{}
	for _, o := range book.Owners {
		owners[o.ID] = o
		names[strings.ToLower(o.Name)] = o.ID
	}
	for _, h := range book.Horses {
		byHorse[h.ID] = h
		before[h.OwnerID]++
		after[h.OwnerID]++
	}
	if owners[FRAOwnerID].Kind != OwnerSystem || book.NextID <= FRAOwnerID || len(book.Horses) == 0 {
		return empty, ErrOwnerIntegrity
	}
	save := func(o Owner) error {
		id, err := NormalizeOwnerIdentity(o.OwnerIdentity)
		if err != nil {
			return err
		}
		o.OwnerIdentity = id
		key := strings.ToLower(o.Name)
		if saved := names[key]; saved != 0 && saved != o.ID {
			return ErrOwnerName
		}
		if o.ID == plan.NextID {
			if o.ID > 10000 {
				return ErrOwnerCandidates
			}
			plan.NextID++
		}
		names[key], owners[o.ID] = o.ID, o
		plan.Changes = append(plan.Changes, o)
		return nil
	}
	add := func(identity OwnerIdentity) error {
		return save(Owner{ID: plan.NextID, Kind: OwnerNPC, Revision: 1, OwnerIdentity: identity})
	}
	generate := req.Action == "generate" || req.Action == "generate-allocate"
	allocate := req.Action == "allocate" || req.Action == "generate-allocate"
	if !generate && (req.Generate != 0 || len(req.Replacements) > 0 || req.NewOnly || req.Seed != 0) ||
		!allocate && (len(req.Targets) > 0 || req.Count != nil || req.NewOnly) ||
		req.NewOnly && len(req.Targets) > 0 ||
		req.Action != "register" && req.Action != "edit" && req.Identity != (OwnerIdentity{}) ||
		req.Action != "edit" && req.ClearCrown ||
		req.Action != "edit" && req.Action != "assign" && req.ID != 0 ||
		req.Action != "assign" && req.Action != "register" && len(req.Horses) > 0 {
		return empty, ErrOwnerInput
	}
	switch req.Action {
	case "register":
		if err := add(req.Identity); err != nil {
			return empty, err
		}
		req.ID = book.NextID
	case "edit":
		o, ok := owners[req.ID]
		if !ok || (o.Kind != OwnerNPC && o.Kind != OwnerSystem) || req.ClearCrown && req.Identity.Crown != "" {
			return empty, ErrOwnerInput
		}
		plan.Before = []Owner{o}
		if req.Identity.Name != "" {
			o.Name = req.Identity.Name
		}
		if req.ClearCrown || req.Identity.Crown != "" || req.Identity.Placement != "" {
			o.Crown, o.Placement = req.Identity.Crown, req.Identity.Placement
		}
		o.Revision++
		if err := save(o); err != nil {
			return empty, err
		}
		if plan.Changes[0].OwnerIdentity == plan.Before[0].OwnerIdentity {
			return empty, ErrOwnerInput
		}
	case "assign":
		if len(req.Horses) == 0 || (owners[req.ID].Kind != OwnerNPC && owners[req.ID].Kind != OwnerSystem) {
			return empty, ErrOwnerInput
		}
	case "generate", "generate-allocate":
		if req.Generate < 1 || req.Generate > MaxGeneratedOwners {
			return empty, ErrOwnerInput
		}
		for n := range req.Replacements {
			if n < 1 || n > req.Generate {
				return empty, ErrOwnerInput
			}
		}
		plan.Suggestions = crownSuggestions(book.Horses)
		pool := ownerNamePool(req.Seed)
		candidate := 0
		for n := 1; n <= req.Generate; n++ {
			for candidate < len(pool) && names[strings.ToLower(pool[candidate])] != 0 {
				candidate++
			}
			if candidate == len(pool) {
				return empty, ErrOwnerCandidates
			}
			var id OwnerIdentity
			if n%3 != 0 && len(plan.Suggestions) > 0 {
				id = plan.Suggestions[(n-1-(n-1)/3)%len(plan.Suggestions)]
			}
			id.Name = pool[candidate]
			candidate++
			if replacement, ok := req.Replacements[n]; ok {
				id = replacement
			}
			if err := add(id); err != nil {
				return empty, err
			}
		}
	case "allocate":
	default:
		return empty, ErrOwnerInput
	}
	for _, id := range req.Horses {
		h, ok := byHorse[id]
		if !ok || h.OwnerID == req.ID || (owners[h.OwnerID].Kind != OwnerNPC && owners[h.OwnerID].Kind != OwnerSystem) {
			return empty, ErrOwnerInput
		}
		if h.LockedRace != "" {
			return empty, ErrOwnerLocked
		}
		delete(byHorse, id)
		plan.Moves = append(plan.Moves, OwnerMove{Horse: h, To: req.ID, Match: owners[req.ID].Matches(h.Name)})
		after[h.OwnerID]--
		after[req.ID]++
	}
	selected := map[int]bool{}
	if allocate {
		for _, id := range req.Targets {
			if selected[id] || owners[id].Kind != OwnerNPC || id >= book.NextID {
				return empty, ErrOwnerInput
			}
			selected[id] = true
		}
		var targets []Owner
		for _, o := range owners {
			if o.Kind == OwnerNPC && (len(req.Targets) == 0 && (!req.NewOnly || o.ID >= book.NextID) || selected[o.ID]) {
				targets = append(targets, o)
				selected[o.ID] = true
			}
		}
		if len(targets) == 0 {
			return empty, ErrOwnerInput
		}
		if err := plan.allocate(book.Horses, targets, after, req.Count); err != nil {
			return empty, err
		}
	}
	plan.Remaining = after[FRAOwnerID]
	for i := FRAOwnerID; i < plan.NextID; i++ {
		if i == FRAOwnerID || i == req.ID || selected[i] || i >= book.NextID || before[i] != after[i] {
			plan.Counts = append(plan.Counts, OwnerCount{Owner: owners[i], Before: before[i], After: after[i]})
		}
	}
	return plan, nil
}

func (p *OwnerPlan) allocate(horses []OwnedHorse, targets []Owner, size map[int]int, count *int) error {
	type candidate struct {
		horse   OwnedHorse
		matches int
	}
	var free []candidate
	clusters := map[int]int{}
	slices.SortFunc(targets, func(a, b Owner) int { return cmp.Compare(a.ID, b.ID) })
	for _, h := range horses {
		if h.OwnerID != FRAOwnerID || h.LockedRace != "" {
			p.Excluded = append(p.Excluded, h)
			for _, o := range targets {
				if o.ID == h.OwnerID && o.Matches(h.Name) {
					clusters[o.ID]++
				}
			}
			continue
		}
		c := candidate{horse: h}
		for _, o := range targets {
			if o.Matches(h.Name) {
				c.matches++
			}
		}
		free = append(free, c)
	}
	p.Eligible = len(free)
	n := len(free)
	if count != nil {
		n = *count
		if n < 0 || n > len(free) {
			return ErrOwnerInput
		}
	}
	// 合致馬を先に確保し、非合致馬で頭数差をならす。部分配分も馬ID順で決定。
	slices.SortFunc(free, func(a, b candidate) int {
		if (a.matches > 0) != (b.matches > 0) {
			return cmp.Compare(b.matches, a.matches)
		}
		return cmp.Compare(a.horse.ID, b.horse.ID)
	})
	total := n
	for _, o := range targets {
		total += size[o.ID]
	}
	goal := (total + len(targets) - 1) / len(targets)
	for _, c := range free[:n] {
		best, bestCost, bestCluster := 0, 0, 0
		for _, o := range targets {
			// 軟らかい優先度。既に同じ冠名の馬がいれば更に2頭差まで集約を優先。
			// 均等目標を超えると負担を3倍にし、単独候補でも上限は設けない。
			cost := size[o.ID] + 2*max(0, size[o.ID]-goal)
			cluster := 0
			if o.Matches(c.horse.Name) {
				cost -= 4
				cluster = clusters[o.ID]
				if cluster > 0 {
					cost -= 2
				}
			}
			if best == 0 || cost < bestCost || cost == bestCost && (cluster > bestCluster || cluster == bestCluster && size[o.ID] < size[best]) {
				best, bestCost, bestCluster = o.ID, cost, cluster
			}
		}
		matched := false
		for _, o := range targets {
			if o.ID == best && o.Matches(c.horse.Name) {
				matched = true
				clusters[o.ID]++
			}
		}
		p.Moves = append(p.Moves, OwnerMove{Horse: c.horse, To: best, Match: matched, Candidates: c.matches})
		size[FRAOwnerID]--
		size[best]++
	}
	return nil
}
