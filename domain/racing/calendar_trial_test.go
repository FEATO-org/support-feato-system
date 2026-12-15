package racing

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"math/rand"
	"os"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// #91 の候補。テストバイナリだけで扱い、版4の名前表や公開レジストリは触らない。
//
//go:embed testdata/calendar-91.csv
var annualCSV []byte

const annualSHA = "029d29ef3234e0a749841c97efa1983d6a01021e594c67cb27a0b48bef7abc6e"

type annualRace struct {
	ID, Name, Grade, Months          string
	Week, Course, Distance, Division int
}
type annualBook [54][]annualRace

type annualWeek struct {
	Schedule
	CalendarSHA string
	SeriesIDs   [14]string
}

func annualCatalog(t *testing.T) annualBook {
	t.Helper()
	var book annualBook
	canonical := bytes.ReplaceAll(annualCSV, []byte("\r\n"), []byte("\n"))
	if fmt.Sprintf("%x", sha256.Sum256(canonical)) != annualSHA {
		t.Fatal("unexpected calendar revision")
	}
	records, err := csv.NewReader(bytes.NewReader(annualCSV)).ReadAll()
	if err != nil || len(records) != 90 {
		t.Fatalf("invalid calendar %v", err)
	}
	ids, names := map[string]bool{}, map[string]bool{}
	for _, line := range records[1:] {
		number := func(i int) int {
			n, err := strconv.Atoi(line[i])
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
		x := annualRace{line[0], line[1], line[2], line[4], number(3), number(5), number(6), number(7)}
		if x.ID == "" || ids[x.ID] || x.Name == "" || names[x.Name] || x.Week < 1 || x.Week > 53 ||
			!slices.Contains([]string{"G1", "G2", "G3"}, x.Grade) || (x.Division != 1 && !(x.Division == 2 && x.Grade == "G3")) ||
			x.Course < 1 || x.Course > 6 || !slices.Contains(Courses()[x.Course-1].Distances, x.Distance) || line[8] != "open" {
			t.Fatalf("bad series: %v", line)
		}
		ids[x.ID], names[x.Name] = true, true
		book[x.Week] = append(book[x.Week], x)
	}
	return book
}

// ISO週の木曜が属するJST月を使い、境界週も月外へずらさない。
func (x annualRace) allows(start time.Time) bool {
	d := start.In(jst)
	thu := WeekStart(d).AddDate(0, 0, 3)
	year, week := d.ISOWeek()
	if week != x.Week || d.Year() != year || d.Month() != thu.Month() ||
		!slices.Contains(strings.Split(x.Months, "|"), strconv.Itoa(int(d.Month()))) {
		return false
	}
	switch x.Grade {
	case "G1":
		return d.Day() >= 8
	case "G2":
		return (d.Day() < 15) == (thu.Day() < 15)
	default:
		return x.Grade == "G3"
	}
}

func annualLabel(r Race, slot int, course Course) string {
	if r.Name != "" {
		return r.Name
	}
	if r.Grade != "" {
		return r.Grade + "（名称不明）"
	}
	// 日内番号は1始まりの保存枠から決定。別場・中止・開始前の有無では詰めない。
	return fmt.Sprintf("%s 第%d競走", course.Name, 1+(slot-1)%2)
}

// 先に重賞を置き、残りだけでDIV目標を満たす。牝馬限定も一般枠から選ぶ。
func assignAnnualSlots(c scheduleCalendar, due []annualRace, attempt int, rng *rand.Rand) ([]Race, []int, bool) {
	races := make([]Race, len(c.starts))
	order := make([]int, 0, len(c.starts))
	need := c.d1Target
	if attempt >= 4 {
		need = c.d1Min + attempt%(c.d1Max-c.d1Min+1)
	}
	for _, x := range due {
		found := false
		for _, i := range rng.Perm(len(races)) {
			if races[i].Grade == "" && x.allows(c.starts[i]) {
				races[i] = Race{Start: c.starts[i], Grade: x.Grade, Name: x.Name, CourseID: x.Course, Distance: x.Distance, Division: x.Division}
				if x.Division == 1 {
					need--
				}
				order = append(order, i)
				found = true
				break
			}
		}
		if !found {
			return nil, nil, false
		}
	}
	var ordinary []int
	priority := make([]float64, len(races))
	for i, d := range c.starts {
		if races[i].Grade != "" {
			continue
		}
		races[i] = Race{Start: d, Division: 2}
		ordinary = append(ordinary, i)
		priority[i] = rng.Float64()
		if d.Hour() >= 18 {
			priority[i] += .25
		}
	}
	if need < 0 || need > len(ordinary) || len(ordinary) == 0 {
		return nil, nil, false
	}
	sort.SliceStable(ordinary, func(i, j int) bool { return priority[ordinary[i]] > priority[ordinary[j]] })
	for _, i := range ordinary[:need] {
		races[i].Division = 1
	}
	sort.Ints(ordinary)
	if rng.Intn(2) == 0 {
		j := rng.Intn(len(ordinary))
		i := ordinary[j]
		races[i].FilliesPlanned, races[i].FilliesOnly = true, true
		order = append(order, i)
		ordinary = slices.Delete(ordinary, j, j+1)
	}
	return races, append(order, ordinary...), true
}

// 版4の条件選択・距離緩和・二案比較・S1を流用する。固定枠には条件の再抽選なし。
func annualCandidate(search scheduleSearch, m Master, week time.Time, seed int64, past []Schedule, due []annualRace, attempt int) (Schedule, bool) {
	rng := rand.New(rand.NewSource(seed + int64(attempt)*7919))
	races, order, ok := assignAnnualSlots(search.scheduleCalendar, due, attempt, rng)
	if !ok {
		return Schedule{}, false
	}
	s := Schedule{Version: SlotScheduleVersion, Week: week, Seed: seed}
	conditions := allConditions(m)
	for _, i := range order {
		r := races[i]
		r.Going = weightedGoing(rng)
		target := 6
		if r.Division == 1 {
			target = 8
		}
		if r.Grade != "" {
			s.PlannedGrades = append(s.PlannedGrades, r.Grade)
			// 版4の制約検査用仮名。探索完了後に固定名を載せ、独立にID・条件も検査する。
			r.Name = gradeNames[r.Grade][0]
			r.Entries, r.DistanceThreshold = selectLineup(m, r, past, s.Races, rng, attempt%2 != 0, search, i, "fixed")
		} else {
			options := slices.Clone(conditions)
			for retry := 0; retry < 4 && len(r.Entries) < target; retry++ {
				chosen := chooseCondition(options, past, s.Races, week, rng)
				candidate := r
				candidate.CourseID, candidate.Distance = chosen.course.ID, chosen.distance
				candidate.Entries, candidate.DistanceThreshold = selectLineup(m, candidate, past, s.Races, rng, attempt%2 != 0, search, i, "ordinary")
				if retry == 0 || len(candidate.Entries) > len(r.Entries) || (len(candidate.Entries) == len(r.Entries) && candidate.DistanceThreshold > r.DistanceThreshold) {
					r = candidate
				}
				options = slices.DeleteFunc(options, func(v raceCondition) bool { return v.course.ID == chosen.course.ID && v.distance == chosen.distance })
			}
			if len(r.Entries) < 4 && r.FilliesOnly {
				r.FilliesOnly = false
				r.Entries, r.DistanceThreshold = selectLineup(m, r, past, s.Races, rng, attempt%2 != 0, search, i, "open-replacement")
			}
		}
		if len(r.Entries) < 4 {
			return Schedule{}, false
		}
		rng.Shuffle(len(r.Entries), func(i, j int) { r.Entries[i], r.Entries[j] = r.Entries[j], r.Entries[i] })
		for j := range r.Entries {
			r.Entries[j].Number = j + 1
		}
		s.Races = append(s.Races, r)
	}
	sort.Slice(s.Races, func(i, j int) bool { return s.Races[i].Start.Before(s.Races[j].Start) })
	search.reconcileChallenges(m, &s, past, nil)
	return s, search.validate(m, s, past) == nil
}

// 直前8週の実績のみ。各週候補を丸ごと比較し、馬の差し替えや追加の適性緩和はしない。
func annualBonus(m Master, past []Schedule, s Schedule) float64 {
	div, counts := map[int]int{}, map[int]int{}
	var pop, total [3]int
	for _, h := range m.Horses {
		div[h.ID] = h.Division
		pop[h.Division]++
	}
	for _, w := range past {
		for _, r := range w.Races {
			if !r.Cancelled && r.Grade != "" {
				for _, e := range r.Entries {
					counts[e.HorseID]++
					total[div[e.HorseID]]++
				}
			}
		}
	}
	bonus := 0.0
	for _, r := range s.Races {
		if r.Grade == "" {
			continue
		}
		for _, e := range r.Entries {
			d := div[e.HorseID]
			gap := float64(total[d])/float64(pop[d]) - float64(counts[e.HorseID])
			bonus += 3 * min(2, max(-2, gap))
		}
		// 同一レースでは馬番に依存させず、次の重賞から不足数へ反映。
		for _, e := range r.Entries {
			total[div[e.HorseID]]++
			counts[e.HorseID]++
		}
	}
	return bonus
}

// 過去8週＋候補週の場数とDIV別の距離偏差を、重賞込みで残余一般枠に反映する。
func annualImbalance(s Schedule, past []Schedule) float64 {
	var venues [6]int
	var groups [3][4]int
	var totals [3]int
	count := func(w Schedule) {
		for _, r := range w.Races {
			if r.Cancelled {
				continue
			}
			venues[r.CourseID-1]++
			totals[r.Division]++
			groups[r.Division][DistanceGroup(r.Distance)]++
		}
	}
	for _, w := range past {
		count(w)
	}
	count(s)
	penalty := 0.0
	seen := map[[2]int]bool{}
	for _, r := range s.Races {
		key := [2]int{r.CourseID, r.Distance}
		if seen[key] {
			penalty += 2
		}
		seen[key] = true
	}
	for _, n := range venues {
		penalty += math.Abs(float64(n) - float64(totals[1]+totals[2])/6)
	}
	for _, d := range []int{1, 2} {
		for i, share := range []float64{.25, .25, .30, .20} {
			penalty += math.Abs(float64(groups[d][i]) - share*float64(totals[d]))
		}
	}
	return penalty
}

func (book annualBook) build(ctx context.Context, m Master, week time.Time, seed int64, version string, history []Schedule) (annualWeek, error) {
	var out annualWeek
	if (version != "test-91-A" && version != "test-91-B") || !week.Equal(WeekStart(week)) || len(m.Horses) != 40 || !reflect.DeepEqual(m.Courses, Courses()) || len(history) > 8 {
		return out, fmt.Errorf("bad trial input")
	}
	week = week.In(jst)
	past := slices.Clone(history)
	for i, w := range past {
		if !w.Week.Equal(week.AddDate(0, 0, 7*(i-len(past)))) || (!supportedScheduleVersion(w.Version) && w.Version != version) {
			return out, fmt.Errorf("incompatible trial history")
		}
		if w.Version == version {
			past[i].Version = SlotScheduleVersion
		}
		for _, r := range w.Races {
			// P5の開始前未開催・返還済みは時刻と空枠を残し、実績に数えない。
			if !WeekStart(r.plannedStart()).Equal(w.Week) || !beforeScheduleWeek(r, week, SlotScheduleVersion) ||
				r.Cancelled && len(r.Entries) != 0 || !r.Cancelled && (len(r.Entries) < 4 || r.CourseID < 1 || r.CourseID > 6) ||
				r.Start.Before(r.plannedStart()) || !r.Start.Before(NextRaceSlot(r.plannedStart())) {
				return out, fmt.Errorf("expected actual starts only")
			}
		}
	}
	_, number := week.ISOWeek()
	due := book[number]
	if len(due) == 0 {
		return out, fmt.Errorf("missing master week %d", number)
	}
	for _, x := range due {
		if x.Course < 1 || x.Course > len(m.Courses) || !slices.Contains(m.Courses[x.Course-1].Distances, x.Distance) {
			return out, fmt.Errorf("unavailable fixed course: %s", x.ID)
		}
	}
	search := scheduleSearch{scheduleCalendar: publishedCalendar(week, SlotScheduleVersion), version: SlotScheduleVersion}
	best := math.Inf(-1)
	for i := 0; i < 100; i++ {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if i >= 8 && !math.IsInf(best, -1) && standardFields(out.Schedule) {
			break
		}
		s, ok := annualCandidate(search, m, week, seed, past, due, i)
		if !ok {
			continue
		}
		score := search.weeklyCandidateQuality(m, s, past) - 2*annualImbalance(s, past)
		if version == "test-91-B" {
			score += annualBonus(m, past, s)
		}
		if score > best {
			out.Schedule, best = s, score
		}
	}
	if math.IsInf(best, -1) {
		return out, fmt.Errorf("no valid calendar: hold publication")
	}
	optimizeWeek(ctx, m, &out.Schedule, past, rand.New(rand.NewSource(seed+999983)), search)
	if err := ctx.Err(); err != nil {
		return out, err
	}
	for i, r := range out.Races {
		if r.Grade == "" {
			out.Races[i].Name = annualLabel(r, i+1, m.Courses[r.CourseID-1])
			continue
		}
		for _, x := range due {
			if x.Grade == r.Grade {
				out.Races[i].Name = x.Name
				out.SeriesIDs[i] = x.ID
			}
		}
	}
	out.Version, out.CalendarSHA = version, annualSHA
	return out, book.check(m, out, past)
}

func (book annualBook) check(m Master, w annualWeek, past []Schedule) error {
	s := w.Schedule
	if (w.Version != "test-91-A" && w.Version != "test-91-B") || w.CalendarSHA != annualSHA || len(s.Races) != 14 {
		return fmt.Errorf("unknown trial snapshot")
	}
	s.Version = SlotScheduleVersion
	s.Races = slices.Clone(s.Races)
	_, number := w.Week.In(jst).ISOWeek()
	due := book[number]
	count := 0
	for i, r := range s.Races {
		if r.Cancelled || r.CourseID < 1 || r.CourseID > len(m.Courses) {
			return fmt.Errorf("invalid slot")
		}
		if r.Grade == "" {
			expected := r
			expected.Name = ""
			if w.SeriesIDs[i] != "" || r.Name != annualLabel(expected, i+1, m.Courses[r.CourseID-1]) {
				return fmt.Errorf("unexpected general race")
			}
			continue
		}
		matched := false
		for _, x := range due {
			if w.SeriesIDs[i] == x.ID && r.Grade == x.Grade && r.Name == x.Name && r.Division == x.Division && r.CourseID == x.Course && r.Distance == x.Distance && !r.FilliesPlanned && !r.FilliesOnly && x.allows(r.Start) {
				matched = true
				count++
				s.Races[i].Name = gradeNames[r.Grade][0]
			}
		}
		if !matched {
			return fmt.Errorf("invalid series %q", w.SeriesIDs[i])
		}
	}
	if count != len(due) {
		return fmt.Errorf("missing series")
	}
	return ValidateSchedule(m, s, past)
}

var (
	annualOut     = flag.String("calendar-out", "", "exclusive synthetic .jsonl.gz")
	annualVersion = flag.String("calendar-version", "test-91-B", "test-91-A or test-91-B")
	annualSeed    = flag.Int64("calendar-seed", 7301, "master seed")
	annualWeeks   = flag.Int("calendar-weeks", 52, "weeks")
)

func TestGenerateAnnualCalendar(t *testing.T) {
	if *annualOut == "" {
		t.Skip("explicit -calendar-out required")
	}
	if *annualWeeks < 1 || *annualWeeks > 520 {
		t.Fatal("invalid week count")
	}
	book := annualCatalog(t)
	m, err := GenerateMasterVersion(*annualSeed, V9MasterVersion)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(*annualOut, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z := gzip.NewWriter(f)
	enc := json.NewEncoder(z)
	rng := rand.New(rand.NewSource(*annualSeed))
	start := time.Date(2027, 1, 4, 0, 0, 0, 0, jst)
	var history []Schedule
	for i := range *annualWeeks {
		w, err := book.build(t.Context(), m, start.AddDate(0, 0, i*7), rng.Int63(), *annualVersion, history)
		if err != nil {
			t.Fatalf("week %d: %v", i+1, err)
		}
		if err := enc.Encode(w); err != nil {
			t.Fatal(err)
		}
		history = append(history, w.Schedule)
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
