// Package masterpreview は #92 の設計検証用。稼働中のマスターを読み書きする入口は持たない。
package masterpreview

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

const InputVersion = "review-1"

type Mode string

const (
	Generate Mode = "generate"
	Partial  Mode = "partial"
	Full     Mode = "full"
	Edit     Mode = "edit"
)

var ErrCandidate = errors.New("invalid master candidate")

// nil は「未指定」。0 を含む配分は一組として指定し、暗黙の付け替えはしない。
type Aptitude struct {
	Values  [4]int
	Primary int
}

type HorsePatch struct {
	ID                  int
	Name, Sex           *string
	Division, TrainerID *int
	Abilities           *[5]int
	Distance, Style     *Aptitude
	Turn, Surface       *[2]int // 左・右／芝・砂
	Wet                 *int
}

func (p HorsePatch) complete() bool {
	return p.Name != nil && p.Sex != nil && p.Division != nil && p.TrainerID != nil && p.Abilities != nil &&
		p.Distance != nil && p.Style != nil && p.Turn != nil && p.Surface != nil && p.Wet != nil
}

type TrainerPatch struct {
	ID         int
	Name, Type *string
	Traits     *[]string
}

type Patch struct {
	Horses   []HorsePatch
	Trainers []TrainerPatch
}

type InitialSpec struct {
	SchemaVersion, GeneratorVersion string
	Mode                            Mode
	Seed                            int64
	Patch                           Patch
}

// Change の前後は管理者専用の比較用JSON。表示用DTOや通常ログとは共有しない。
type Change struct {
	Entity, Field string
	ID            int
	Before, After string
}

type Candidate struct {
	mode        Mode
	base        Ref
	snapshot    Snapshot
	inputDigest [32]byte
	changes     []Change
	warnings    []string
	performance bool
}

func (c Candidate) Mode() Mode               { return c.mode }
func (c Candidate) Base() Ref                { return c.base }
func (c Candidate) Snapshot() Snapshot       { return c.snapshot }
func (c Candidate) InputDigest() [32]byte    { return c.inputDigest }
func (c Candidate) Changes() []Change        { return slices.Clone(c.changes) }
func (c Candidate) Warnings() []string       { return slices.Clone(c.warnings) }
func (c Candidate) AffectsPerformance() bool { return c.performance }

// BuildInitial は指定seedの構造候補を1件検証する。現行initの52週審査・最大100候補とは別段階。
// full も静的コース・IDは既存版から受け継ぐが、馬と調教師の値はすべて入力を要求する。
func BuildInitial(spec InitialSpec) (Candidate, error) {
	n, m := len(spec.Patch.Horses), len(spec.Patch.Trainers)
	if spec.SchemaVersion != InputVersion || !racing.SupportsMasterVersion(spec.GeneratorVersion) ||
		n > 40 || m > 10 {
		return Candidate{}, ErrCandidate
	}
	switch spec.Mode {
	case Generate:
		if n+m != 0 {
			return Candidate{}, ErrCandidate
		}
	case Partial:
		if n+m == 0 {
			return Candidate{}, ErrCandidate
		}
	case Full:
		if n != 40 || m != 10 {
			return Candidate{}, ErrCandidate
		}
		for _, h := range spec.Patch.Horses {
			if !h.complete() {
				return Candidate{}, fmt.Errorf("%w: incomplete horse %d", ErrCandidate, h.ID)
			}
		}
		for _, t := range spec.Patch.Trainers {
			if t.Name == nil || t.Type == nil || t.Traits == nil {
				return Candidate{}, fmt.Errorf("%w: incomplete trainer %d", ErrCandidate, t.ID)
			}
		}
	default:
		return Candidate{}, ErrCandidate
	}
	master, err := racing.GenerateMasterVersion(spec.Seed, spec.GeneratorVersion)
	if err != nil {
		return Candidate{}, err
	}
	spec.Patch = ordered(spec.Patch)
	return build(master, spec.Patch, spec.Mode, Ref{}, spec)
}

// BuildEdit は既存IDを編集対象キーとしてのみ使う。ID/性別/階級の変更、頭数変更、
// 削除、生成版・seed・コースの置換は入口を設けない。許可範囲自体も最終承認の対象。
func BuildEdit(base Snapshot, patch Patch) (Candidate, error) {
	master, err := base.Master()
	if err != nil || base.ref.Revision == math.MaxUint64 || len(patch.Horses) > 40 || len(patch.Trainers) > 10 {
		return Candidate{}, ErrCandidate
	}
	patch = ordered(patch)
	provenance := struct {
		Version string
		Base    Ref
		Patch   Patch
	}{InputVersion, base.ref, patch}
	return build(master, patch, Edit, base.ref, provenance)
}

