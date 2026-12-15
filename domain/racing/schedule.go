package racing

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"time"
)

// Schedule contains a whole JST week of racing. History supplied to the generator
// must reflect actual starts, including any cancellations and delayed starts.
type Schedule struct {
	Version       string
	Week          time.Time
	Seed          int64
	Races         []Race
	PlannedGrades []string
}

type Race struct {
	Start             time.Time
	ScheduledStart    time.Time `json:"-"`
	Division          int
	CourseID          int
	Distance          int
	Going             string
	Grade             string
	Name              string
	FilliesOnly       bool
	FilliesPlanned    bool
	Cancelled         bool
	DistanceThreshold int
	Entries           []Entry
	ChallengeFallback string `json:",omitempty"`
}

type Entry struct {
	HorseID   int
	Number    int
	Challenge bool `json:",omitempty"`
}

var jst = time.FixedZone("JST", 9*60*60)

const (
	LegacyScheduleVersion    = "1"
	OptimizedScheduleVersion = "2"
	V9ScheduleVersion        = "3"
	SlotScheduleVersion      = "4"
	ScheduleVersion          = LegacyScheduleVersion
)

// WeekStart returns the Monday 00:00 JST containing date.
func WeekStart(date time.Time) time.Time {
	date = date.In(jst)
	midnight := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, jst)
	days := (int(midnight.Weekday()) + 6) % 7
	return midnight.AddDate(0, 0, -days)
}

// Grade names are game-original names; the monthly cadence is determined from
// actual past races. G3 is held each week, G1 and G2 at most once/twice a month.
var gradeNames = map[string][]string{
	"G1": {"連邦大賞", "皇国杯", "八洲記念", "アメスト大賞", "東亜杯", "東日本記念"},
	"G2": {"若葉杯", "星雲賞", "青嵐杯", "黎明賞", "銀河杯", "錦秋賞"},
	"G3": {"緑風賞", "海風杯", "新星賞", "暁杯", "白雲賞", "瑞穂杯"},
}

// GradeNames returns a copy of the name master for the grade.
func GradeNames(grade string) []string {
	return append([]string(nil), gradeNames[grade]...)
}

// GenerateSchedule accepts historical schedules whose race starts are strictly
// before week. Cancelled races must be omitted. Future confirmed schedules are
// not history and must be protected by the persistence layer's unique week key.
func GenerateSchedule(ctx context.Context, master Master, week time.Time, seed int64, history []Schedule) (Schedule, error) {
	return GenerateScheduleVersion(ctx, master, week, seed, history, ScheduleVersion, nil)
}

// GenerateScheduleVersion supports explicit replay of old and new algorithm versions.
// A non-nil trace records the search without affecting selection or random draws.
func GenerateScheduleVersion(ctx context.Context, master Master, week time.Time, seed int64, history []Schedule, version string, trace *ScheduleSearchTrace) (Schedule, error) {
	return publishedCalendar(week.In(jst), version).generate(ctx, master, week, seed, history, version, trace)
}

// 候補の抽選・S1照合・局所探索・最終検証が、同一週の同じ枠と間隔規則を使う。
// 公開入口は既存版の14枠のみ。別の開催案はテストでだけ構成する。
type scheduleCalendar struct {
	starts                 []time.Time
	d1Target, d1Min, d1Max int
	conflicts              func(Race, Race) bool
}

func publishedCalendar(week time.Time, version string) scheduleCalendar {
	starts := make([]time.Time, 0, 14)
	for day := range 7 {
		d := week.AddDate(0, 0, day)
		starts = append(starts, d.Add(12*time.Hour+30*time.Minute), d.Add(21*time.Hour))
	}
	return scheduleCalendar{starts: starts, d1Target: 5, d1Min: 4, d1Max: 6, conflicts: func(a, b Race) bool {
		return scheduleRestConflict(a, b, version)
	}}
}

