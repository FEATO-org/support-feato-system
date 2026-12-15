package racing

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// 競走馬IDとは別の名前空間。0 は未登録の親だけに使い、Discord では P 付きで扱う。
type PedigreeID int

// 全体検証のメモリ上限。SQL は超過を検出するため上限+1行まで読む。
const MaxPedigreeHorses = 10000

var (
	ErrPedigreeIntegrity = errors.New("inconsistent pedigree records")
	ErrPedigreeInput     = errors.New("invalid pedigree request")
	ErrPedigreeName      = errors.New("invalid pedigree horse name")
	ErrPedigreeParent    = errors.New("invalid pedigree parent")
	ErrPedigreeCycle     = errors.New("pedigree cycle")
	ErrPedigreeFull      = errors.New("pedigree registry full")
)

// RaceHorseID がある場合 Name と Sex は現マスターから解決するだけで、複製して保存しない。
type PedigreeHorse struct {
	ID, SireID, DamID PedigreeID
	RaceHorseID       int
	Name, Sex         string
	Revision          int64
}

type PedigreeBook struct {
	Revision int64
	Horses   []PedigreeHorse // ID 昇順・削除なし
}

func (b PedigreeBook) Horse(id PedigreeID) PedigreeHorse {
	if id < 1 || int(id) > len(b.Horses) {
		return PedigreeHorse{}
	}
	return b.Horses[id-1]
}

// 初期化・追加は馬ID順で未登録分だけを追記する。名前から既存個体を推測しない。
// 返す追加分は呼出元が同一トランザクションで保存する。通常照会は追加を許可しない。
func (b *PedigreeBook) Resolve(master Master, allowNew bool) ([]PedigreeHorse, error) {
	remaining := make(map[int]Horse, len(master.Horses))
	for _, h := range master.Horses {
		if h.ID <= 0 || remaining[h.ID].ID != 0 {
			return nil, ErrPedigreeIntegrity
		}
		remaining[h.ID] = h
	}
	for i := range b.Horses {
		h := &b.Horses[i]
		if h.RaceHorseID == 0 {
			continue
		}
		m, ok := remaining[h.RaceHorseID]
		if !ok {
			return nil, ErrPedigreeIntegrity
		}
		h.Name, h.Sex = m.Name, m.Sex
		delete(remaining, h.RaceHorseID)
	}
	if !allowNew && len(remaining) != 0 || len(master.Horses) == 0 && len(b.Horses) != 0 {
		return nil, ErrPedigreeIntegrity
	}
	if len(b.Horses)+len(remaining) > MaxPedigreeHorses {
		return nil, ErrPedigreeFull
	}
	added := make([]PedigreeHorse, 0, len(remaining))
	for _, h := range remaining {
		added = append(added, PedigreeHorse{RaceHorseID: h.ID, Name: h.Name, Sex: h.Sex, Revision: 1})
	}
	slices.SortFunc(added, func(a, b PedigreeHorse) int { return cmp.Compare(a.RaceHorseID, b.RaceHorseID) })
	for i := range added {
		added[i].ID = PedigreeID(len(b.Horses) + i + 1)
	}
	b.Horses = append(b.Horses, added...)
	if b.validate() != nil {
		return nil, ErrPedigreeIntegrity
	}
	return added, nil
}

// 子のいない個体から順に親への辺を取り除く。祖先共有は辺を全て取り除けるが、
// 循環では辺が残る。世代数によらず各辺を一度ずつ処理し、再帰に依存しない。
func (b PedigreeBook) validate() error {
	if b.Revision < 1 || len(b.Horses) > MaxPedigreeHorses {
		return ErrPedigreeIntegrity
	}
	children := make([]int, len(b.Horses)+1)
	for i, h := range b.Horses {
		if h.ID != PedigreeID(i+1) || h.Revision < 1 || !validHorseName(h.Name) ||
			h.Sex != "male" && h.Sex != "female" && !(h.Sex == "gelding" && h.RaceHorseID > 0) {
			return ErrPedigreeIntegrity
		}
		if h.SireID == h.ID || h.DamID == h.ID || h.SireID != 0 && h.SireID == h.DamID ||
			h.SireID != 0 && b.Horse(h.SireID).Sex != "male" ||
			h.DamID != 0 && b.Horse(h.DamID).Sex != "female" {
			return ErrPedigreeParent
		}
		if h.SireID != 0 {
			children[h.SireID]++
		}
		if h.DamID != 0 {
			children[h.DamID]++
		}
	}
	queue := make([]PedigreeID, 0, len(b.Horses))
	for _, h := range b.Horses {
		if children[h.ID] == 0 {
			queue = append(queue, h.ID)
		}
	}
	for i := 0; i < len(queue); i++ {
		h := b.Horse(queue[i])
		for _, parent := range []PedigreeID{h.SireID, h.DamID} {
			if parent == 0 {
				continue
			}
			children[parent]--
			if children[parent] == 0 {
				queue = append(queue, parent)
			}
		}
	}
	if len(queue) != len(b.Horses) {
		return ErrPedigreeCycle
	}
	return nil
}