func ordered(p Patch) Patch {
	p.Horses, p.Trainers = slices.Clone(p.Horses), slices.Clone(p.Trainers)
	slices.SortFunc(p.Horses, func(a, b HorsePatch) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortFunc(p.Trainers, func(a, b TrainerPatch) int { return cmp.Compare(a.ID, b.ID) })
	return p
}

func build(m racing.Master, patch Patch, mode Mode, base Ref, provenance any) (Candidate, error) {
	c := Candidate{mode: mode, base: base}
	horses, trainers := map[int]*racing.Horse{}, map[int]*racing.Trainer{}
	for i := range m.Horses {
		horses[m.Horses[i].ID] = &m.Horses[i]
	}
	for i := range m.Trainers {
		trainers[m.Trainers[i].ID] = &m.Trainers[i]
	}
	mixedContext := false
	for _, p := range patch.Horses {
		h := horses[p.ID]
		if h == nil || p == (HorsePatch{ID: p.ID}) {
			return Candidate{}, fmt.Errorf("%w: unknown, duplicate or empty horse %d", ErrCandidate, p.ID)
		}
		delete(horses, p.ID)
		if mode == Edit && (p.Division != nil && *p.Division != h.Division || p.Sex != nil && *p.Sex != h.Sex) {
			return Candidate{}, fmt.Errorf("%w: immutable horse attributes %d", ErrCandidate, p.ID)
		}
		if p.Abilities == nil && mode == Partial &&
			(p.Division != nil && *p.Division != h.Division || p.Distance != nil && p.Distance.Primary != h.DistancePrimary) {
			mixedContext = true
		}
		record(&c, "horse", h.ID, "name", &h.Name, p.Name)
		record(&c, "horse", h.ID, "sex", &h.Sex, p.Sex)
		record(&c, "horse", h.ID, "division", &h.Division, p.Division)
		record(&c, "horse", h.ID, "trainer", &h.TrainerID, p.TrainerID)
		record(&c, "horse", h.ID, "abilities", &h.Abilities, p.Abilities)
		distance, style := Aptitude{h.Distance, h.DistancePrimary}, Aptitude{h.Style, h.StylePrimary}
		record(&c, "horse", h.ID, "distance", &distance, p.Distance)
		record(&c, "horse", h.ID, "style", &style, p.Style)
		h.Distance, h.DistancePrimary = distance.Values, distance.Primary
		h.Style, h.StylePrimary = style.Values, style.Primary
		turn, surface := [2]int{h.Left, h.Right}, [2]int{h.Turf, h.Dirt}
		record(&c, "horse", h.ID, "turn", &turn, p.Turn)
		record(&c, "horse", h.ID, "surface", &surface, p.Surface)
		h.Left, h.Right = turn[0], turn[1]
		h.Turf, h.Dirt = surface[0], surface[1]
		record(&c, "horse", h.ID, "wet", &h.Wet, p.Wet)
	}
	for _, p := range patch.Trainers {
		t := trainers[p.ID]
		if t == nil || p == (TrainerPatch{ID: p.ID}) {
			return Candidate{}, fmt.Errorf("%w: unknown, duplicate or empty trainer %d", ErrCandidate, p.ID)
		}
		delete(trainers, p.ID)
		if p.Name != nil && !validTrainerName(*p.Name) {
			return Candidate{}, fmt.Errorf("%w: unusable trainer name %d", ErrCandidate, p.ID)
		}
		record(&c, "trainer", t.ID, "name", &t.Name, p.Name)
		record(&c, "trainer", t.ID, "type", &t.Type, p.Type)
		if p.Traits != nil {
			traits := slices.Clone(*p.Traits)
			record(&c, "trainer", t.ID, "traits", &t.Traits, &traits)
		}
	}
	if mode == Edit && len(c.changes) == 0 {
		return Candidate{}, fmt.Errorf("%w: empty edit", ErrCandidate)
	}
	snapshot, err := seal(base.Revision+1, m)
	if err != nil {
		return Candidate{}, fmt.Errorf("%w: %w", ErrCandidate, err)
	}
	raw, err := json.Marshal(provenance)
	if err != nil {
		return Candidate{}, err
	}
	c.snapshot, c.inputDigest = snapshot, sha256.Sum256(raw)
	if mixedContext {
		c.warnings = append(c.warnings, "generated-abilities-original-context")
	}
	styles := [2][4]int{}
	for _, h := range m.Horses {
		styles[h.Division-1][h.StylePrimary]++
	}
	if styles != [2][4]int{{3, 5, 5, 3}, {5, 7, 7, 5}} {
		c.warnings = append(c.warnings, "style-mix-outside-generation-target")
	}
	if c.performance {
		c.warnings = append(c.warnings, "custom-performance-needs-season-review")
	}
	return c, nil
}

// 現行のマスター検証器は変えない。新入力案だけ、表示を崩す制御文字などを早期拒否。
func validTrainerName(name string) bool {
	return utf8.ValidString(name) && utf8.RuneCountInString(name) <= 32 && name != "" &&
		strings.TrimSpace(name) == name && !strings.ContainsAny(name, "<>@") &&
		!strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) })
}

func record[T any](c *Candidate, entity string, id int, field string, before, after *T) {
	if after == nil || reflect.DeepEqual(*before, *after) {
		return
	}
	// T の実際の呼び出しは文字列・整数とそれらの組合せのみ。
	oldJSON, _ := json.Marshal(*before)
	newJSON, _ := json.Marshal(*after)
	c.changes = append(c.changes, Change{entity, field, id, string(oldJSON), string(newJSON)})
	c.performance = c.performance || field != "name"
	*before = *after
}