func (c scheduleCalendar) generate(ctx context.Context, master Master, week time.Time, seed int64, history []Schedule, version string, trace *ScheduleSearchTrace) (Schedule, error) {
	if !supportedScheduleVersion(version) {
		return Schedule{}, fmt.Errorf("unsupported schedule version %q", version)
	}
	if trace != nil {
		*trace = ScheduleSearchTrace{}
	}
	search := scheduleSearch{scheduleCalendar: c, version: version, trace: trace}
	week = week.In(jst)
	if week.Weekday() != time.Monday || week.Hour() != 0 || week.Minute() != 0 || week.Second() != 0 || week.Nanosecond() != 0 {
		return Schedule{}, fmt.Errorf("week must be Monday 00:00 JST")
	}
	if len(master.Horses) == 0 || len(master.Courses) == 0 {
		return Schedule{}, fmt.Errorf("empty racing master")
	}
	for _, s := range history {
		if s.Version != "" && !supportedScheduleVersion(s.Version) {
			return Schedule{}, fmt.Errorf("unsupported historical schedule version %q", s.Version)
		}
		for _, race := range s.Races {
			if !beforeScheduleWeek(race, week, version) {
				return Schedule{}, fmt.Errorf("history contains a race on or after the target week")
			}
		}
	}
	var best Schedule
	bestScore := math.Inf(-1)
	// Multiple complete-week candidates allow condition and entrant changes to
	// be assessed together. Candidates are bounded below the 100-try ceiling.
	for attempt := 0; attempt < 100; attempt++ {
		if attempt >= 8 && !math.IsInf(bestScore, -1) && standardFields(best) {
			break
		}
		if err := ctx.Err(); err != nil {
			return Schedule{}, err
		}
		if trace != nil {
			trace.WeeklyAttempts++
		}
		rng := rand.New(rand.NewSource(seed + int64(attempt)*7919))
		candidate, ok := buildWeek(master, week, seed, history, rng, attempt, false, search)
		if !ok {
			continue
		}
		c.reconcileChallenges(master, &candidate, history, trace)
		if err := c.validate(master, candidate, history); err != nil {
			continue
		}
		score := c.weeklyCandidateQuality(master, candidate, history)
		if score > bestScore {
			best, bestScore = candidate, score
		}
	}
	if math.IsInf(bestScore, -1) {
		if err := ctx.Err(); err != nil {
			return Schedule{}, err
		}
		if trace != nil {
			trace.Fallback = true
		}
		fallback, ok := buildWeek(master, week, seed, history, rand.New(rand.NewSource(seed+100*7919)), 100, true, search)
		if !ok {
			return Schedule{}, fmt.Errorf("no valid weekly schedule after 100 attempts")
		}
		c.reconcileChallenges(master, &fallback, history, trace)
		if err := c.validate(master, fallback, history); err != nil {
			return Schedule{}, fmt.Errorf("invalid cancelled schedule: %w", err)
		}
		recordChallenges(trace, fallback, fallback)
		return fallback, nil
	}
	before := challengeIDs(best)
	optimizeWeek(ctx, master, &best, history, rand.New(rand.NewSource(seed+999983)), search)
	if err := ctx.Err(); err != nil {
		return Schedule{}, err
	}
	recordChallengeCounts(trace, before, best)
	return best, nil
}

func standardFields(schedule Schedule) bool {
	for _, race := range schedule.Races {
		target := 6
		if race.Division == 1 {
			target = 8
		}
		if race.Cancelled || len(race.Entries) < target {
			return false
		}
	}
	return true
}

// DistanceGroup returns sprint, mile, middle, long as 0 through 3.
func DistanceGroup(distance int) int {
	switch {
	case distance <= 1400:
		return 0
	case distance <= 1800:
		return 1
	case distance <= 2400:
		return 2
	default:
		return 3
	}
}

type raceCondition struct {
	course   Course
	distance int
}

func allConditions(master Master) []raceCondition {
	var conditions []raceCondition
	for _, course := range master.Courses {
		for _, distance := range course.Distances {
			conditions = append(conditions, raceCondition{course, distance})
		}
	}
	return conditions
}

