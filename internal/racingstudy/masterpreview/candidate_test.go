package masterpreview

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

func ptr[T any](v T) *T { return &v }

func generated(t *testing.T, seed int64, version string) racing.Master {
	t.Helper()
	m, err := racing.GenerateMasterVersion(seed, version)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func snapshotMaster(t *testing.T, s Snapshot) racing.Master {
	t.Helper()
	m, err := s.Master()
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func newInitial(mode Mode, seed int64, version string, p Patch) InitialSpec {
	return InitialSpec{SchemaVersion: InputVersion, GeneratorVersion: version, Mode: mode, Seed: seed, Patch: p}
}

func everyField(m racing.Master) Patch {
	var p Patch
	for _, h := range m.Horses {
		p.Horses = append(p.Horses, HorsePatch{
			ID: h.ID, Name: ptr(h.Name), Sex: ptr(h.Sex), Division: ptr(h.Division), TrainerID: ptr(h.TrainerID),
			Abilities: ptr(h.Abilities), Distance: ptr(Aptitude{h.Distance, h.DistancePrimary}), Style: ptr(Aptitude{h.Style, h.StylePrimary}),
			Turn: ptr([2]int{h.Left, h.Right}), Surface: ptr([2]int{h.Turf, h.Dirt}), Wet: ptr(h.Wet),
		})
	}
	for _, trainer := range m.Trainers {
		p.Trainers = append(p.Trainers, TrainerPatch{ID: trainer.ID, Name: ptr(trainer.Name), Type: ptr(trainer.Type), Traits: ptr(slices.Clone(trainer.Traits))})
	}
	return p
}

func TestInitialGeneratorCompatibility(t *testing.T) {
	for _, version := range []string{racing.LegacyMasterVersion, racing.V9MasterVersion} {
		for seed := int64(-8); seed <= 8; seed++ {
			want := generated(t, seed, version)
			c, err := BuildInitial(newInitial(Generate, seed, version, Patch{}))
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(want)
			if err != nil || c.snapshot.ref != (Ref{1, sha256.Sum256(raw)}) ||
				!reflect.DeepEqual(want, snapshotMaster(t, c.snapshot)) || len(c.Changes())+len(c.Warnings()) != 0 {
				t.Fatalf("generated candidate differs: version %s seed %d", version, seed)
			}
		}
	}
}

func TestPartialAndFullPreserveExplicitValuesAndIdentity(t *testing.T) {
	const seed = 42
	base := generated(t, seed, racing.V9MasterVersion)
	for i, h := range base.Horses {
		if h.Wet == 0 {
			continue
		}
		p := Patch{Horses: []HorsePatch{{ID: h.ID, Name: ptr("テストホース"), Wet: ptr(0), Turn: ptr([2]int{0, 5})}},
			Trainers: []TrainerPatch{{ID: h.TrainerID, Name: ptr("検証調教師")}}}
		c, err := BuildInitial(newInitial(Partial, seed, racing.V9MasterVersion, p))
		if err != nil {
			t.Fatal(err)
		}
		applied := snapshotMaster(t, c.Snapshot())
		if c.Mode() != Partial || c.Base() != (Ref{}) || !c.AffectsPerformance() || !slices.Contains(c.Warnings(), "custom-performance-needs-season-review") {
			t.Fatal("partial proposal lost its review metadata")
		}
		want := generated(t, seed, racing.V9MasterVersion)
		want.Horses[i].Name, want.Horses[i].Wet, want.Horses[i].Left, want.Horses[i].Right = "テストホース", 0, 0, 5
		want.Trainers[h.TrainerID-1].Name = "検証調教師"
		if !reflect.DeepEqual(applied, want) {
			t.Fatal("specified values lost or unspecified fields regenerated")
		}
		p.Horses[0].Turn[0], p.Horses[0].Turn[1] = 5, 0
		applied.Trainers[0].Traits[0] = ""
		applied.Courses[0].Distances[0] = 0
		view := c.Changes()
		view[0].After = ""
		if !reflect.DeepEqual(snapshotMaster(t, c.Snapshot()), want) || c.Changes()[0].After == "" {
			t.Fatal("preview mutated through the caller's slices")
		}
		full := everyField(want)
		one, err := BuildInitial(newInitial(Full, seed, racing.V9MasterVersion, full))
		if err != nil {
			t.Fatal(err)
		}
		slices.Reverse(full.Horses)
		slices.Reverse(full.Trainers)
		two, err := BuildInitial(newInitial(Full, seed, racing.V9MasterVersion, full))
		if err != nil || one.Snapshot().Ref() != c.Snapshot().Ref() || one.InputDigest() == c.InputDigest() ||
			one.Snapshot().Ref() != two.Snapshot().Ref() || one.InputDigest() != two.InputDigest() {
			t.Fatal("full candidate differs from its exact values or row order affected reproduction")
		}
		three, err := BuildInitial(newInitial(Full, seed+1, racing.V9MasterVersion, full))
		if err != nil {
			t.Fatal(err)
		}
		all := snapshotMaster(t, three.Snapshot())
		all.Seed = seed
		if !reflect.DeepEqual(want, all) {
			t.Fatal("full input borrowed attributes from the new seed")
		}
		return
	}
	t.Fatal("fixture has no nonzero wet value")
}

func TestMasterCandidatesRejectInvalidInput(t *testing.T) {
	const seed = 42
	m := generated(t, seed, racing.V9MasterVersion)
	p := everyField(m)
	for _, tc := range []struct {
		label string
		spec  InitialSpec
	}{
		{"unknown input schema", InitialSpec{SchemaVersion: "next", GeneratorVersion: "2", Mode: Generate}},
		{"unknown generator", newInitial(Generate, seed, "unknown", Patch{})},
		{"unknown mode", newInitial(Edit, seed, "2", Patch{})},
		{"generation with values", newInitial(Generate, seed, "2", p)},
		{"partial with no values", newInitial(Partial, seed, "2", Patch{})},
		{"full with no horses", newInitial(Full, seed, "2", Patch{Trainers: p.Trainers})},
		{"full with undeclared fields", newInitial(Full, seed, "2", Patch{
			Horses: append(slices.Clone(p.Horses[:39]), HorsePatch{ID: 40}), Trainers: p.Trainers,
		})},
		{"full with undeclared trainer traits", newInitial(Full, seed, "2", Patch{
			Horses: p.Horses, Trainers: append(slices.Clone(p.Trainers[:9]), TrainerPatch{ID: 10, Name: ptr("試験"), Type: ptr("standard")}),
		})},
	} {
		t.Run(tc.label, func(t *testing.T) {
			if c, err := BuildInitial(tc.spec); !errors.Is(err, ErrCandidate) || c.Snapshot() != (Snapshot{}) {
				t.Fatalf("invalid spec accepted: %v", err)
			}
		})
	}

	for _, tc := range []struct {
		label string
		patch Patch
	}{
		{"horse without specified fields", Patch{Horses: []HorsePatch{{ID: 1}}}},
		{"trainer without specified fields", Patch{Trainers: []TrainerPatch{{ID: 1}}}},
		{"horse id zero", Patch{Horses: []HorsePatch{{ID: 0, Name: ptr("テスト")}}}},
		{"horse id outside roster", Patch{Horses: []HorsePatch{{ID: 41, Name: ptr("テスト")}}}},
		{"horse repeated", Patch{Horses: []HorsePatch{{ID: 1, Name: ptr("テスト")}, {ID: 1, Wet: ptr(0)}}}},
		{"horse duplicated name", Patch{Horses: []HorsePatch{{ID: 1, Name: ptr(m.Horses[1].Name)}}}},
		{"horse nonkatakana name", Patch{Horses: []HorsePatch{{ID: 1, Name: ptr("疾駆")}}}},
		{"horse ability out of range", Patch{Horses: []HorsePatch{{ID: 1, Abilities: ptr([5]int{101, 65, 65, 65, 65})}}}},
		{"horse ability budget", Patch{Horses: []HorsePatch{{ID: 1, Abilities: ptr([5]int{1, 1, 1, 1, 1})}}}},
		{"distance gap cap", Patch{Horses: []HorsePatch{{ID: 1, Distance: ptr(Aptitude{[4]int{4, 0, -3, 4}, 0})}}}},
		{"style budget", Patch{Horses: []HorsePatch{{ID: 1, Style: ptr(Aptitude{[4]int{4, 1, 0, 1}, 0})}}}},
		{"style primary not maximum", Patch{Horses: []HorsePatch{{ID: 1, Style: ptr(Aptitude{[4]int{4, 1, 0, 0}, 1})}}}},
		{"turn budget", Patch{Horses: []HorsePatch{{ID: 1, Turn: ptr([2]int{0, 0})}}}},
		{"turf minimum", Patch{Horses: []HorsePatch{{ID: 1, Surface: ptr([2]int{1, 4})}}}},
		{"wet range", Patch{Horses: []HorsePatch{{ID: 1, Wet: ptr(-4)}}}},
		{"sex enum", Patch{Horses: []HorsePatch{{ID: 1, Sex: ptr("unknown")}}}},
		{"sex distribution", Patch{Horses: []HorsePatch{{ID: 1, Sex: ptr(otherSex(m.Horses[0].Sex))}}}},
		{"division bound", Patch{Horses: []HorsePatch{{ID: 1, Division: ptr(3)}}}},
		{"unknown stable", Patch{Horses: []HorsePatch{{ID: 1, TrainerID: ptr(11)}}}},
		{"overallocated stable", Patch{Horses: []HorsePatch{{ID: 1, TrainerID: ptr(m.Horses[0].TrainerID%10 + 1)}}}},
		{"trainer id outside roster", Patch{Trainers: []TrainerPatch{{ID: 11, Name: ptr("テスト")}}}},
		{"trainer repeated", Patch{Trainers: []TrainerPatch{{ID: 1, Name: ptr("甲")}, {ID: 1, Name: ptr("乙")}}}},
		{"duplicate trainer name", Patch{Trainers: []TrainerPatch{{ID: 1, Name: ptr(m.Trainers[1].Name)}}}},
		{"trainer mention", Patch{Trainers: []TrainerPatch{{ID: 1, Name: ptr("<@100>")}}}},
		{"trainer malformed UTF8", Patch{Trainers: []TrainerPatch{{ID: 1, Name: ptr("\xff")}}}},
		{"trainer bad count", Patch{Trainers: []TrainerPatch{{ID: 1, Traits: ptr([]string{"gate"})}}}},
		{"trainer repeated trait", Patch{Trainers: []TrainerPatch{{ID: 1, Traits: ptr([]string{"gate", "gate"})}}}},
		{"trainer unknown trait", Patch{Trainers: []TrainerPatch{{ID: 1, Traits: ptr([]string{"gate", "unknown"})}}}},
		{"trainer conflicting traits", Patch{Trainers: []TrainerPatch{{ID: 1, Type: ptr("individual"), Traits: ptr([]string{"gate", "hill", "finish", "bad_gate"})}}}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			if c, err := BuildInitial(newInitial(Partial, seed, "2", tc.patch)); !errors.Is(err, ErrCandidate) || c.Snapshot() != (Snapshot{}) {
				t.Fatalf("invalid candidate accepted: %v", err)
			}
		})
	}

	// 版2のD2能力320は硬い上限内。旧版では同じ候補を受け付けない。
	p17 := Patch{Horses: []HorsePatch{{ID: 17, Abilities: ptr([5]int{64, 64, 64, 64, 64})}}}
	if _, err := BuildInitial(newInitial(Partial, seed, racing.V9MasterVersion, p17)); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildInitial(newInitial(Partial, seed, racing.LegacyMasterVersion, p17)); !errors.Is(err, ErrCandidate) {
		t.Fatalf("legacy allowance enlarged: %v", err)
	}
}

func otherSex(s string) string {
	if s == "male" {
		return "female"
	}
	return "male"
}

func TestStableSwapAndStyleWarnings(t *testing.T) {
	const seed = 42
	m := generated(t, seed, racing.V9MasterVersion)
	h := m.Horses[0]
	for _, other := range m.Horses[1:16] {
		if h.TrainerID == other.TrainerID || h.DistancePrimary == other.DistancePrimary {
			continue
		}
		swap := Patch{Horses: []HorsePatch{
			{ID: h.ID, TrainerID: ptr(other.TrainerID), Distance: ptr(Aptitude{other.Distance, other.DistancePrimary})},
			{ID: other.ID, TrainerID: ptr(h.TrainerID), Distance: ptr(Aptitude{h.Distance, h.DistancePrimary})},
		}}
		newStyle := (h.StylePrimary + 1) % 4
		style := [4]int{}
		style[newStyle] = 5
		swap.Horses[0].Style = ptr(Aptitude{style, newStyle})
		c, err := BuildInitial(newInitial(Partial, seed, racing.V9MasterVersion, swap))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(c.Warnings(), "style-mix-outside-generation-target") ||
			!slices.Contains(c.Warnings(), "generated-abilities-original-context") {
			t.Fatalf("missing advisory evidence: %v", c.Warnings())
		}
		changed := snapshotMaster(t, c.Snapshot())
		if changed.Horses[0].Abilities != h.Abilities || changed.Horses[0].TrainerID != other.TrainerID {
			t.Fatal("batch replaced specified or inherited values")
		}
		snap, err := Legacy(m)
		if err != nil {
			t.Fatal(err)
		}
		edit, err := BuildEdit(snap, swap)
		if err != nil || edit.Base() != snap.Ref() || edit.Snapshot().Ref().Revision != 2 || !edit.AffectsPerformance() {
			t.Fatalf("valid edit failed: %v", err)
		}
		for _, p := range []Patch{
			{Horses: []HorsePatch{{ID: h.ID, Sex: ptr(otherSex(h.Sex))}}},
			{Horses: []HorsePatch{{ID: h.ID, Division: ptr(2)}}},
			{Horses: []HorsePatch{{ID: 41, Name: ptr("テストホース")}}},
			{Horses: []HorsePatch{{ID: h.ID, Name: ptr(h.Name)}}},
		} {
			if _, err := BuildEdit(snap, p); !errors.Is(err, ErrCandidate) {
				t.Fatalf("illegal or empty edit accepted: %v", err)
			}
		}
		return
	}
	t.Fatal("no stable swap in fixture")
}
