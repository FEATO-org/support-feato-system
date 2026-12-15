package racing

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"testing"
	"time"
)

func assertV9Digest(t *testing.T, value any, want string) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(raw)); got != want {
		t.Fatalf("snapshot changed: %s", got)
	}
}

func TestV9MasterAndScheduleReplay(t *testing.T) {
	old, err := GenerateMasterVersion(7301, LegacyMasterVersion)
	if err != nil {
		t.Fatal(err)
	}
	newMaster, err := GenerateMasterVersion(7301, V9MasterVersion)
	if err != nil {
		t.Fatal(err)
	}
	assertV9Digest(t, old, "80e6aafbe8205281bafdaa86c28678c8e3963adb805fd10a9ff9a703f566036d")
	assertV9Digest(t, newMaster, "3a202921a12eb6a61e911919fecece4215a8785040da79ac1b9b7b7efc83c0b1")
	for i, horse := range newMaster.Horses {
		horse.Abilities = old.Horses[i].Abilities
		if horse != old.Horses[i] {
			t.Fatalf("horse %d changed unrelated attributes", horse.ID)
		}
	}
	if !reflect.DeepEqual(old.Trainers, newMaster.Trainers) || !reflect.DeepEqual(old.Courses, newMaster.Courses) {
		t.Fatal("unrelated masters changed")
	}
	week := WeekStart(time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC))
	fixtures := []struct {
		master          Master
		version, digest string
	}{
		{old, LegacyScheduleVersion, "27d7911346fcfae7e91055840b1fb448dcde4e11a190fd18424b8c3a208a0847"},
		{old, OptimizedScheduleVersion, "19f53507a5b53d380ec5c2c5436a0bb397f47c42f594163061f255ef00c89311"},
		{newMaster, V9ScheduleVersion, "2a88a356b88762e245fc8eef70146638664d149d1f7450bfe9e1c7f1dde3f023"},
	}
	for _, f := range fixtures {
		got, err := GenerateScheduleVersion(t.Context(), f.master, week, 81, nil, f.version, nil)
		if err != nil {
			t.Fatal(err)
		}
		assertV9Digest(t, got, f.digest)
	}
	if _, err := GenerateMasterVersion(1, "unknown"); err == nil {
		t.Fatal("unknown master version accepted")
	}
	if _, err := GenerateScheduleVersion(t.Context(), old, week, 1, nil, "unknown", nil); err == nil {
		t.Fatal("unknown schedule version accepted")
	}
}

func TestV9AbilityTriangleAndVersionBounds(t *testing.T) {
	for _, d := range []abilityTriangle{legacyD1Abilities, legacyD2Abilities, v9D1Abilities, v9D2Abilities} {
		if float64(d.total(0)) != d.low || float64(d.total(1)) != d.high ||
			float64(d.total((d.mode-d.low)/(d.high-d.low))) != d.mode {
			t.Fatalf("triangle endpoints diverged: %+v", d)
		}
	}
	m, err := GenerateMasterVersion(7301, V9MasterVersion)
	if err != nil {
		t.Fatal(err)
	}
	m.Horses[16].Abilities = [5]int{64, 64, 64, 64, 64}
	if err := ValidateMaster(m); err != nil {
		t.Fatal(err)
	}
	m.Version = LegacyMasterVersion
	if err := ValidateMaster(m); err == nil {
		t.Fatal("legacy validation accepted V9 overlap")
	}
	m.Version = V9MasterVersion
	m.Horses[16].Abilities[0]++
	if err := ValidateMaster(m); err == nil {
		t.Fatal("V9 validation accepted 321")
	}
}

