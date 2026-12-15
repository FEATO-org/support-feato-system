package racing

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"testing"
	"time"
)

// #106 の候補を公開版レジストリ・DB・サーバから切り離す。
// 4 は比較用の既存規則で、test-106-* は実験ファイルでのみ有効。
const (
	preview5 = "test-106-R01"
	preview6 = "test-106-R02"
	preview7 = "test-106-R03"
)

func extended(version string) bool {
	return version == preview5 || version == preview6 || version == preview7
}

func previewPlan(week time.Time, version string) (scheduleCalendar, error) {
	if !week.Equal(WeekStart(week)) {
		return scheduleCalendar{}, fmt.Errorf("not a JST Monday")
	}
	week = week.In(jst)
	if supportedScheduleVersion(version) {
		return publishedCalendar(week, version), nil
	}
	if !extended(version) {
		return scheduleCalendar{}, fmt.Errorf("unknown experiment %q", version)
	}
	// 比較群を混ぜない。各群でDIV.1枠数を固定するが、枠の曜日と時刻は抽選する。
	n := map[string]int{preview5: 5, preview6: 6, preview7: 7}[version]
	c := scheduleCalendar{d1Target: n, d1Min: n, d1Max: n}
	for day := range 7 {
		d := week.AddDate(0, 0, day)
		c.starts = append(c.starts, d.Add(12*time.Hour+30*time.Minute))
		if day >= 4 {
			c.starts = append(c.starts, d.Add(18*time.Hour))
		}
		c.starts = append(c.starts, d.Add(21*time.Hour))
	}
	c.conflicts = extendedConflict
	return c, nil
}

// 前後どちらを先に編成しても同じ。同日判定と二種類の経過時間は独立。
func extendedConflict(a, b Race) bool {
	x, y := a.plannedStart(), b.plannedStart()
	return sameDate(x, y) || sameDate(a.Start, b.Start) ||
		x.Sub(y).Abs() < 23*time.Hour || a.Start.Sub(b.Start).Abs() < 23*time.Hour
}

// 異版境界だけ両側の規則を要求。旧版内は従来どおり再生する。
func previewConflict(a, b Race, va, vb string) bool {
	if !extended(va) && !supportedScheduleVersion(va) || !extended(vb) && !supportedScheduleVersion(vb) {
		return true
	}
	if a.Cancelled || b.Cancelled {
		return false
	}
	if !extended(va) && !extended(vb) {
		return scheduleRestConflict(a, b, vb)
	}
	return extendedConflict(a, b) ||
		!extended(va) && scheduleRestConflict(a, b, va) ||
		!extended(vb) && scheduleRestConflict(a, b, vb)
}

func previewWeek(ctx context.Context, m Master, week time.Time, seed int64, version string, history []Schedule) (Schedule, error) {
	c, err := previewPlan(week, version)
	if err != nil {
		return Schedule{}, err
	}
	// 生成器ではS1・探索を含む版4を再利用。旧週そのものを書き換えない。
	past := append([]Schedule(nil), history...)
	for i, old := range history {
		plan, err := previewPlan(old.Week, old.Version)
		if err != nil || len(old.Races) != len(plan.starts) || !old.Week.Before(week) ||
			i > 0 && !old.Week.Equal(history[i-1].Week.AddDate(0, 0, 7)) {
			return Schedule{}, fmt.Errorf("invalid saved week %d", i)
		}
		for j, r := range old.Races {
			next := old.Week.AddDate(0, 0, 7).Add(12*time.Hour + 30*time.Minute)
			if j+1 < len(plan.starts) {
				next = plan.starts[j+1]
			}
			if !r.plannedStart().Equal(plan.starts[j]) || r.Start.Before(r.plannedStart()) || !r.Start.Before(next) ||
				r.Cancelled && len(r.Entries) > 0 {
				return Schedule{}, fmt.Errorf("inconsistent slot %d/%d", i, j+1)
			}
		}
		if extended(old.Version) {
			past[i].Version = SlotScheduleVersion
		}
	}
	if len(history) > 0 {
		previous := history[len(history)-1]
		if !previous.Week.AddDate(0, 0, 7).Equal(week) {
			return Schedule{}, fmt.Errorf("missing previous week")
		}
		if previous.Version != version {
			// 隣接週だけが間隔違反になり得る。履歴の版は予定日時の側で判定する。
			v := func(r Race) string {
				if r.plannedStart().Before(week) {
					return previous.Version
				}
				return version
			}
			c.conflicts = func(a, b Race) bool { return previewConflict(a, b, v(a), v(b)) }
		}
	}
	if version == SlotScheduleVersion && (len(history) == 0 || history[len(history)-1].Version == version) {
		return GenerateScheduleVersion(ctx, m, week, seed, past, version, nil)
	}
	if !extended(version) && version != SlotScheduleVersion {
		return Schedule{}, fmt.Errorf("historical profile is read-only")
	}
	s, err := c.generate(ctx, m, week, seed, past, SlotScheduleVersion, nil)
	if err != nil {
		return Schedule{}, err
	}
	if err := c.validate(m, s, past); err != nil {
		return Schedule{}, err
	}
	s.Version = version
	return s, nil
}

