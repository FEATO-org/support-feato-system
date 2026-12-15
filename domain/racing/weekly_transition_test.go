package racing

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

// あくまで検証用の発走可否モデル。FinanceのStartを置き換えない。
// 直近実績のほか後続の全確定枠を調べ、後続が遅れることは期待しない。
type previewStart struct {
	Race
	version string
}

func (s previewStart) safe(next time.Time, previous, following []previewStart) bool {
	if s.Cancelled || s.Start.Before(s.plannedStart()) || !s.Start.Before(next) ||
		!extended(s.version) && !supportedScheduleVersion(s.version) {
		return false
	}
	overlaps := func(other Race) bool {
		if other.Cancelled {
			return false
		}
		for _, a := range s.Entries {
			if slices.ContainsFunc(other.Entries, func(b Entry) bool { return a.HorseID == b.HorseID }) {
				return true
			}
		}
		return false
	}
	for _, p := range previous {
		if overlaps(p.Race) && (!s.Start.After(p.Start) || previewConflict(p.Race, s.Race, p.version, s.version)) {
			return false
		}
	}
	for _, f := range following {
		f.Start = f.plannedStart()
		if overlaps(f.Race) && (!s.Start.Before(f.Start) || previewConflict(s.Race, f.Race, s.version, f.version)) {
			return false
		}
	}
	return true
}

func TestWeeklyProfileRest(t *testing.T) {
	fri := time.Date(2027, 1, 8, 0, 0, 0, 0, jst)
	race := func(h int) Race {
		return Race{Start: fri.Add(time.Duration(h) * time.Hour), Entries: []Entry{{HorseID: 5}}}
	}
	late := func(h int, d time.Duration) Race {
		r := race(h)
		r.ScheduledStart = r.Start
		r.Start = r.Start.Add(d)
		return r
	}
	satLunch := race(36)
	satLunch.Start = satLunch.Start.Add(30 * time.Minute)
	for _, tc := range []struct {
		a, b     Race
		excluded bool
	}{
		{race(18), satLunch, true}, {race(18), race(42), false}, {race(21), race(42), true},
		{late(21, 30*time.Minute), race(45), false},
		{late(21, time.Hour-time.Microsecond), race(45), false},
		{late(21, time.Hour), race(45), false},
		{late(21, time.Hour+time.Microsecond), race(45), true},
		// 予定だけが23時間未満でも救済しない。
		{race(21), late(42, 3*time.Hour), true},
		{race(0), race(23), true}, // 23hでも同一JST日
	} {
		if extendedConflict(tc.a, tc.b) != tc.excluded || extendedConflict(tc.b, tc.a) != tc.excluded {
			t.Errorf("invalid pair %+v -> %+v", tc.a, tc.b)
		}
	}
	a, b := late(21, time.Hour), race(45)
	if scheduleRestConflict(a, b, SlotScheduleVersion) || !previewConflict(a, b, V9ScheduleVersion, preview6) ||
		!previewConflict(a, b, preview6, V9ScheduleVersion) || previewConflict(a, b, preview6, SlotScheduleVersion) {
		t.Fatal("did not preserve stricter old versions")
	}
	prev := a.Start.UTC()
	for seed := range 32 {
		got, err := DrawSlotCondition(b.Start.UTC(), &prev, nil, int64(seed))
		want, err2 := DrawCondition(b.Start.Add(time.Hour), &prev, nil, int64(seed))
		if err != nil || err2 != nil || got != want {
			t.Fatal("short slot condition changed")
		}
	}
	if _, err := ClassifyRest(b.Start, &prev); err == nil {
		t.Fatal("legacy classifier accepted <24h")
	}
}

func TestWeeklyProfileDelayedStart(t *testing.T) {
	fri := time.Date(2027, 1, 8, 18, 0, 0, 0, jst)
	a := previewStart{Race{ScheduledStart: fri, Start: fri.Add(time.Hour), Entries: []Entry{{HorseID: 5}}}, preview6}
	b := previewStart{Race{Start: fri.Add(24 * time.Hour), Entries: []Entry{{HorseID: 5}}}, preview6}
	deadline := fri.Add(3 * time.Hour)
	if !a.safe(deadline, nil, []previewStart{b}) || !b.safe(deadline.AddDate(0, 0, 1), []previewStart{a}, nil) {
		t.Fatal("rejected exact 23h")
	}
	a.Start = a.Start.Add(time.Microsecond)
	if a.safe(deadline, nil, []previewStart{b}) || b.safe(deadline.AddDate(0, 0, 1), []previewStart{a}, nil) {
		t.Fatal("accepted 23h minus one microsecond")
	}
	b.Cancelled = true
	if !a.safe(deadline, nil, []previewStart{b}) {
		t.Fatal("cancelled start consumed interval")
	}
	a.Start = deadline
	if a.safe(deadline, nil, nil) {
		t.Fatal("started at next slot")
	}
}