func buildWeek(master Master, week time.Time, seed int64, history []Schedule, rng *rand.Rand, attempt int, allowCancel bool, search scheduleSearch) (Schedule, bool) {
	conditions := allConditions(master)
	if len(conditions) == 0 {
		return Schedule{}, false
	}
	s := Schedule{Version: search.version, Week: week, Seed: seed, Races: make([]Race, 0, len(search.starts))}
	// Night slots are preferred but not exclusively selected for DIV.1.
	slots := rng.Perm(len(search.starts))
	slotPreference := make(map[int]float64, len(slots))
	for _, slot := range slots {
		slotPreference[slot] = rng.Float64()
		if search.starts[slot].Hour() >= 18 {
			slotPreference[slot] += 0.25
		}
	}
	sort.SliceStable(slots, func(i, j int) bool { return slotPreference[slots[i]] > slotPreference[slots[j]] })
	divisionOne := search.d1Target
	if attempt >= 4 {
		divisionOne = search.d1Min + attempt%(search.d1Max-search.d1Min+1)
	}
	d1slots := make(map[int]bool)
	for _, slot := range slots[:divisionOne] {
		d1slots[slot] = true
	}
	type monthGrade struct {
		year  int
		month time.Month
		grade string
	}
	gradeCounts := map[monthGrade]int{}
	for _, old := range history {
		for _, r := range old.Races {
			if r.Cancelled {
				continue
			}
			d := r.Start.In(jst)
			gradeCounts[monthGrade{d.Year(), d.Month(), r.Grade}]++
		}
	}
	gradeSlot := map[int]string{}
	var d1, any []int
	for i := range search.starts {
		any = append(any, i)
		if d1slots[i] {
			d1 = append(d1, i)
		}
	}
	rng.Shuffle(len(d1), func(i, j int) { d1[i], d1[j] = d1[j], d1[i] })
	rng.Shuffle(len(any), func(i, j int) { any[i], any[j] = any[j], any[i] })
	// Each race's actual month controls the cadence, including crossing months.
	for _, grade := range []string{"G1", "G2"} {
		for _, slot := range d1 {
			if gradeSlot[slot] != "" {
				continue
			}
			d := search.starts[slot]
			key := monthGrade{d.Year(), d.Month(), grade}
			count := gradeCounts[key]
			due := grade == "G1" && count == 0 && d.Day() >= 8 || grade == "G2" && count < 2 && d.Day() >= 1+count*14
			if due {
				gradeSlot[slot] = grade
				gradeCounts[key]++
				break
			}
		}
	}
	for _, slot := range any {
		if gradeSlot[slot] == "" {
			gradeSlot[slot] = "G3"
			break
		}
	}
	for _, grade := range []string{"G1", "G2", "G3"} {
		for _, g := range gradeSlot {
			if g == grade {
				s.PlannedGrades = append(s.PlannedGrades, grade)
				break
			}
		}
	}
	filliesSlot := -1
	if rng.Intn(2) == 0 {
		filliesSlot = rng.Intn(len(search.starts))
	}
	raceOrder := make([]int, len(search.starts))
	for i := range raceOrder {
		raceOrder[i] = i
	}
	// Reserve restricted and graded fields before ordinary races.
	sort.SliceStable(raceOrder, func(i, j int) bool {
		priority := func(slot int) int {
			n := 0
			if slot == filliesSlot {
				n += 2
			}
			if gradeSlot[slot] != "" {
				n++
			}
			return n
		}
		return priority(raceOrder[i]) > priority(raceOrder[j])
	})
	for _, slot := range raceOrder {
		start := search.starts[slot]
		division := 2
		if d1slots[slot] {
			division = 1
		}
		chosen := chooseCondition(conditions, history, s.Races, week, rng)
		going := weightedGoing(rng)
		race := Race{Start: start, Division: division, CourseID: chosen.course.ID, Distance: chosen.distance, Going: going, Grade: gradeSlot[slot], FilliesOnly: slot == filliesSlot, FilliesPlanned: slot == filliesSlot}
		if race.Grade != "" {
			names := gradeNames[race.Grade]
			race.Name = names[rng.Intn(len(names))]
		}
		entries, threshold := selectLineup(master, race, history, s.Races, rng, attempt%2 != 0, search, slot, "primary")
		// Retry different valid courses before accepting a reduced field or
		// releasing a restriction. Keep the strongest candidate found.
		target := 6
		if race.Division == 1 {
			target = 8
		}
		if len(entries) < target {
			tried := map[[2]int]bool{{race.CourseID, race.Distance}: true}
			for retries := 0; retries < 3 && len(entries) < target; retries++ {
				alternatives := make([]raceCondition, 0, len(conditions))
				for _, c := range conditions {
					if !tried[[2]int{c.course.ID, c.distance}] {
						alternatives = append(alternatives, c)
					}
				}
				if len(alternatives) == 0 {
					break
				}
				alternative := chooseCondition(alternatives, history, s.Races, week, rng)
				tried[[2]int{alternative.course.ID, alternative.distance}] = true
				candidate := race
				candidate.CourseID, candidate.Distance = alternative.course.ID, alternative.distance
				alternativeEntries, alternativeThreshold := selectLineup(master, candidate, history, s.Races, rng, attempt%2 != 0, search, slot, "condition-retry")
				if len(alternativeEntries) > len(entries) || len(alternativeEntries) == len(entries) && alternativeThreshold > threshold {
					race = candidate
					entries, threshold = alternativeEntries, alternativeThreshold
				}
			}
		}
		if len(entries) < 4 && race.FilliesOnly {
			// Keep the planned restriction and grade. The open replacement does
			// not count as a held fillies-only race.
			race.FilliesOnly = false
			entries, threshold = selectLineup(master, race, history, s.Races, rng, attempt%2 != 0, search, slot, "open-replacement")
		}
		if len(entries) < 4 {
			if !allowCancel {
				return Schedule{}, false
			}
			race.Cancelled = true
			race.DistanceThreshold = -5
			s.Races = append(s.Races, race)
			continue
		}
		race.DistanceThreshold = threshold
		rng.Shuffle(len(entries), func(i, j int) { entries[i], entries[j] = entries[j], entries[i] })
		for i := range entries {
			entries[i].Number = i + 1
		}
		race.Entries = entries
		s.Races = append(s.Races, race)
	}
	sort.Slice(s.Races, func(i, j int) bool { return s.Races[i].Start.Before(s.Races[j].Start) })
	return s, true
}

func weightedGoing(rng *rand.Rand) string {
	n := rng.Intn(100)
	switch {
	case n < 60:
		return "good"
	case n < 85:
		return "yielding"
	case n < 95:
		return "soft"
	default:
		return "heavy"
	}
}

