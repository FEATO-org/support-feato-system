package racing

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestPedigreeStableLinks(t *testing.T) {
	b := PedigreeBook{Revision: 1}
	m := Master{Horses: []Horse{{ID: 85, Name: "ユキノ", Sex: "female"}, {ID: 7, Name: "ハルカゼ", Sex: "male"}}}
	add, err := b.Resolve(m, true)
	if err != nil || len(add) != 2 || add[0].RaceHorseID != 7 || add[1].RaceHorseID != 85 {
		t.Fatal(add, err)
	}
	b.Horses[1].SireID = 1
	m.Horses[1].Name = "ソヨカゼ"
	m.Horses = append(m.Horses, Horse{ID: 3, Name: "ソヨカゼ", Sex: "gelding"})
	if _, err = b.Resolve(m, false); !errors.Is(err, ErrPedigreeIntegrity) {
		t.Fatal("query silently appended a race horse")
	}
	add, err = b.Resolve(m, true)
	if err != nil || len(add) != 1 || add[0].ID != 3 || add[0].RaceHorseID != 3 || b.Horse(1).Name != "ソヨカゼ" || b.Horse(2).SireID != 1 {
		t.Fatal(b, err)
	}
	if again, err := b.Resolve(m, true); err != nil || len(again) != 0 {
		t.Fatal(again, err)
	}
	m.Horses = m.Horses[:2]
	if _, err = b.Resolve(m, true); !errors.Is(err, ErrPedigreeIntegrity) {
		t.Fatal("orphaned a link")
	}
}

func TestPedigreeParentContracts(t *testing.T) {
	b := PedigreeBook{Revision: 10, Horses: []PedigreeHorse{
		{ID: 1, Name: "ホシカゲ", Sex: "male", RaceHorseID: 11, Revision: 1},
		{ID: 2, Name: "ユウナギ", Sex: "female", Revision: 1},
		{ID: 3, Name: "アカツキ", Sex: "gelding", RaceHorseID: 9, Revision: 1},
		{ID: 4, Name: "ナミカゼ", Sex: "male", SireID: 1, DamID: 2, Revision: 3},
		{ID: 5, Name: "ナミカゼ", Sex: "female", SireID: 1, DamID: 2, Revision: 1},
	}}
	old := slices.Clone(b.Horses)
	edit := func(child, sire, dam PedigreeID) PedigreeRequest {
		return PedigreeRequest{Action: "edit", ID: child, Sire: PedigreeParent{ID: sire}, Dam: PedigreeParent{ID: dam}, Reason: "親情報登録"}
	}
	p, err := PlanPedigree(b, edit(3, 4, 5))
	if err != nil || p.After.SireID != 4 || p.After.DamID != 5 || p.After.Sex != "gelding" || p.After.Revision != 2 || !slices.Equal(old, b.Horses) {
		t.Fatal("shared ancestors or preview mutated", p, err)
	}
	r := edit(4, 0, 0)
	r.Sire.Clear = true
	r.Name = "ﾅﾐﾉｵﾄ"
	p, err = PlanPedigree(b, r)
	if err != nil || p.After.SireID != 0 || p.After.DamID != 2 || p.After.Name != "ナミノオト" || p.OldParents[0].ID != 1 || p.NewParents[0].ID != 0 || p.After.Revision != 4 {
		t.Fatal(p, err)
	}
	r = PedigreeRequest{Action: "register", Name: "ミナモ", Sex: "male", Reason: "別の個体", Sire: PedigreeParent{NewName: "ナミカゼ"}, Dam: PedigreeParent{NewName: "ナミカゼ"}}
	p, err = PlanPedigree(b, r)
	if err != nil || len(p.Created) != 3 || p.After.ID != 8 || p.After.SireID != 6 || p.After.DamID != 7 || p.NewParents[0].Sex != "male" || p.NewParents[1].Sex != "female" {
		t.Fatal(p, err)
	}
	for _, bad := range []PedigreeRequest{
		edit(0, 4, 0), edit(9, 1, 0), edit(1, 1, 0), edit(2, 0, 2), edit(2, 4, 0), edit(1, 0, 5), edit(1, 0, 12), edit(3, 2, 1), edit(3, 4, 4),
		edit(3, -1, 0), edit(2, 3, 0), edit(1, 0, 3), edit(4, 1, 2), edit(1, 0, 0),
		{Action: "edit", ID: 1, Name: "アオソラ", Reason: "改名"},
		{Action: "edit", ID: 4, Sex: "female", Reason: "変更"},
		{Action: "edit", ID: 2, Sire: PedigreeParent{ID: 1, Clear: true}, Reason: "矛盾"},
		{Action: "register", Name: "アオゾラ", Sex: "gelding", Reason: "登録"},
		{Action: "register", Name: "アオゾラ", Sex: "female", Reason: "登録", Sire: PedigreeParent{NewName: "アオゾラ"}, Dam: PedigreeParent{ID: 6}},
		{Action: "delete", ID: 1, Reason: "削除"},
	} {
		if _, err = PlanPedigree(b, bad); err == nil {
			t.Fatalf("invalid request accepted: %+v", bad)
		}
	}
	for _, name := range []string{"ア", "アオゾラノカナタマデハ", "@everyone", "<@300>", "ア\u200bオ", "アイ\n", "   ", "\xff"} {
		r.Name = name
		if _, err = PlanPedigree(b, r); !errors.Is(err, ErrPedigreeName) {
			t.Fatalf("name %q: %v", name, err)
		}
	}
	for _, reason := range []string{"", "  ", "@here", "<@123>", "理由\n", "\u200b", strings.Repeat("ア", 101)} {
		r := edit(3, 4, 5)
		r.Reason = reason
		if _, err = PlanPedigree(b, r); !errors.Is(err, ErrPedigreeInput) {
			t.Fatalf("reason %q: %v", reason, err)
		}
	}
	if !slices.Equal(b.Horses, old) {
		t.Fatal("changed source during planning")
	}
}

func TestPedigreeDeepCycles(t *testing.T) {
	b := PedigreeBook{Revision: 1}
	for i := 1; i <= MaxPedigreeHorses; i++ {
		b.Horses = append(b.Horses, PedigreeHorse{ID: PedigreeID(i), SireID: PedigreeID(i - 1), Name: "カゼ", Sex: "male", Revision: 1})
	}
	if err := b.validate(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []PedigreeID{2, 5, MaxPedigreeHorses} {
		_, err := PlanPedigree(b, PedigreeRequest{Action: "edit", ID: 1, Sire: PedigreeParent{ID: id}, Reason: "循環の確認"})
		if !errors.Is(err, ErrPedigreeCycle) {
			t.Fatal(id, err)
		}
	}
	_, err := PlanPedigree(b, PedigreeRequest{Action: "register", Name: "カゼ", Sex: "male", Reason: "上限の確認"})
	if !errors.Is(err, ErrPedigreeFull) {
		t.Fatal(err)
	}
	b.Horses[0].SireID = MaxPedigreeHorses
	if !errors.Is(b.validate(), ErrPedigreeCycle) {
		t.Fatal("accepted corrupt graph")
	}
}