func TestV9ShortlistAndFallback(t *testing.T) {
	horse := func(id, div, speed, apt int) Horse {
		return Horse{ID: id, Division: div, Sex: "female", Abilities: [5]int{speed, 40, 40, 40, 40}, Distance: [4]int{apt, 0, 0, 0}}
	}
	horses := []Horse{horse(6, 2, 60, 0), horse(5, 2, 60, 0), horse(4, 2, 59, 0), horse(3, 2, 58, 0), horse(2, 1, 100, 5), horse(1, 2, 100, -2)}
	if score := challengeScore(horses[0], 0); score != 4700 {
		t.Fatalf("weighted score = %d", score)
	}
	for _, tc := range []struct {
		n    int
		want [3]int
	}{
		{1, [3]int{6}}, {2, [3]int{5, 6}}, {3, [3]int{5, 6, 4}}, {6, [3]int{5, 6, 4}},
	} {
		if got := challengeShortlist(horses[:tc.n], 0, 0, nil); got != tc.want {
			t.Errorf("n=%d got %v want %v", tc.n, got, tc.want)
		}
	}
	week := WeekStart(time.Date(2027, 1, 4, 3, 0, 0, 0, time.UTC))
	first := Race{Start: week.Add(12*time.Hour + 30*time.Minute), Division: 1, Distance: 1200, Entries: []Entry{{HorseID: 3, Challenge: true}}}
	adjacent := Race{Start: NextRaceSlot(first.Start), Division: 2, Entries: []Entry{{HorseID: 4}}}
	m := Master{Horses: horses}
	s := Schedule{Version: SlotScheduleVersion, Week: week, Races: []Race{first, adjacent}}
	trace := ScheduleSearchTrace{}
	publishedCalendar(week, s.Version).reconcileChallenges(m, &s, nil, &trace)
	if !s.Races[0].Entries[0].Challenge {
		t.Fatal("adjacent-slot competitor not excluded")
	}
	s.Races[1].Start = first.Start.Add(24 * time.Hour)
	publishedCalendar(week, s.Version).reconcileChallenges(m, &s, nil, &trace)
	if s.Races[0].Entries[0].Challenge || s.Races[0].ChallengeFallback != challengeFinalFallback || trace.ChallengeInvalidated != 1 {
		t.Fatal("no fallback after final shortlist changed")
	}
}

func TestV9MixedHistoryAndFinalSelection(t *testing.T) {
	m, err := GenerateMasterVersion(7301, V9MasterVersion)
	if err != nil {
		t.Fatal(err)
	}
	week := WeekStart(time.Date(2027, 1, 4, 3, 0, 0, 0, time.UTC))
	var history []Schedule
	for i, version := range []string{LegacyScheduleVersion, OptimizedScheduleVersion, V9ScheduleVersion, V9ScheduleVersion} {
		date := week.AddDate(0, 0, 7*i)
		trace := ScheduleSearchTrace{}
		s, err := GenerateScheduleVersion(t.Context(), m, date, int64(91+i), history, version, &trace)
		if err != nil {
			t.Fatal(err)
		}
		plain, err := GenerateScheduleVersion(t.Context(), m, date, int64(91+i), history, version, nil)
		if err != nil || !reflect.DeepEqual(plain, s) {
			t.Fatalf("version %s trace changed selection: %v", version, err)
		}
		if version == V9ScheduleVersion {
			if trace.ChallengeFinal == 0 || trace.ChallengeFinal != len(challengeIDs(s)) || trace.ChallengeBeforeOptimization != trace.ChallengeFinal {
				t.Fatalf("invalid selection trace %+v", trace)
			}
		}
		history = append(history, s)
	}
	race := Race{Start: week.Add(12 * time.Hour), Division: 2, CourseID: 1, Distance: 1600, FilliesOnly: true}
	for _, version := range []string{LegacyScheduleVersion, V9ScheduleVersion, SlotScheduleVersion} {
		entries, _ := publishedCalendar(week, version).selectEntriesExcluding(m, race, nil, nil, rand.New(rand.NewSource(8)), true, 0, nil, version)
		for _, e := range entries {
			h := m.Horses[e.HorseID-1]
			if e.Challenge || h.Division != 2 || h.Sex != "female" {
				t.Fatal("DIV.2 or sex eligibility changed")
			}
		}
	}
}