// 指定なしは維持、Clear は片側だけ解除。NewName は同名でも別個体を作る。
type PedigreeParent struct {
	ID      PedigreeID
	NewName string
	Clear   bool
}

type PedigreeRequest struct {
	Action, Name, Sex, Reason string
	ID                        PedigreeID
	Sire, Dam                 PedigreeParent
}

type PedigreePlan struct {
	Revision               int64
	Before, After          PedigreeHorse
	OldParents, NewParents [2]PedigreeHorse
	Created                []PedigreeHorse // 新規の父、母、子の順。既存馬は含めない。
}

func NormalizePedigreeName(raw string) (string, error) {
	name := norm.NFKC.String(raw)
	if !validHorseName(name) {
		return "", ErrPedigreeName
	}
	return name, nil
}

func PlanPedigree(b PedigreeBook, r PedigreeRequest) (PedigreePlan, error) {
	var empty PedigreePlan
	if len(b.Horses) == 0 || b.validate() != nil {
		return empty, ErrPedigreeIntegrity
	}
	if !utf8.ValidString(r.Reason) || strings.TrimSpace(r.Reason) == "" || utf8.RuneCountInString(r.Reason) > 100 ||
		strings.IndexFunc(r.Reason, func(c rune) bool { return !unicode.IsPrint(c) || strings.ContainsRune("@<>", c) }) >= 0 {
		return empty, ErrPedigreeInput
	}
	p := PedigreePlan{Revision: b.Revision}
	switch r.Action {
	case "register":
		if r.ID != 0 || r.Sex != "male" && r.Sex != "female" || r.Sire.Clear || r.Dam.Clear {
			return empty, ErrPedigreeInput
		}
	case "edit":
		p.Before = b.Horse(r.ID)
		if p.Before.ID == 0 || r.Sex != "" || r.Name != "" && p.Before.RaceHorseID != 0 {
			return empty, ErrPedigreeInput
		}
	default:
		return empty, ErrPedigreeInput
	}

	next := PedigreeBook{Revision: b.Revision + 1, Horses: slices.Clone(b.Horses)}
	create := func(h PedigreeHorse) (PedigreeHorse, error) {
		if len(next.Horses) >= MaxPedigreeHorses {
			return PedigreeHorse{}, ErrPedigreeFull
		}
		h.ID, h.Revision = PedigreeID(len(next.Horses)+1), 1
		next.Horses = append(next.Horses, h)
		p.Created = append(p.Created, h)
		return h, nil
	}
	p.OldParents = [2]PedigreeHorse{b.Horse(p.Before.SireID), b.Horse(p.Before.DamID)}
	p.NewParents = p.OldParents
	for i, choice := range []PedigreeParent{r.Sire, r.Dam} {
		switch {
		case choice.Clear:
			if choice.ID != 0 || choice.NewName != "" {
				return empty, ErrPedigreeInput
			}
			p.NewParents[i] = PedigreeHorse{}
		case choice.NewName != "":
			if choice.ID != 0 {
				return empty, ErrPedigreeInput
			}
			name, err := NormalizePedigreeName(choice.NewName)
			if err != nil {
				return empty, err
			}
			sex := [2]string{"male", "female"}[i]
			p.NewParents[i], err = create(PedigreeHorse{Name: name, Sex: sex})
			if err != nil {
				return empty, err
			}
		case choice.ID != 0:
			// 明示IDはプレビュー前から存在した個体だけを指せる。
			parent := b.Horse(choice.ID)
			if parent.ID == 0 {
				return empty, ErrPedigreeParent
			}
			p.NewParents[i] = parent
		}
	}
	h := p.Before
	h.SireID, h.DamID = p.NewParents[0].ID, p.NewParents[1].ID
	if r.Name != "" || r.Action == "register" {
		name, err := NormalizePedigreeName(r.Name)
		if err != nil {
			return empty, err
		}
		h.Name = name
	}
	if r.Action == "register" {
		h.Sex = r.Sex
		var err error
		h, err = create(h)
		if err != nil {
			return empty, err
		}
	} else {
		if h == p.Before {
			return empty, ErrPedigreeInput
		}
		h.Revision++
		next.Horses[h.ID-1] = h
	}
	if err := next.validate(); err != nil {
		return empty, err
	}
	p.After = h
	return p, nil
}