func chooseCondition(conditions []raceCondition, history []Schedule, current []Race, week time.Time, rng *rand.Rand) raceCondition {
	classCounts := [4]int{}
	courseCounts := map[int]int{}
	directionCounts := map[string]int{}
	pairCounts := map[[2]int]int{}
	directions := map[int]string{}
	for _, c := range conditions {
		directions[c.course.ID] = c.course.Direction
	}
	for _, s := range history {
		for _, r := range s.Races {
			if r.Cancelled || r.Start.Before(week.AddDate(0, 0, -56)) || !r.Start.Before(week) {
				continue
			}
			classCounts[DistanceGroup(r.Distance)]++
			pairCounts[[2]int{r.CourseID, r.Distance}]++
			directionCounts[directions[r.CourseID]]++
		}
	}
	for _, r := range current {
		if r.Cancelled {
			continue
		}
		courseCounts[r.CourseID]++
		classCounts[DistanceGroup(r.Distance)]++
		pairCounts[[2]int{r.CourseID, r.Distance}]++
		for _, c := range conditions {
			if c.course.ID == r.CourseID {
				directionCounts[c.course.Direction]++
				break
			}
		}
	}
	targets := [4]float64{0.25, 0.25, 0.30, 0.20}
	total := 0
	for _, n := range classCounts {
		total += n
	}
	bestScore := math.Inf(-1)
	var best raceCondition
	for _, c := range conditions {
		class := DistanceGroup(c.distance)
		score := targets[class]*float64(total+1) - float64(classCounts[class])
		score -= float64(courseCounts[c.course.ID])*2 + float64(pairCounts[[2]int{c.course.ID, c.distance}])*0.15 + float64(directionCounts[c.course.Direction])*0.08
		if courseCounts[c.course.ID] >= 4 {
			score -= 100
		}
		score += rng.Float64() * 1.5
		if score > bestScore {
			bestScore, best = score, c
		}
	}
	return best
}

func selectEntries(master Master, race Race, history []Schedule, current []Race, rng *rand.Rand, preferStandard bool) ([]Entry, int) {
	return publishedCalendar(WeekStart(race.Start), LegacyScheduleVersion).selectEntriesExcluding(master, race, history, current, rng, preferStandard, 0, nil, LegacyScheduleVersion)
}

func selectLineup(master Master, race Race, history []Schedule, current []Race, rng *rand.Rand, preferStandard bool, search scheduleSearch, slot int, reason string) ([]Entry, int) {
	observe := search.poolObserver(race, slot, len(current), reason)
	entries, threshold := search.selectEntriesExcluding(master, race, history, current, rng, preferStandard, 0, observe, search.version)
	if !optimizedSchedule(search.version) || !preferStandard || len(entries) < 4 {
		return entries, threshold
	}
	// Exclude one selected horse to produce a distinct lineup with the same size and threshold.
	omit := entries[rng.Intn(len(entries))].HorseID
	if search.trace != nil {
		search.trace.LineupAlternatives++
	}
	alternative, altThreshold := search.selectEntriesExcluding(master, race, history, current, rng, preferStandard, omit, search.poolObserver(race, slot, len(current), reason+"-alternative"), search.version)
	if len(alternative) != len(entries) || altThreshold != threshold {
		return entries, threshold
	}
	a, b := race, race
	a.Entries, a.DistanceThreshold = entries, threshold
	b.Entries, b.DistanceThreshold = alternative, altThreshold
	quality := func(candidate Race) float64 {
		races := append(append([]Race(nil), current...), candidate)
		sort.Slice(races, func(i, j int) bool { return races[i].Start.Before(races[j].Start) })
		week := Schedule{Week: WeekStart(candidate.Start), Races: races}
		return weekQuality(master, week, history) + 2*weeklySelectionScore(master, week, history)
	}
	if search.trace != nil {
		search.trace.ComparableLineups++
	}
	if quality(b) > quality(a) {
		if search.trace != nil {
			search.trace.SelectedAlternatives++
		}
		return alternative, threshold
	}
	return entries, threshold
}