var (
	output106 = flag.String("profile-out", "", "exclusive synthetic schedule file (.jsonl.gz)")
	seed106   = flag.Int64("profile-seed", 7301, "master seed")
	weeks106  = flag.Int("profile-weeks", 52, "weeks")
	group106  = flag.String("profile-group", "R00", "R00/R01/R02/R03")
)

// 検証の第1段階。1行=1週。長期計算の成果を経済・診断の再生で共有する。
func TestGenerateWeeklyProfile(t *testing.T) {
	if *output106 == "" {
		t.Skip("explicit -profile-out required")
	}
	v := map[string]string{"R00": SlotScheduleVersion, "R01": preview5, "R02": preview6, "R03": preview7}[*group106]
	if v == "" || *weeks106 < 1 || *weeks106 > 520 {
		t.Fatal("invalid simulation parameters")
	}
	master, err := GenerateMasterVersion(*seed106, V9MasterVersion)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(*output106, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z := gzip.NewWriter(f)
	enc := json.NewEncoder(z)
	rng := rand.New(rand.NewSource(*seed106))
	start := time.Date(2027, 1, 4, 0, 0, 0, 0, jst)
	var history []Schedule
	for i := range *weeks106 {
		s, err := previewWeek(t.Context(), master, start.AddDate(0, 0, i*7), rng.Int63(), v, history)
		if err != nil {
			t.Fatalf("seed %d week %d: %v", *seed106, i+1, err)
		}
		if err := enc.Encode(s); err != nil {
			t.Fatal(err)
		}
		history = append(history, s)
		if len(history) > 8 {
			history = history[1:]
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Sync(); err != nil {
		t.Fatal(err)
	}
}

// cd79b16で、今回の変更前に採取した版別の年跨ぎ3週の全JSON。
func TestPublishedCalendarGolden(t *testing.T) {
	m, err := GenerateMasterVersion(7301, V9MasterVersion)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 28, 0, 0, 0, 0, jst)
	for version, want := range map[string]string{
		"1": "650bae67c648e0d919388e87a1cb4869d97040b5991b317d212373ce0083bb37",
		"2": "c7ec6b21e95a1e9e1dcef5bbfbc3151d2aa0f957da9cfce449896c09902c5245",
		"3": "123f4d54f061713a3e6fcf083f61eafbfbee82ab4e056750c0330d45de78f9c6",
		"4": "36e254a77b0c767628b81380e1e04dd951a06415bb4b4716af402a1ceaed846d",
	} {
		hash := sha256.New()
		var history []Schedule
		for i := range 3 {
			s, err := GenerateScheduleVersion(t.Context(), m, start.AddDate(0, 0, 7*i), int64(83+i), history, version, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.NewEncoder(hash).Encode(s); err != nil {
				t.Fatal(err)
			}
			history = append(history, s)
		}
		if got := fmt.Sprintf("%x", hash.Sum(nil)); got != want {
			t.Errorf("schedule %s changed: %s", version, got)
		}
	}
}
