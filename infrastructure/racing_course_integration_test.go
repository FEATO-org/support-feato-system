package infrastructure

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

func TestRacingCourseGuideMariaDB(t *testing.T) {
	db := p5Database(t, "SFS_RACING_COURSE_TEST_DSN")
	ctx := t.Context()
	master, err := racing.GenerateMaster(7301)
	if err != nil {
		t.Fatal(err)
	}
	marshal := func(v any) string {
		t.Helper()
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO racing_master (id,generation_version,generation_seed,snapshot) VALUES (1,?,?,?)`,
		master.Version, master.Seed, marshal(master))
	week := time.Date(2026, 12, 7, 0, 0, 0, 0, usecase.RacingJST())
	saveWeek := func(at time.Time, races ...racing.Race) {
		t.Helper()
		schedule := racing.Schedule{Version: racing.SlotScheduleVersion, Week: at, Races: races}
		exec(`INSERT INTO racing_schedules (week_start,master_id,generation_version,generation_seed,snapshot)
			VALUES (?,1,?,1,?)`, at.Format("2006-01-02"), schedule.Version, marshal(schedule))
	}
	frozenRace := racing.Race{Start: week.Add(12 * time.Hour), CourseID: 1, Distance: 1800, Going: "heavy"}
	saveWeek(week, frozenRace, racing.Race{CourseID: 2, Distance: 3600, Going: "good"})
	saveWeek(week.AddDate(0, 0, 7), racing.Race{CourseID: 6, Distance: 3200}, racing.Race{CourseID: 99})

	// The historical fixture intentionally differs from today's valid catalog.
	archivedCourse := master.Courses[0]
	archivedCourse.Name, archivedCourse.Straight = "保存済み連邦競馬場", 525
	input := racing.EngineInput{RaceID: "2026-12-07/01", Race: frozenRace, Course: archivedCourse}
	frozen := marshal(financeFrozen{MasterVersion: master.Version, Input: &input})
	exec(`INSERT INTO racing_finance_races
		(id,week_start,slot,scheduled_us,actual_start_us,settled_us,state,schedule_version,frozen,result,cancellation_reason)
		VALUES ('2026-12-07/01','2026-12-07',1,?,0,0,'Cancelled',?,?,NULL,'fixture')`,
		frozenRace.Start.UnixMicro(), racing.SlotScheduleVersion, frozen)

	read := usecase.NewRacingRead(NewRacingReadRepository(db))
	courses, err := read.Courses(ctx)
	if err != nil || len(courses) != 6 {
		t.Fatalf("catalog = %v, %v", courses, err)
	}
	for i, got := range courses {
		want := master.Courses[i]
		if got.ID != want.ID || got.Name != want.Name || got.Direction != want.Direction || got.Surface != "芝" ||
			got.Straight != want.Straight || got.Corner != want.Corner || got.Slope != want.Slope ||
			!reflect.DeepEqual(got.Distances, want.Distances) {
			t.Fatalf("course %d differs from master: %+v", want.ID, got)
		}
	}
	for _, tc := range []struct {
		raceID             string
		courseID, straight int
		distance           int
		frozen, differs    bool
	}{
		{"2026-12-07/01", 1, 525, 1800, true, true},
		{"2026-12-07/02", 2, 400, 3600, false, false},
		{"2026-12-14/01", 6, 450, 3200, false, false},
	} {
		got, err := read.CourseForRace(ctx, tc.raceID)
		if err != nil || got.RaceID != tc.raceID || got.Course.ID != tc.courseID || got.Course.Straight != tc.straight ||
			got.Distance != tc.distance || got.Frozen != tc.frozen || got.DiffersFromCurrent != tc.differs {
			t.Fatalf("race %s: %+v, %v", tc.raceID, got, err)
		}
		if tc.frozen && (got.Going != frozenRace.Going || got.Course.Name != archivedCourse.Name) {
			t.Fatalf("frozen course details were replaced: %+v", got)
		}
	}
	for _, id := range []string{"2026-12-14/02", "2026-12-21/01"} {
		if _, err := read.CourseForRace(ctx, id); !errors.Is(err, usecase.ErrFinanceMissing) {
			t.Fatalf("missing course or race %s: %v", id, err)
		}
	}
	var stored string
	if err := db.QueryRowContext(ctx, `SELECT frozen FROM racing_finance_races WHERE id='2026-12-07/01'`).Scan(&stored); err != nil || stored != frozen {
		t.Fatalf("stored course snapshot changed: %v", err)
	}
}