func (c scheduleCalendar) selectEntriesExcluding(master Master, race Race, history []Schedule, current []Race, rng *rand.Rand, preferStandard bool, omit int, observe func([]Horse, int), version string) ([]Entry, int) {
	week := WeekStart(race.Start)
	var past []Race
	for _, s := range history {
		for _, r := range s.Races {
			if !r.Cancelled && !r.Start.Before(week.AddDate(0, 0, -28)) {
				past = append(past, r)
			}
		}
	}
	past = append(past, current...)
	starts := make(map[int]int)
	pairs := make(map[[2]int]int)
	for _, r := range past {
		addExposure(starts, pairs, r.Entries, !r.Start.Before(week.AddDate(0, 0, -14)))
	}
	maximum := divisionMaxStarts(master.Horses, starts)
	direction := ""
	for _, c := range master.Courses {
		if c.ID == race.CourseID {
			direction = c.Direction
			break
		}
	}
	class := DistanceGroup(race.Distance)
	challenge := challengeSchedule(version)
	eligible := make([]Horse, 0, len(master.Horses))
	for _, h := range master.Horses {
		if omit != 0 && h.ID == omit && !challenge || race.Division == 2 && h.Division != 2 || race.FilliesOnly && h.Sex != "female" {
			continue
		}
		ok := true
		for _, old := range past {
			for _, entry := range old.Entries {
				if entry.HorseID == h.ID && c.conflicts(old, race) {
					ok = false
				}
			}
		}
		if ok {
			eligible = append(eligible, h)
		}
	}
	if observe != nil {
		observed := eligible
		if challenge && omit != 0 {
			observed = make([]Horse, 0, len(eligible))
			for _, horse := range eligible {
				if horse.ID != omit {
					observed = append(observed, horse)
				}
			}
		}
		observe(observed, class)
	}
	size := 6
	if race.Division == 1 {
		size = 8
	}
	for size >= 4 {
		for _, threshold := range []int{1, 0, -2, -5} {
			selected := make([]Horse, 0, size)
			var shortlist [3]int
			var challengeID int
			if challenge && race.Division == 1 {
				shortlist = challengeShortlist(eligible, class, threshold, nil)
			}
			// Prefer the standard D1/D2 composition when enough eligible D2
			// candidates satisfy this distance threshold.
			desiredD1 := d1Minimum(size)
			if race.Division == 1 {
				eligibleD2 := 0
				for _, h := range eligible {
					if h.ID != omit && h.Division == 2 && h.Distance[class] >= threshold {
						eligibleD2++
					}
				}
				if size-eligibleD2 > desiredD1 {
					desiredD1 = size - eligibleD2
				}
			}
			used := map[int]bool{}
			d1count := 0
			for len(selected) < size {
				bestScore := math.Inf(-1)
				bestTie := -1
				var chosen Horse
				found := false
				var selectedChallenge Horse
				restrictedScore, restrictedTie := math.Inf(-1), -1
				for _, h := range eligible {
					if h.ID == omit || used[h.ID] || h.Distance[class] < threshold {
						continue
					}
					remaining := size - len(selected)
					minimum := d1Minimum(size)
					if preferStandard && race.Division == 1 && h.Division == 1 && d1count >= desiredD1 {
						continue
					}
					if race.Division == 1 && h.Division == 2 && d1count+remaining-1 < minimum {
						continue
					}
					diversity := 100.0
					if len(selected) > 0 {
						diversity = 0
						for _, other := range selected {
							diversity += pairScore(pairs[pairKey(h.ID, other.ID)])
						}
						diversity /= float64(len(selected))
					}
					opportunity := opportunityScore(starts[h.ID], maximum[h.Division])
					score := selectionScore(h.Distance[class], diversity, opportunity, h.Division == race.Division)
					tie := h.Left
					if direction == "right" {
						tie = h.Right
					}
					if challengeID == 0 && shortlisted(shortlist, h.ID) && betterEntrant(score, tie, restrictedScore, restrictedTie, rng) {
						selectedChallenge, restrictedScore, restrictedTie = h, score, tie
					}
					if !found || betterEntrant(score, tie, bestScore, bestTie, rng) {
						bestScore, bestTie, chosen, found = score, tie, h, true
					}
				}
				if !found {
					break
				}
				if chosen.Division == 2 && challengeID == 0 && selectedChallenge.ID != 0 {
					chosen = selectedChallenge
					challengeID = chosen.ID
				}
				used[chosen.ID] = true
				selected = append(selected, chosen)
				if chosen.Division == 1 {
					d1count++
				}
			}
			if len(selected) == size && (race.Division == 2 || d1count >= d1Minimum(size)) {
				result := make([]Entry, 0, size)
				for _, h := range selected {
					result = append(result, Entry{HorseID: h.ID, Challenge: h.ID == challengeID})
				}
				return result, threshold
			}
		}
		size--
	}
	return nil, -5
}

func pairKey(a, b int) [2]int {
	if a > b {
		a, b = b, a
	}
	return [2]int{a, b}
}
func pairScore(n int) float64 {
	values := []float64{100, 95, 80, 65, 50, 35}
	if n > 5 {
		n = 5
	}
	return values[n]
}
func d1Minimum(size int) int {
	switch size {
	case 8:
		return 6
	case 7:
		return 5
	case 6:
		return 4
	case 5:
		return 4
	case 4:
		return 3
	}
	return 99
}
func sameDate(a, b time.Time) bool {
	a, b = a.In(jst), b.In(jst)
	return a.Year() == b.Year() && a.YearDay() == b.YearDay()
}