func TestWeeklyProfileSwitch(t *testing.T) {
	start := time.Date(2026, 12, 21, 0, 0, 0, 0, jst)
	m, err := GenerateMasterVersion(7301, V9MasterVersion)
	if err != nil {
		t.Fatal(err)
	}
	var hist []Schedule
	for i, v := range []string{SlotScheduleVersion, preview6, SlotScheduleVersion, preview5, preview7} {
		prior, err := json.Marshal(hist)
		if err != nil {
			t.Fatal(err)
		}
		s, err := previewWeek(t.Context(), m, start.AddDate(0, 0, 7*i), int64(83+i), v, hist)
		if err != nil {
			t.Fatal(err)
		}
		after, err := json.Marshal(hist)
		if err != nil || string(after) != string(prior) {
			t.Fatal("reinterpreted saved week")
		}
		c, err := previewPlan(s.Week, v)
		if err != nil || s.Version != v || len(s.Races) != len(c.starts) {
			t.Fatal("profile mismatch")
		}
		if extended(v) {
			if SupportsScheduleVersion(v) || ValidateSchedule(m, s, nil) == nil {
				t.Fatal("preview escaped into production")
			}
			if _, err := GenerateScheduleVersion(t.Context(), m, s.Week, s.Seed, nil, v, nil); err == nil {
				t.Fatal("activated preview")
			}
			if _, err := GenerateScheduleVersion(t.Context(), m, s.Week.AddDate(0, 0, 7), s.Seed, []Schedule{s}, SlotScheduleVersion, nil); err == nil {
				t.Fatal("accepted preview history")
			}
		}
		if len(hist) > 0 {
			old := hist[len(hist)-1]
			for _, r := range s.Races {
				for _, prev := range old.Races {
					for _, e := range r.Entries {
						for _, a := range prev.Entries {
							if e.HorseID == a.HorseID && (r.Start.Sub(prev.Start) < 23*time.Hour || r.Start.Sub(prev.plannedStart()) < 23*time.Hour) {
								t.Fatal("mixed week conflict")
							}
						}
					}
				}
			}
		}
		// 日曜の実績を遅らせ、翌週で同じ馬が使われないことを検証。
		last := &s.Races[len(s.Races)-1]
		last.ScheduledStart = last.Start
		last.Start = last.Start.Add(time.Hour + time.Microsecond)
		hist = append(hist, s)
	}
	for _, bad := range []Schedule{
		{Week: start, Version: "unknown"}, {Week: start, Version: preview6, Races: hist[0].Races},
		{Week: start, Version: SlotScheduleVersion, Races: hist[1].Races},
	} {
		if _, err := previewWeek(t.Context(), m, start.AddDate(0, 0, 7), 83, preview6, []Schedule{bad}); err == nil {
			t.Fatal("bad history accepted")
		}
	}
}

func TestWeeklyProfileSundayAndShortWeek(t *testing.T) {
	week := time.Date(2026, 12, 28, 0, 0, 0, 0, jst)
	for _, v := range []string{SlotScheduleVersion, preview6} {
		c, err := previewPlan(week, v)
		if err != nil {
			t.Fatal(err)
		}
		starts := c.starts
		next := week.AddDate(0, 0, 7)
		// 1月1日を含む第53週。予約済みの全時刻・締切・リマインダを独立に照合。
		if _, iso := week.ISOWeek(); iso != 53 || !starts[len(starts)-1].Equal(next.Add(-3*time.Hour)) {
			t.Fatal("wrong final slot")
		}
		first := func(now time.Time) int {
			for i, at := range starts {
				if now.Before(at.Add(-5 * time.Minute)) {
					return i + 1
				}
			}
			return 0 // 翌管理週
		}
		for i, at := range starts {
			closeAt := at.Add(-5 * time.Minute)
			nextSlot := (i + 2) % (len(starts) + 1)
			if first(closeAt.Add(-time.Microsecond)) != i+1 || first(closeAt) != nextSlot {
				t.Fatal("short-week cutoff")
			}
			if at.Hour() == 22 {
				t.Fatal("retired 22:00 slot")
			}
			if at.Hour() == 18 && (closeAt.Format("15:04") != "17:55" || closeAt.Add(-30*time.Minute).Format("15:04") != "17:25") {
				t.Fatal("evening cutoff")
			}
		}
		if extended(v) {
			if len(starts) != 17 || starts[13].Weekday() != time.Saturday {
				t.Fatal("Saturday is not the final slot")
			}
			for i, slot := range []int{10, 13, 16} {
				at := starts[slot-1]
				if at.Hour() != 18 || at.Weekday() != []time.Weekday{time.Friday, time.Saturday, time.Sunday}[i] ||
					at.Sub(starts[slot-2])-10*time.Minute != 320*time.Minute || starts[slot].Sub(at)-10*time.Minute != 170*time.Minute {
					t.Fatal("weekend sales window")
				}
			}
		}
	}
}
