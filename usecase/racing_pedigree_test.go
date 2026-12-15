package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

type pedigreeFixture struct {
	RacingReadSnapshot
	book  racing.PedigreeBook
	reads int
}

func (f *pedigreeFixture) View(_ context.Context, read func(RacingReadSnapshot) error) error {
	return read(f)
}
func (f *pedigreeFixture) PedigreeBook() (racing.PedigreeBook, error) { f.reads++; return f.book, nil }
func (*pedigreeFixture) CurrentParents() (map[int]RacingParents, error) {
	panic("should not fetch extra rows")
}

func TestPedigreeProjection(t *testing.T) {
	f := &pedigreeFixture{book: racing.PedigreeBook{Revision: 31, Horses: []racing.PedigreeHorse{
		{ID: 1, Name: "ヒカリ", RaceHorseID: 12, SireID: 2, DamID: 3, Sex: "male"},
		{ID: 2, Name: "ミナモ", SireID: 4, Sex: "male"},
		{ID: 3, Name: "ミナモ", SireID: 4, Sex: "female"},
		{ID: 4, Name: "カゼ", Sex: "male", DamID: 5},
		{ID: 5, Name: "オト", Sex: "female"},
		{ID: 6, Name: "ニジ", SireID: 2, DamID: 3},
		{ID: 7, Name: "ユキ", SireID: 2, DamID: 5},
		{ID: 8, Name: "ソラ", DamID: 3},
		{ID: 9, Name: "ホシ", SireID: 1},
		{ID: 10, Name: "ミチ", SireID: 1},
		{ID: 11, Name: "アメ"},
	}}}
	s := NewRacingRead(f)
	result, err := s.Pedigree(t.Context(), 0, 12)
	if err != nil || f.reads != 1 || result.Subject.ID != 1 || len(result.Directory) != 0 || len(result.Offspring) != 2 || result.Offspring[0].ID != 9 || len(result.Siblings) != 3 {
		t.Fatal(result, err)
	}
	for i, want := range []racing.PedigreeID{2, 3, 4, 0, 4, 0, 0, 5, 0, 0, 0, 5, 0, 0} {
		if result.Ancestors[i].ID != want {
			t.Fatalf("branch %d: got %v, want %v", i, result.Ancestors[i], want)
		}
	}
	for i, kind := range []string{"全兄弟", "半兄弟", "片親共通（他方不明）"} {
		if result.Siblings[i].Relation != kind || int(result.Siblings[i].Horse.ID) != i+6 {
			t.Fatal(result.Siblings)
		}
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"Revision", "Seed", "Abilities", "Condition", "Trainer", "Role", "Actor", "Reason", "Digest", "Odds", "Trait", "Owner", "Probability", "InteractionID"} {
		if strings.Contains(string(raw), bad) {
			t.Fatal("leaked", bad)
		}
	}
	unknown, err := s.Pedigree(t.Context(), 11, 0)
	if err != nil || len(unknown.Siblings) != 0 || unknown.Ancestors != [14]RacingPedigreeRef{} {
		t.Fatal(unknown, err)
	}
	dir, err := s.Pedigree(t.Context(), 0, 0)
	if err != nil || len(dir.Directory) != 11 || dir.Subject.ID != 0 {
		t.Fatal(dir, err)
	}
	if _, err = s.Pedigree(t.Context(), 1, 12); !errors.Is(err, ErrFinanceState) {
		t.Fatal(err)
	}
	if _, err = s.Pedigree(t.Context(), 12, 0); !errors.Is(err, ErrFinanceMissing) {
		t.Fatal(err)
	}
}

func TestPedigreeRevisionAndClock(t *testing.T) {
	b := racing.PedigreeBook{Revision: 4, Horses: []racing.PedigreeHorse{{ID: 1, Name: "アオ", Sex: "male", RaceHorseID: 22, Revision: 1}}}
	req := racing.PedigreeRequest{Action: "edit", ID: 1, Dam: racing.PedigreeParent{NewName: "ユキノ"}, Reason: "追加"}
	a := RacingAdminActor{GuildID: "100", UserID: "20", InteractionID: "30"}
	s := RacingSettings{GuildID: "100", Revision: 3}
	at := time.Unix(1000, 0)
	c, err := PlanRacingPedigree(b, req, a, s, at)
	if err != nil {
		t.Fatal(err)
	}
	a.InteractionID = "31"
	if err = c.Recheck(b, a, s, at.Add(2*time.Minute-time.Microsecond)); err != nil {
		t.Fatal(err)
	}
	bad := func(err error) {
		t.Helper()
		if !errors.Is(err, ErrRacingConfirmationChanged) {
			t.Fatal(err)
		}
	}
	bad(c.Recheck(b, a, s, at.Add(-time.Microsecond)))
	bad(c.Recheck(b, a, s, at.Add(2*time.Minute)))
	a.UserID = "21"
	bad(c.Recheck(b, a, s, at))
	a.UserID = "20"
	s.Revision++
	bad(c.Recheck(b, a, s, at))
	s.Revision--
	tampered := c
	tampered.Plan.After.DamID = 0
	bad(tampered.Recheck(b, a, s, at))
	b.Horses[0].Name = "アメ"
	bad(c.Recheck(b, a, s, at))
}