// NextRaceSlot describes the two daily published slots, including the week
// boundary. Callers must update this calendar when the daily card changes.
func NextRaceSlot(start time.Time) time.Time {
	start = start.In(jst)
	if start.Hour() == 21 {
		return start.Add(15*time.Hour + 30*time.Minute)
	}
	return start.Add(8*time.Hour + 30*time.Minute)
}

func (r Race) plannedStart() time.Time {
	if !r.ScheduledStart.IsZero() {
		return r.ScheduledStart
	}
	return r.Start
}

func beforeScheduleWeek(r Race, week time.Time, version string) bool {
	if version == SlotScheduleVersion {
		return r.plannedStart().Before(week) && r.Start.Before(week.Add(12*time.Hour+30*time.Minute))
	}
	return r.Start.Before(week)
}

func scheduleRestConflict(a, b Race, version string) bool {
	if version == SlotScheduleVersion {
		return raceRestConflict(a, b)
	}
	return sameDate(a.Start, b.Start) || a.Start.Sub(b.Start).Abs() < 24*time.Hour
}

func raceRestConflict(a, b Race) bool {
	x, y := a.plannedStart(), b.plannedStart()
	return sameDate(a.Start, b.Start) || NextRaceSlot(x).Equal(y) || NextRaceSlot(y).Equal(x)
}

func (c scheduleCalendar) weeklyCandidateQuality(master Master, schedule Schedule, history []Schedule) float64 {
	quality := weekQuality(master, schedule, history) + 2*weeklySelectionScore(master, schedule, history)
	divisions := make(map[int]int, len(master.Horses))
	for _, horse := range master.Horses {
		divisions[horse.ID] = horse.Division
	}
	divisionOne, d1Starts := 0, 0
	for _, race := range schedule.Races {
		if race.Division == 1 && !race.Cancelled {
			divisionOne++
			for _, entry := range race.Entries {
				if divisions[entry.HorseID] == 1 {
					d1Starts++
				}
			}
		}
	}
	// D1の基準は標準DIV.1数×6。既存版では5競走・延べ30頭から変えない。
	quality = quality - 30*math.Abs(float64(divisionOne-c.d1Target)) - 12*math.Abs(float64(d1Starts-6*divisionOne))
	if optimizedSchedule(schedule.Version) {
		quality -= 12 * float64(max(0, d1Starts-6*c.d1Target))
	}
	return quality
}

func weekQuality(master Master, s Schedule, history []Schedule) float64 {
	directions := map[int]string{}
	for _, c := range master.Courses {
		directions[c.ID] = c.Direction
	}
	score := 0.0
	previous := make([]Race, 0)
	horseConditions := map[[2]int]int{}
	horseCourses := map[[2]int]int{}
	horseGoing := map[struct {
		horse int
		going string
	}]int{}
	for _, week := range history {
		for _, r := range week.Races {
			if r.Cancelled {
				continue
			}
			if !r.Start.Before(s.Week.AddDate(0, 0, -28)) {
				for _, e := range r.Entries {
					horseConditions[[2]int{e.HorseID, DistanceGroup(r.Distance)}]++
					horseCourses[[2]int{e.HorseID, r.CourseID}]++
					horseGoing[struct {
						horse int
						going string
					}{e.HorseID, r.Going}]++
				}
			}
			if !r.Start.Before(s.Week.AddDate(0, 0, -14)) {
				previous = append(previous, r)
			}
		}
	}
	for _, r := range s.Races {
		if r.Cancelled {
			continue
		}
		target := 6
		if r.Division == 1 {
			target = 8
		}
		score -= float64(target-len(r.Entries)) * 100
		score -= float64(1-r.DistanceThreshold) * 4
		for _, e := range r.Entries {
			key := [2]int{e.HorseID, DistanceGroup(r.Distance)}
			score -= float64(horseConditions[key]) * 0.4
			horseConditions[key]++
			courseKey := [2]int{e.HorseID, r.CourseID}
			score -= float64(horseCourses[courseKey]) * 0.1
			horseCourses[courseKey]++
			goingKey := struct {
				horse int
				going string
			}{e.HorseID, r.Going}
			score -= float64(horseGoing[goingKey]) * 0.05
			horseGoing[goingKey]++
		}
		for _, old := range previous {
			overlap := 0
			for _, a := range r.Entries {
				for _, b := range old.Entries {
					if a.HorseID == b.HorseID {
						overlap++
					}
				}
			}
			// All past pairings affect the whole-week evaluation. Similar conditions
			// carry a separate penalty for repeated groups, with field-size thresholds.
			score -= float64(overlap*(overlap-1)) * 0.2
			if r.Division == old.Division && DistanceGroup(r.Distance) == DistanceGroup(old.Distance) {
				limit := 3
				if len(r.Entries) >= 8 {
					limit = 4
				}
				if overlap > limit {
					score -= float64((overlap-limit)*(overlap-limit)) * 8
				}
			}
		}
		previous = append(previous, r)
	}
	return score
}

