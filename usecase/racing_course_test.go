package usecase

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

type courseReadStore struct{ snapshot *courseReadSnapshot }

func (s courseReadStore) View(_ context.Context, f func(RacingReadSnapshot) error) error {
	return f(s.snapshot)
}

type courseReadSnapshot struct {
	RacingReadSnapshot
	master, historical racing.Master
	race               FinanceRace
	schedule           racing.Schedule
}

func (s *courseReadSnapshot) Master() (racing.Master, error)              { return s.master, nil }
func (s *courseReadSnapshot) MasterForWeek(string) (racing.Master, error) { return s.historical, nil }
func (s *courseReadSnapshot) Schedule(string) (racing.Schedule, error)    { return s.schedule, nil }
func (s *courseReadSnapshot) Race(string) (FinanceRace, error) {
	if s.race.ID == "" {
		return FinanceRace{}, ErrFinanceMissing
	}
	return s.race, nil
}

func TestCourseForRaceFrozenAndScheduleSources(t *testing.T) {
	const id = "2027-01-04/01"
	courses := racing.Courses()
	previous := courses[0]
	previous.Straight = 525
	s := &courseReadSnapshot{
		master:     racing.Master{Version: racing.V9MasterVersion, Courses: courses},
		historical: racing.Master{Version: racing.LegacyMasterVersion, Courses: []racing.Course{previous}},
		schedule:   racing.Schedule{Week: time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC), Races: []racing.Race{{CourseID: 1, Distance: 1600, Going: "good"}}},
		race:       FinanceRace{ID: id, MasterVersion: racing.LegacyMasterVersion, Input: &racing.EngineInput{RaceID: id, Race: racing.Race{CourseID: 1, Distance: 1400, Going: "soft"}, Course: previous}},
	}
	reader := NewRacingRead(courseReadStore{s})
	got, err := reader.CourseForRace(t.Context(), id)
	if err != nil || !got.Frozen || !got.DiffersFromCurrent || got.Course.Straight != 525 || got.Distance != 1400 || got.Going != "soft" || got.Course.Surface != "芝" {
		t.Fatalf("frozen %+v %v", got, err)
	}
	got.Course.Distances[0] = 1
	if previous.Distances[0] == 1 {
		t.Fatal("DTO aliases input distances")
	}
	s.race.Input.RaceID = "2027-01-04/02"
	if _, err := reader.CourseForRace(t.Context(), id); !errors.Is(err, ErrFinanceInvariant) {
		t.Fatal(err)
	}
	s.race.Input.RaceID = ""
	s.race.Input.Course.Straight = 0
	s.race.MasterVersion = ""
	got, err = reader.CourseForRace(t.Context(), id)
	if err != nil || got.Course.Surface != "" || got.Course.Straight != 0 {
		t.Fatalf("partial legacy %+v %v", got, err)
	}
	s.race = FinanceRace{}
	got, err = reader.CourseForRace(t.Context(), id)
	if err != nil || got.Frozen || got.Course.Straight != 525 || got.Course.Surface != "芝" {
		t.Fatalf("linked master %+v %v", got, err)
	}
	s.historical.Courses = nil
	if _, err := reader.CourseForRace(t.Context(), id); !errors.Is(err, ErrFinanceMissing) {
		t.Fatal(err)
	}
	if _, err := reader.CourseForRace(t.Context(), "bad"); err == nil {
		t.Fatal("invalid ID accepted")
	}
}
