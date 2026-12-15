package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

type horseSnapshot struct {
	RacingReadSnapshot
	now            time.Time
	master, linked racing.Master
	schedule       racing.Schedule
	target         FinanceRace
	rows           []FinanceRace
	views, walks   int
}

func (s *horseSnapshot) View(_ context.Context, work func(RacingReadSnapshot) error) error {
	s.views++
	return work(s)
}
func (s *horseSnapshot) Now() time.Time                              { return s.now }
func (s *horseSnapshot) Master() (racing.Master, error)              { return s.master, nil }
func (s *horseSnapshot) MasterForWeek(string) (racing.Master, error) { return s.linked, nil }
func (s *horseSnapshot) Schedule(string) (racing.Schedule, error)    { return s.schedule, nil }
func (s *horseSnapshot) Race(id string) (FinanceRace, error) {
	if s.target.ID != id {
		return FinanceRace{}, ErrFinanceMissing
	}
	return s.target, nil
}
func (s *horseSnapshot) WalkRaces(p RacingPeriod, visit func(FinanceRace) error) error {
	s.walks++
	for _, r := range s.rows {
		if inTrialPeriod(p, r.Scheduled) {
			if err := visit(r); err != nil {
				return err
			}
		}
	}
	return nil
}

// Two tied short prices, a D2 challenger in DIV.1, and observations that
// intentionally disagree with the unpublishable start-phase/master styles.
func horseFixture(t *testing.T, id string, at time.Time, field, rank, style int, version string) FinanceRace {
	t.Helper()
	in := &racing.EngineInput{
		RaceID: id, Seed: 83017301, EngineVersion: "1", ConfigVersion: "2",
		Race:   racing.Race{Start: at, Name: "過去杯", CourseID: 1, Distance: 1400, Going: "soft", Division: 1, Grade: "G2"},
		Course: racing.Course{ID: 1, Name: "旧連邦", Direction: "left"},
	}
	result := &racing.EngineResult{RaceID: id, EngineVersion: "1", ConfigVersion: "2",
		Phases: []racing.EnginePhase{{Name: "start"}, {Name: "early"}}}
	odds := &racing.OddsSnapshot{Version: "1", RaceID: id}
	r := FinanceRace{ID: id, Input: in, Result: result, Odds: odds, Scheduled: at,
		OpenedAt: at.Add(-time.Hour), ActualStart: at, ResultReadyAt: at.Add(time.Second),
		State: ResultConfirmed, MasterVersion: "2", ResultID: "result:" + id}
	for i := 1; i <= field; i++ {
		h := racing.Horse{ID: i, Name: fmt.Sprintf("馬%d", i), Division: 2, TrainerID: 17, Sex: "female",
			StylePrimary: 3, Abilities: [5]int{45, 34, 55, 90, 70}}
		in.Entries = append(in.Entries, racing.EngineEntry{Number: i, Horse: h, Trainer: racing.Trainer{ID: 17, Name: "旧厩舎", Traits: []string{"private_trait"}}, Condition: 5})
		in.Race.Entries = append(in.Race.Entries, racing.Entry{Number: i, HorseID: i})
		r.Conditions = append(r.Conditions, FinanceCondition{HorseID: i, PreviousStart: at.Add(-72 * time.Hour), Seed: 83017301,
			Snapshot: racing.ConditionSnapshot{Version: "1", Comment: "当時のコメント", Condition: 5}})
		price := field * 9
		if i > 2 {
			price++
		}
		odds.Entries = append(odds.Entries, racing.OddsEntry{HorseID: i, Tenths: price, Rank: "B", Rating: 55, Probability: 1 / float64(field)})
		result.Phases[0].Horses = append(result.Phases[0].Horses, racing.EngineHorseState{HorseID: i, Style: 3})
		result.Phases[1].Horses = append(result.Phases[1].Horses, racing.EngineHorseState{HorseID: i, Style: style, Position: 55.827, Stamina: 92.8291})
		number := i
		if i == 1 {
			number = rank
		} else if i == rank {
			number = 1
		}
		result.Finish = append(result.Finish, racing.EngineFinish{HorseID: number, Number: number, Rank: i, GapDisplay: "クビ"})
	}
	var err error
	switch version {
	case "2":
		err = racing.FreezeStandardOdds(odds, racing.StandardSales{Place: true})
	case "3":
		err = racing.FreezeCertifiedOdds(odds, racing.StandardSales{Place: true}, racing.StandardProfileR2C)
	}
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func horseMaster() racing.Master {
	m := racing.Master{Trainers: []racing.Trainer{{ID: 17, Name: "現厩舎"}}, Courses: racing.Courses()}
	for i := 1; i <= 9; i++ {
		m.Horses = append(m.Horses, racing.Horse{ID: i, Name: fmt.Sprintf("現在%d", i), TrainerID: 17, Division: 1})
	}
	return m
}

func TestHorseRecordsPublicBatch(t *testing.T) {
	now := time.Date(2026, 12, 20, 9, 0, 0, 0, RacingJST())
	s := &horseSnapshot{now: now, master: horseMaster()}
	for i, tc := range []struct {
		field, rank, style int
		version            string
		distance           int
		going              string
	}{
		{4, 1, 0, "3", 1400, "good"}, {4, 2, 0, "2", 1600, "soft"}, {5, 3, 1, "3", 1800, "yielding"},
		{6, 4, 1, "3", 2000, "heavy"}, {7, 1, 2, "1", 2400, "good"}, {8, 3, 3, "3", 2500, "good"},
	} {
		r := horseFixture(t, FinanceRaceID("2026-12-07", 1+2*i), now.AddDate(0, 0, i-10), tc.field, tc.rank, tc.style, tc.version)
		r.Input.Race.Distance, r.Input.Race.Going = tc.distance, tc.going
		if i == 0 {
			r.State = Settled
			r.Input.ConfigVersion = "1"
			r.Result.ConfigVersion = "1"
		}
		if i == 1 {
			r.Input.Course.ID, r.Input.Race.CourseID, r.Input.Course.Name, r.Input.Course.Direction = 2, 2, "皇国", "right"
			r.Input.Race.Division = 2
			r.Conditions[0].PreviousStart = time.Time{}
		}
		if i == 4 {
			r.Conditions = nil
			r.Result.Phases = r.Result.Phases[:1]
		}
		s.rows = append(s.rows, r)
	}
	// Exclusion is all-or-nothing and independent of the order of rows.
	for i := 0; i < 8; i++ {
		bad := horseFixture(t, fmt.Sprintf("bad%d", i), now.Add(-time.Hour), 4, 1, 0, "1")
		switch i {
		case 0:
			bad.State = Cancelled
		case 1:
			bad.State = Refunded
		case 2:
			bad.PreActivationSkip = true
		case 3:
			bad.State = Running
		case 4:
			bad.Result.Finish[3].Rank = 3
		case 5:
			bad.Result.Finish[3].HorseID = 1
		case 6:
			bad.Input.Entries[2].Number = 1
		case 7:
			bad.Result.RaceID = "other"
		}
		s.rows = append(s.rows, bad)
	}
	s.rows = append(s.rows, s.rows[1])
	slices.Reverse(s.rows)
	read := NewRacingRead(s)
	b, err := read.HorseProfiles(t.Context(), "")
	if err != nil || len(b.Horses) != 9 || s.views != 1 || s.walks != 1 {
		t.Fatalf("batch %v views=%d walks=%d", err, s.views, s.walks)
	}
	p, _ := b.Horse(1)
	m := p.Total
	if p.Name != "現在1" || p.Division != 1 || p.Trainer != "現厩舎" || m.Starts != 6 || m.Wins != 2 || m.Seconds != 1 || m.Thirds != 2 || m.Others != 1 ||
		m.Grades["G2"] != 2 || m.PlaceStarts != 4 || m.PlaceHits != 2 || m.Generated != 0 {
		t.Fatalf("unexpected counters: %+v", m.RacingRecord)
	}
	rates := m.Rates()
	if *rates.Win != 2.0/6 || *rates.TopTwo != 0.5 || *rates.TopThree != 5.0/6 || *rates.Place != 0.5 {
		t.Fatal("rates must use independent integer counts")
	}
	if m.ByDistance[0].Starts != 1 || m.ByDistance[1].Starts != 2 || m.ByDistance[2].Starts != 2 || m.ByDistance[3].Starts != 1 ||
		m.ByMeters[1800].Thirds != 1 || m.ByGoing["good"].Starts != 3 || m.ByGoing["yielding"].Starts != 1 ||
		m.ByDirection["right"].Starts != 1 || m.ByDirection["left"].Starts != 5 || m.ByWeather[""].Starts != 6 ||
		m.ByCourse[2].Seconds != 1 || m.ByDivision[1].Starts != 5 || m.ByHorseDivision[2].Starts != 6 ||
		m.ByRest[racing.RestStandard].Starts != 4 || m.ByRest[racing.RestDebut].Starts != 1 || m.ByRest[""].Starts != 1 {
		t.Fatal("wrong independent bucket denominator")
	}
	if m.Styles.Observed != 5 || m.Styles.Counts != [4]int{2, 2, 0, 1} || !slices.Equal(m.Styles.Leaders(), []int{0, 1}) {
		t.Fatalf("observed styles %+v", m.Styles)
	}
	if len(p.Recent) != 5 || p.Recent[0].RaceID != "2026-12-07/11" || p.Recent[4].RaceID != "2026-12-07/03" ||
		p.Recent[0].OddsRank != 1 || p.Recent[0].Evaluation != "B" || p.Recent[0].Comment != "当時のコメント" ||
		p.Recent[0].Interval != 72*time.Hour || p.Recent[0].HorseDivision != 2 || p.Recent[0].Trainer != "旧厩舎" ||
		p.Recent[0].PlaceCutoff != 3 || p.Recent[1].PlaceCutoff != 0 || p.Recent[1].ObservedStyle != nil || p.Recent[4].PlaceCutoff != 2 {
		t.Fatalf("recent starts %+v", p.Recent)
	}
	third, _ := b.Horse(3)
	if third.Recent[0].OddsRank != 3 {
		t.Fatal("odds tied ranks must be 1,1,3")
	}
	empty, _ := b.Horse(9)
	if empty.Total.Rates().Win != nil || empty.Total.Rates().Place != nil || empty.Total.Styles.Leaders() != nil {
		t.Fatal("missing denominator treated as zero")
	}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{"Seed", "83017301", "Abilities", "StylePrimary", "Condition", "Traits", "private_trait", "Rating", "Probability", "Position", "Stamina", "55.827", "92.8291", "Certificate", "User", "Price", "Outcome", "Settlement"} {
		if strings.Contains(string(raw), fragment) {
			t.Fatalf("private datum %s", fragment)
		}
	}
	ranked, err := read.RacingRanking(t.Context(), false)
	if err != nil || len(ranked) != 4 || ranked[0].Starts != 6 {
		t.Fatalf("horse ranking %+v %v", ranked, err)
	}
	trainer, err := read.Profile(t.Context(), 17, true)
	if err != nil || trainer.Total.Starts != 34 || trainer.Total.Wins != 6 {
		t.Fatalf("trainer ranking %+v %v", trainer.Total.RacingRecord, err)
	}
}

func TestHorseAsOfLateResultsAndChangedMaster(t *testing.T) {
	const id = "2026-12-14/01"
	open := time.Date(2026, 12, 14, 9, 0, 0, 0, RacingJST())
	week := racing.WeekStart(open)
	from := week.AddDate(0, 0, -21)
	s := &horseSnapshot{master: horseMaster(), now: open.AddDate(0, 0, 8)}
	s.target = horseFixture(t, id, open.Add(time.Hour), 8, 1, 1, "3")
	s.target.Input.Entries[0].Horse.Name = "発売時の馬"
	s.target.Input.Entries[0].Trainer.Name = "発売時の担当"
	s.target.ActualStart = s.target.ActualStart.Add(5 * time.Hour)
	s.target.ResultReadyAt = s.target.ActualStart.Add(time.Minute)
	s.target.SettledAt = s.target.ResultReadyAt.Add(time.Minute)
	s.target.State = Settled
	slices.Reverse(s.target.Input.Entries)
	s.rows = []FinanceRace{
		horseFixture(t, "before", from.Add(-time.Microsecond), 4, 2, 3, "1"),
		horseFixture(t, "from", from, 4, 3, 2, "1"),
		horseFixture(t, "confirmed", open.Add(-3*time.Hour), 4, 1, 2, "1"),
		horseFixture(t, "late", open.Add(-2*time.Hour), 4, 1, 1, "1"),
		horseFixture(t, "unknown", open.Add(-time.Hour), 4, 1, 1, "1"),
		s.target,
		horseFixture(t, "future", s.now.AddDate(0, 0, 8), 4, 1, 1, "1"),
	}
	s.rows[2].ResultReadyAt = open
	s.rows[2].SettledAt = open.Add(2 * time.Hour)
	s.rows[2].State = Settled
	s.rows[3].ResultReadyAt = open.Add(time.Microsecond)
	s.rows[4].ResultReadyAt = time.Time{}
	read := NewRacingRead(s)
	b, err := read.HorseProfiles(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	h, _ := b.Horse(1)
	if len(b.Horses) != 8 || b.Horses[0].ID != 1 || b.Provisional || !b.AsOf.Equal(open) || !b.FourWeeks.From.Equal(from) ||
		b.MissingConfirmation != 1 || h.Name != "発売時の馬" || h.Trainer != "発売時の担当" || h.Target.Interval != 72*time.Hour ||
		h.Total.Starts != 3 || h.FourWeeks.Starts != 2 || h.Recent[0].RaceID != "confirmed" || h.Recent[0].Horse != "馬1" {
		t.Fatalf("as-of: %+v; summary: %+v", b.RacingAsOf, h.Total.RacingRecord)
	}
	s.now = s.now.AddDate(0, 0, 7)
	s.target.Result = nil
	s.target.ActualStart = time.Time{}
	s.master.Horses[0].Name = "後日の名前"
	again, err := read.HorseProfiles(t.Context(), id)
	if err != nil || !reflect.DeepEqual(again, b) {
		t.Fatal("historical comparison changed after opening")
	}
	current, err := read.Profile(t.Context(), 1, false)
	if err != nil || current.Total.Starts != 6 || current.Name != "後日の名前" {
		t.Fatalf("current total=%d: %v", current.Total.Starts, err)
	}
	s.target.OpenedAt = time.Time{}
	if _, err = read.HorseProfiles(t.Context(), id); !errors.Is(err, ErrRacingOpeningUnknown) {
		t.Fatal("legacy opening inferred")
	}
	s.target.State = Cancelled
	if _, err = read.HorseProfiles(t.Context(), id); !errors.Is(err, ErrRacingCancelled) {
		t.Fatal("cancelled race selected")
	}

	s.schedule = racing.Schedule{Week: week, Races: []racing.Race{s.target.Input.Race}}
	s.linked = horseMaster()
	s.linked.Horses[0].Name = "番組の名前"
	s.target = FinanceRace{}
	if _, err = read.HorseProfiles(t.Context(), id); !errors.Is(err, ErrRacingOpeningUnknown) {
		t.Fatal("a past race with no opening was treated as upcoming")
	}
	s.now = open.Add(-time.Hour)
	b, err = read.HorseProfiles(t.Context(), id)
	h, _ = b.Horse(1)
	if err != nil || !b.Provisional || !b.AsOf.Equal(s.now) || h.Name != "番組の名前" ||
		h.Target.OddsTenths != 0 || h.Target.Comment != "" || h.Target.Rest != "" || h.Total.Starts != 2 {
		t.Fatalf("unopened: %v %+v", err, b.RacingAsOf)
	}
}

func TestHorseUnknownObservationsAndRestBoundaries(t *testing.T) {
	start := time.Date(2026, 12, 20, 12, 0, 0, 0, RacingJST())
	for _, tc := range []struct {
		elapsed time.Duration
		want    racing.RestInterval
	}{
		{-1, ""}, {time.Hour, ""}, {23 * time.Hour, racing.RestShort}, {24 * time.Hour, racing.RestShort},
		{48*time.Hour - time.Nanosecond, racing.RestShort}, {48 * time.Hour, racing.RestStandard},
		{120 * time.Hour, racing.RestStandard}, {120*time.Hour + 1, racing.RestMedium},
		{168 * time.Hour, racing.RestMedium}, {168*time.Hour + 1, racing.RestLong},
		{336 * time.Hour, racing.RestLong}, {336*time.Hour + 1, racing.RestExtended},
	} {
		got, _ := racingRest(start, start, FinanceCondition{PreviousStart: start.Add(-tc.elapsed), Snapshot: racing.ConditionSnapshot{Version: "1"}})
		if got != tc.want {
			t.Errorf("rest %s: %s", tc.elapsed, got)
		}
	}
	r := horseFixture(t, "old", start, 5, 1, 0, "3")
	r.Result.EngineVersion, r.Input.EngineVersion = "unmapped", "unmapped"
	r.Conditions[0].Snapshot.Version = ""
	r.Odds.Standard.Rules[1].Places = 3 // saved digest no longer valid
	s := &horseSnapshot{now: start.Add(time.Hour), master: horseMaster(), rows: []FinanceRace{r}}
	p, err := NewRacingRead(s).Profile(t.Context(), 1, false)
	if err != nil || p.Total.Starts != 1 || p.Total.PlaceStarts != 0 || p.Total.Styles.Observed != 0 || p.Recent[0].Rest != "" ||
		p.Recent[0].OddsTenths != 0 || p.Recent[0].ObservedStyle != nil {
		t.Fatal("unverified data inferred")
	}
	r.ActualStart = time.Time{}
	s.rows[0] = r
	p, err = NewRacingRead(s).Profile(t.Context(), 1, false)
	if err != nil || p.Total.Starts != 1 || !p.Recent[0].ScheduledOnly || p.Recent[0].Rest != "" {
		t.Fatal("legacy scheduled timestamp was lost or mistaken for actual start")
	}
}

type horseHistoryStore struct {
	*horseSnapshot
	history []RacingHistoryRace
	calls   int
}

func (s *horseHistoryStore) View(_ context.Context, work func(RacingReadSnapshot) error) error {
	s.views++
	return work(s)
}
func (s *horseHistoryStore) WalkRacingHistory(visit func(RacingHistoryRace) error) error {
	s.calls++
	for _, r := range s.history {
		if err := visit(r); err != nil {
			return err
		}
	}
	return nil
}

func TestHorseOptionalHistoryAndImportBoundary(t *testing.T) {
	open := time.Date(2026, 12, 14, 9, 0, 0, 0, RacingJST())
	const id = "2026-12-14/01"
	s := &horseHistoryStore{horseSnapshot: &horseSnapshot{master: horseMaster(), now: open.Add(72 * time.Hour),
		target: horseFixture(t, id, open.Add(time.Hour), 4, 1, 1, "1"),
		rows:   []FinanceRace{horseFixture(t, "2026-12-07/13", open.Add(-time.Hour), 4, 1, 0, "1")}}}
	history := func(id string, start, imported time.Time) RacingHistoryRace {
		r := horseFixture(t, id, start, 4, 1, 1, "2")
		return RacingHistoryRace{ID: id, Start: start, ImportedAt: imported, Input: r.Input, Conditions: r.Conditions, Odds: r.Odds, Result: r.Result}
	}
	first := history("history:2026-01-05/01", open.AddDate(0, 0, -100), open)
	s.history = []RacingHistoryRace{
		first, first,
		history("history:duplicate", first.Start, open),
		history("history:later", open.AddDate(0, 0, -60), open.Add(time.Microsecond)),
		history("history:future", open.AddDate(0, 0, 30), open),
		history("history:unknown", open.AddDate(0, 0, -80), time.Time{}),
		history("2026-12-07/12", open.Add(-time.Hour*2), open),
		history("history:overlap", s.rows[0].ActualStart, open),
	}
	read := NewRacingRead(s)
	b, err := read.HorseProfiles(t.Context(), id)
	h, _ := b.Horse(1)
	if err != nil || s.calls != 1 || s.walks != 1 || s.views != 1 || h.Total.Starts != 2 || h.Total.Generated != 1 ||
		h.Total.PlaceStarts != 0 || h.FourWeeks.Starts != 1 || !h.Recent[1].Generated || h.Total.ByCourse[1].Generated != 1 {
		t.Fatal("double count, import after opening, or generated sale")
	}
	cur, err := read.Profile(t.Context(), 1, false)
	if err != nil || cur.Total.Generated != 2 || cur.Total.Starts != 3 {
		t.Fatal("later import excluded from current profile")
	}
	if _, err = read.HorseProfiles(t.Context(), first.ID); !errors.Is(err, ErrFinanceState) {
		t.Fatal("generated ID accepted as live race")
	}
}