// Whole-week exchange preserves every constraint and aptitude threshold. The
// scoring considers prior and same-week groups as a whole.
func optimizeWeek(ctx context.Context, master Master, schedule *Schedule, history []Schedule, rng *rand.Rand, search scheduleSearch) {
	horses := map[int]Horse{}
	for _, h := range master.Horses {
		horses[h.ID] = h
	}
	score := search.weeklyCandidateQuality(master, *schedule, history)
	for attempt := 0; attempt < 40; attempt++ {
		if ctx.Err() != nil {
			return
		}
		if search.trace != nil {
			search.trace.LocalAttempts++
		}
		if optimizedSchedule(search.version) && attempt%2 == 0 {
			score = search.tryEntrantReplacement(master, schedule, history, rng, horses, score)
			continue
		}
		i, j := rng.Intn(len(schedule.Races)), rng.Intn(len(schedule.Races))
		if i == j {
			continue
		}
		a, b := &schedule.Races[i], &schedule.Races[j]
		if len(a.Entries) == 0 || len(b.Entries) == 0 {
			continue
		}
		ai, bi := rng.Intn(len(a.Entries)), rng.Intn(len(b.Entries))
		ah, bh := horses[a.Entries[ai].HorseID], horses[b.Entries[bi].HorseID]
		if ah.Distance[DistanceGroup(b.Distance)] < b.DistanceThreshold || bh.Distance[DistanceGroup(a.Distance)] < a.DistanceThreshold {
			continue
		}
		if search.version == LegacyScheduleVersion && (ah.Distance[DistanceGroup(b.Distance)] < ah.Distance[DistanceGroup(a.Distance)] || bh.Distance[DistanceGroup(a.Distance)] < bh.Distance[DistanceGroup(b.Distance)]) {
			continue
		}
		if ah.Division == a.Division && ah.Division != b.Division || bh.Division == b.Division && bh.Division != a.Division {
			continue
		}
		a.Entries[ai].HorseID, b.Entries[bi].HorseID = b.Entries[bi].HorseID, a.Entries[ai].HorseID
		if search.validate(master, *schedule, history) == nil {
			next := search.weeklyCandidateQuality(master, *schedule, history)
			if next > score {
				score = next
				continue
			}
		}
		a.Entries[ai].HorseID, b.Entries[bi].HorseID = b.Entries[bi].HorseID, a.Entries[ai].HorseID
	}
}

func (search scheduleCalendar) tryEntrantReplacement(master Master, schedule *Schedule, history []Schedule, rng *rand.Rand, horses map[int]Horse, score float64) float64 {
	race := &schedule.Races[rng.Intn(len(schedule.Races))]
	if len(race.Entries) == 0 {
		return score
	}
	entry := &race.Entries[rng.Intn(len(race.Entries))]
	original := entry.HorseID
	replacement := master.Horses[rng.Intn(len(master.Horses))]
	if replacement.ID == original || replacement.Division != horses[original].Division || replacement.Distance[DistanceGroup(race.Distance)] < race.DistanceThreshold {
		return score
	}
	entry.HorseID = replacement.ID
	if search.validate(master, *schedule, history) == nil {
		next := search.weeklyCandidateQuality(master, *schedule, history)
		if next > score {
			return next
		}
	}
	entry.HorseID = original
	return score
}

// ValidateSchedule checks the non-negotiable entry, course and timing rules,
// including actual starts supplied in history. It never mutates its inputs.
func ValidateSchedule(master Master, schedule Schedule, history []Schedule) error {
	return publishedCalendar(schedule.Week, schedule.Version).validate(master, schedule, history)
}

