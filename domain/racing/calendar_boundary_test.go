package racing

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestAnnualDistribution(t *testing.T) {
	book := annualCatalog(t)
	var bands [4][4]int
	var venues [4][6]int
	var left, d1 [4]int
	for week := 1; week <= 52; week++ {
		seen := [4]bool{}
		for _, x := range book[week] {
			grade := int(x.Grade[1] - '0')
			if seen[grade] || x.Week != week {
				t.Fatalf("duplicate grade in week %d", week)
			}
			seen[grade] = true
			venues[grade][x.Course-1]++
			bands[grade][DistanceGroup(x.Distance)]++
			if Courses()[x.Course-1].Direction == "left" {
				left[(week-1)/13]++
			}
			if x.Grade == "G3" && x.Division == 1 {
				d1[(week-1)/13]++
			}
		}
		if !seen[3] {
			t.Fatalf("missing G3 in week %d", week)
		}
	}
	if bands != [4][4]int{{}, {3, 3, 4, 2}, {6, 6, 7, 5}, {13, 13, 16, 10}} ||
		venues != [4][6]int{{}, {2, 2, 2, 2, 2, 2}, {4, 4, 4, 4, 4, 4}, {9, 9, 9, 9, 8, 8}} ||
		left != [4]int{11, 11, 11, 11} || d1 != [4]int{4, 4, 4, 4} {
		t.Fatalf("unexpected mix: %v %v %v %v", bands, venues, left, d1)
	}
	if len(book[53]) != 1 || book[53][0].Grade != "G3" || book[53][0].Division != 2 {
		t.Fatal("week 53 must have its own G3")
	}
}

// 曜日の並びが一巡する400年で、月・週・前後半と枠の同時充足を確認する。
func TestAnnualGregorianCycle(t *testing.T) {
	book := annualCatalog(t)
	rng := rand.New(rand.NewSource(91))
	longYears := 0
	for year := 2000; year < 2400; year++ {
		monday := WeekStart(time.Date(year, 1, 4, 0, 0, 0, 0, jst))
		_, n := time.Date(year, 12, 28, 0, 0, 0, 0, jst).ISOWeek()
		if n == 53 {
			longYears++
		}
		var months [13][3]int
		for w := 1; w <= n; w++ {
			c := publishedCalendar(monday, SlotScheduleVersion)
			races, order, ok := assignAnnualSlots(c, book[w], 0, rng)
			if !ok || len(order) != 14 {
				t.Fatalf("no slots %d-W%02d", year, w)
			}
			for j, x := range book[w] {
				r := races[order[j]]
				if !x.allows(r.Start) || r.Start.Year() != year || x.Name != r.Name {
					t.Fatalf("wrong assignment: %v", r)
				}
				switch r.Grade {
				case "G1":
					months[r.Start.Month()][0]++
				case "G2":
					half := 1
					if r.Start.Day() >= 15 {
						half = 2
					}
					months[r.Start.Month()][half]++
				}
			}
			monday = monday.AddDate(0, 0, 7)
		}
		for month := 1; month <= 12; month++ {
			if months[month] != [3]int{1, 1, 1} {
				t.Fatalf("month cadence: %d/%d %v", year, month, months[month])
			}
		}
	}
	if longYears != 71 {
		t.Fatalf("unexpected long years: %d", longYears)
	}
}

func TestAnnualLegacyDisplayAndMixedReplay(t *testing.T) {
	m, err := GenerateMasterVersion(7301, V9MasterVersion)
	if err != nil {
		t.Fatal(err)
	}
	book := annualCatalog(t)
	week := time.Date(2026, 12, 28, 0, 0, 0, 0, jst)
	old, err := GenerateScheduleVersion(t.Context(), m, week.AddDate(0, 0, -7), 17, nil, SlotScheduleVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, _ := json.Marshal(old)
	for i, r := range old.Races {
		got := annualLabel(r, i+1, m.Courses[r.CourseID-1])
		if got == "" || r.Name != "" && got != r.Name {
			t.Fatal("legacy display changed")
		}
	}
	if annualLabel(Race{}, 14, m.Courses[0]) != "連邦競馬場 第2競走" ||
		annualLabel(Race{Grade: "G1"}, 1, m.Courses[0]) != "G1（名称不明）" {
		t.Fatal("ambiguous fallback")
	}
	const version = "test-91-B"
	trial, err := book.build(t.Context(), m, week, 18, version, []Schedule{old})
	if err != nil || !slices.Contains(trial.SeriesIDs[:], "FRA-353") {
		t.Fatalf("missing W53: %v", err)
	}
	if SupportsScheduleVersion(version) || ValidateSchedule(m, trial.Schedule, nil) == nil {
		t.Fatal("trial accepted by live validator")
	}
	if _, err := GenerateScheduleVersion(t.Context(), m, week, 18, nil, version, nil); err == nil {
		t.Fatal("published trial")
	}
	if got, _ := json.Marshal(old); string(snapshot) != string(got) {
		t.Fatal("legacy snapshot mutated")
	}
	raw, _ := json.Marshal(trial)
	var restored annualWeek
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	if err := book.check(m, restored, []Schedule{old}); err != nil {
		t.Fatal(err)
	}
	// 再起動後、短縮前半と重賞中止は空枠にする。日曜夜発走が月曜にずれた場合も同日再出走禁止。
	history := restored.Schedule
	history.Races = slices.Clone(history.Races)
	for i, r := range history.Races {
		if i < 2 || r.Grade != "" {
			history.Races[i].Cancelled = true
			history.Races[i].Entries = nil
		}
	}
	last := &history.Races[13]
	if last.Cancelled {
		t.Fatal("fixture needs a Sunday start")
	}
	last.ScheduledStart = last.Start
	last.Start = week.AddDate(0, 0, 7).Add(time.Hour)
	hist, _ := json.Marshal(history)
	var wg sync.WaitGroup
	var generated [2]annualWeek
	for i := range generated {
		wg.Go(func() {
			w, err := book.build(t.Context(), m, week.AddDate(0, 0, 7), 19, version, []Schedule{history})
			if err != nil {
				t.Error(err)
			}
			generated[i] = w
		})
	}
	wg.Wait()
	if !reflect.DeepEqual(generated[0], generated[1]) || slices.Contains(generated[0].SeriesIDs[:], "FRA-353") {
		t.Fatal("retry changed result or replayed missing race")
	}
	if got, _ := json.Marshal(history); string(hist) != string(got) {
		t.Fatal("history mutated")
	}
	if t.Failed() {
		return
	}
	for _, e := range last.Entries {
		for _, r := range generated[0].Races[:2] {
			if slices.ContainsFunc(r.Entries, func(x Entry) bool { return x.HorseID == e.HorseID }) {
				t.Fatal("same-day double start")
			}
		}
	}
}

func TestAnnualFailClosed(t *testing.T) {
	book := annualCatalog(t)
	m, err := GenerateMasterVersion(7301, V9MasterVersion)
	if err != nil {
		t.Fatal(err)
	}
	week := time.Date(2027, 1, 4, 0, 0, 0, 0, jst)
	const version = "test-91-A"
	w, err := book.build(t.Context(), m, week, 23, version, nil)
	if err != nil {
		t.Fatal(err)
	}
	slot := slices.Index(w.SeriesIDs[:], "FRA-201")
	if slot < 0 {
		t.Fatal("missing G2")
	}
	for _, mutate := range []func(*annualWeek){
		func(x *annualWeek) { x.CalendarSHA = "other" },
		func(x *annualWeek) { x.SeriesIDs[slot] = "FRA-202" },
		func(x *annualWeek) { x.Races[slot].Name = "暁杯" },
		func(x *annualWeek) { x.Races[slot].Distance = 2000 },
		func(x *annualWeek) { x.Races[slot].CourseID = 1 },
		func(x *annualWeek) { x.Races[slot].FilliesOnly = true },
		func(x *annualWeek) { x.Races[slot].Grade = "" },
	} {
		bad := w
		bad.Races = slices.Clone(w.Races)
		mutate(&bad)
		if err := book.check(m, bad, nil); err == nil {
			t.Fatal("inconsistent snapshot accepted")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := book.build(ctx, m, week, 23, version, nil); !errors.Is(err, context.Canceled) {
		t.Fatal("did not abort")
	}
	book[1][0].Distance = 9999
	if _, err := book.build(t.Context(), m, week, 23, version, nil); err == nil {
		t.Fatal("silently replaced an unavailable distance")
	}
}