func (c scheduleCalendar) validate(master Master, schedule Schedule, history []Schedule) error {
	if !supportedScheduleVersion(schedule.Version) {
		return fmt.Errorf("unsupported schedule version %q", schedule.Version)
	}
	if !schedule.Week.Equal(WeekStart(schedule.Week)) {
		return fmt.Errorf("invalid week start")
	}
	if len(schedule.Races) != len(c.starts) {
		return fmt.Errorf("expected %d races, got %d", len(c.starts), len(schedule.Races))
	}
	horses := make(map[int]Horse, len(master.Horses))
	for _, h := range master.Horses {
		horses[h.ID] = h
	}
	courses := make(map[int]Course, len(master.Courses))
	for _, c := range master.Courses {
		courses[c.ID] = c
	}
	var prior []Race
	for _, s := range history {
		if s.Version != "" && !supportedScheduleVersion(s.Version) {
			return fmt.Errorf("unsupported historical schedule version %q", s.Version)
		}
		for _, r := range s.Races {
			if !beforeScheduleWeek(r, schedule.Week, schedule.Version) {
				return fmt.Errorf("history overlaps target week")
			}
			if !r.Start.Before(schedule.Week.Add(-24 * time.Hour)) {
				prior = append(prior, r)
			}
		}
	}
	divisionCount, d1Starts, d2Starts, filliesCount, filliesPlanned := 0, 0, 0, 0, 0
	gradeCounts := map[string]int{}
	for i, r := range schedule.Races {
		if !r.Start.Equal(c.starts[i]) {
			return fmt.Errorf("race %d has wrong start", i)
		}
		if r.Division != 1 && r.Division != 2 {
			return fmt.Errorf("race %d has invalid division", i)
		}
		max := 6
		if r.Division == 1 {
			max = 8
			divisionCount++
		}
		if r.Cancelled && len(r.Entries) != 0 {
			return fmt.Errorf("race %d has cancelled entries", i)
		}
		if !r.Cancelled && (len(r.Entries) < 4 || len(r.Entries) > max) {
			return fmt.Errorf("race %d has invalid field size", i)
		}
		course, ok := courses[r.CourseID]
		if !ok {
			return fmt.Errorf("race %d has unknown course", i)
		}
		found := false
		for _, d := range course.Distances {
			if d == r.Distance {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("race %d has invalid distance", i)
		}
		if r.Going != "good" && r.Going != "yielding" && r.Going != "soft" && r.Going != "heavy" {
			return fmt.Errorf("race %d has invalid going", i)
		}
		if r.Grade != "" && r.Grade != "G1" && r.Grade != "G2" && r.Grade != "G3" {
			return fmt.Errorf("race %d has invalid grade", i)
		}
		if (r.Grade == "G1" || r.Grade == "G2") && r.Division != 1 {
			return fmt.Errorf("race %d has invalid grade division", i)
		}
		if r.Grade != "" {
			gradeCounts[r.Grade]++
		}
		if r.FilliesPlanned {
			filliesPlanned++
		}
		if r.FilliesOnly {
			if !r.FilliesPlanned {
				return fmt.Errorf("race %d has unplanned restriction", i)
			}
			filliesCount++
		}
		if r.DistanceThreshold != 1 && r.DistanceThreshold != 0 && r.DistanceThreshold != -2 && r.DistanceThreshold != -5 {
			return fmt.Errorf("race %d has invalid aptitude threshold", i)
		}
		if r.Grade != "" {
			foundName := false
			for _, name := range gradeNames[r.Grade] {
				if name == r.Name {
					foundName = true
					break
				}
			}
			if !foundName {
				return fmt.Errorf("race %d has invalid grade name", i)
			}
		}
		if r.Cancelled {
			continue
		}
		seen := map[int]bool{}
		numbers := map[int]bool{}
		localD1 := 0
		for _, e := range r.Entries {
			h, ok := horses[e.HorseID]
			if !ok {
				return fmt.Errorf("race %d references unknown horse %d", i, e.HorseID)
			}
			if seen[e.HorseID] {
				return fmt.Errorf("race %d has duplicate horse", i)
			}
			seen[e.HorseID] = true
			if e.Number < 1 || e.Number > len(r.Entries) || numbers[e.Number] {
				return fmt.Errorf("race %d has invalid number", i)
			}
			numbers[e.Number] = true
			if h.Distance[DistanceGroup(r.Distance)] < r.DistanceThreshold {
				return fmt.Errorf("race %d horse below aptitude threshold", i)
			}
			if r.Division == 2 && h.Division != 2 || r.FilliesOnly && h.Sex != "female" {
				return fmt.Errorf("race %d has ineligible horse", i)
			}
			if h.Division == 1 {
				localD1++
				d1Starts++
			} else if h.Division == 2 {
				d2Starts++
			} else {
				return fmt.Errorf("invalid horse division")
			}
			for _, old := range prior {
				for _, entry := range old.Entries {
					if entry.HorseID == e.HorseID && c.conflicts(old, r) {
						return fmt.Errorf("horse %d violates rest interval", e.HorseID)
					}
				}
			}
		}
		if r.Division == 1 && localD1 < d1Minimum(len(r.Entries)) {
			return fmt.Errorf("race %d lacks D1 horses", i)
		}
		prior = append(prior, r)
	}
	if divisionCount < c.d1Min || divisionCount > c.d1Max {
		return fmt.Errorf("invalid weekly division count")
	}
	if filliesCount > 1 || filliesPlanned > 1 {
		return fmt.Errorf("too many fillies races")
	}
	planned := map[string]int{}
	for _, grade := range schedule.PlannedGrades {
		if grade != "G1" && grade != "G2" && grade != "G3" {
			return fmt.Errorf("invalid planned grade")
		}
		planned[grade]++
	}
	for _, grade := range []string{"G1", "G2", "G3"} {
		if gradeCounts[grade] != planned[grade] || planned[grade] > 1 {
			return fmt.Errorf("grade plan does not match races")
		}
	}
	if err := c.validateChallenges(master, schedule, history, horses); err != nil {
		return err
	}
	if d1Starts*24 > d2Starts*16 {
		return fmt.Errorf("D1 average exceeds D2 average")
	}
	return nil
}
