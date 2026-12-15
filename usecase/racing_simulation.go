package usecase

import (
	"context"
	"fmt"
	"math/rand"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

type RacingSimulation struct {
	MasterSeeds        int
	MasterErrors       []string
	SeasonSeeds        int
	WeeksPerSeed       int
	FirstSeed          int64
	MasterVersion      string
	ScheduleVersion    string
	CandidateAlgorithm string `json:",omitempty"`
	MasterElapsedMS    int64
	ScheduleElapsedMS  int64
	Seasons            []RacingSeasonMetrics
	Metrics            RacingMetrics
}

type RacingMetrics struct {
	Search                RacingSearchMetrics
	AttemptedWeeks        int
	FullWeeks             int
	InvalidWeeks          int
	FailedWeeks           int
	FirstWeekError        string
	UnobservedPlans       int
	EligibilityViolations int
	RestViolations        int
	CancelledSlots        int

	Races            int
	StandardFields   int
	D1Starts         int
	D2Starts         int
	D1HorseWeeks     int
	D2HorseWeeks     int
	D1RunsPerWeek    map[int]int
	D2RunsPerWeek    map[int]int
	FourWeekRuns     int
	AllHorsesRan     int
	InactiveFourWeek map[string]int // key is season seed and horse name

	DistanceThresholds   map[int]int
	MaxOverlapBySize     map[int]map[int]int
	ComparableBySize     map[int]int
	IdenticalFields      int
	ByFieldSizes         map[string]*PairMeasures
	D1RacesPerWeek       map[int]int
	D1EntrantsByRaceType map[string]map[int]int
	IntervalCounts       map[string]int
	AptitudeBySize       map[int]map[int]int
	LatestUnder48h       map[int]int
	PairOverlap          map[int]map[int]int
	LatestOverlap        map[int]map[int]int
	ComparisonCounts     map[int]map[int]int
	PriorPairMeetings    map[int]int
	RaceDivisions        map[int]int
	CourseDistances      map[string]int
	DistanceGroups       map[int]int
	Tracks               map[string]int
	Directions           map[string]int
	Going                map[string]int
	GradeCounts          map[string]int
	GradePlanned         map[string]int
	FilliesPlanned       int
	FilliesHeld          int
	FilliesReplaced      int
}

type PairMeasures struct {
	Pairs           int
	Common          map[int]int
	JaccardSum      float64
	CurrentShareSum float64
	PriorShareSum   float64
	Identical       int
	OneReplacement  int
}

func newRacingMetrics() RacingMetrics {
	return RacingMetrics{
		IntervalCounts:       make(map[string]int),
		AptitudeBySize:       make(map[int]map[int]int),
		LatestUnder48h:       make(map[int]int),
		ByFieldSizes:         make(map[string]*PairMeasures),
		D1RacesPerWeek:       make(map[int]int),
		D1EntrantsByRaceType: make(map[string]map[int]int),
		PairOverlap:          make(map[int]map[int]int),
		LatestOverlap:        make(map[int]map[int]int),
		ComparisonCounts:     make(map[int]map[int]int),
		D1RunsPerWeek:        make(map[int]int), D2RunsPerWeek: make(map[int]int),
		InactiveFourWeek: make(map[string]int), DistanceThresholds: make(map[int]int),
		MaxOverlapBySize: make(map[int]map[int]int), ComparableBySize: make(map[int]int),
		PriorPairMeetings: make(map[int]int), RaceDivisions: make(map[int]int),
		CourseDistances: make(map[string]int), DistanceGroups: make(map[int]int),
		Tracks: make(map[string]int), Directions: make(map[string]int), Going: make(map[string]int),
		GradeCounts: make(map[string]int), GradePlanned: make(map[string]int),
	}
}

func SimulateRacing(ctx context.Context, masterSeeds, seasonSeeds, weeks int, firstSeed int64) (RacingSimulation, error) {
	return SimulateRacingVersion(ctx, masterSeeds, seasonSeeds, weeks, firstSeed, racing.ScheduleVersion)
}

// SimulateRacingVersion compares supported schedule versions on the same seed series.
func SimulateRacingVersion(ctx context.Context, masterSeeds, seasonSeeds, weeks int, firstSeed int64, version string) (RacingSimulation, error) {
	if version != racing.LegacyScheduleVersion && version != racing.OptimizedScheduleVersion {
		return RacingSimulation{}, fmt.Errorf("unsupported schedule version %q", version)
	}
	report := RacingSimulation{
		MasterSeeds: masterSeeds, SeasonSeeds: seasonSeeds, WeeksPerSeed: weeks,
		FirstSeed: firstSeed, Metrics: newRacingMetrics(), ScheduleVersion: version,
	}
	if version == racing.OptimizedScheduleVersion {
		report.CandidateAlgorithm = "p011-lineups-replacements-and-d1-frequency"
	}
	started := time.Now()
	for i := 0; i < masterSeeds; i++ {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		seed := firstSeed + int64(i)
		master, err := racing.GenerateMaster(seed)
		if err == nil {
			report.MasterVersion = master.Version
			err = racing.ValidateMaster(master)
		}
		if err != nil {
			report.MasterErrors = append(report.MasterErrors, fmt.Sprintf("seed %d: %v", seed, err))
		}
	}
	report.MasterElapsedMS = time.Since(started).Milliseconds()
	started = time.Now()
	for i := 0; i < seasonSeeds; i++ {
		seed := firstSeed + int64(i)
		master, err := racing.GenerateMaster(seed)
		if err != nil {
			return report, fmt.Errorf("generate season master for seed %d: %w", seed, err)
		}
		report.MasterVersion = master.Version
		before := report.Metrics.seasonSnapshot(seed)
		seasonStarted := time.Now()
		starts := make(map[int][4]int, len(master.Horses))
		if err := simulateRacingSeasonsWith(ctx, master, seed, weeks, &report.Metrics, version, starts); err != nil {
			return report, err
		}
		season := report.Metrics.seasonSnapshot(seed).difference(before)
		season.ElapsedMS = time.Since(seasonStarted).Milliseconds()
		season.recordHorseStarts(master, starts)
		report.Seasons = append(report.Seasons, season)
	}
	report.ScheduleElapsedMS = time.Since(started).Milliseconds()
	return report, nil
}

type racingObservedWeek struct {
	races  []racing.Race
	counts map[int]int
}

// 通常の RecentRacingSchedules と同じ期間を番組生成器に渡す。
func appendRacingSchedule(history []racing.Schedule, schedule racing.Schedule) []racing.Schedule {
	history = append(history, schedule)
	return history[max(0, len(history)-8):]
}

func simulateRacingSeasons(ctx context.Context, master racing.Master, seed int64, weeks int, metrics *RacingMetrics) error {
	return simulateRacingSeasonsWith(ctx, master, seed, weeks, metrics, racing.ScheduleVersion, nil)
}

func simulateRacingSeasonsWith(ctx context.Context, master racing.Master, seed int64, weeks int, metrics *RacingMetrics, version string, starts map[int][4]int) error {
	week := racing.WeekStart(time.Date(2027, 1, 4, 3, 0, 0, 0, time.UTC))
	random := rand.New(rand.NewSource(seed))
	var history []racing.Schedule
	var observations []racingObservedWeek
	lastStart := make(map[int]time.Time)
	horses := make(map[int]racing.Horse)
	for _, horse := range master.Horses {
		horses[horse.ID] = horse
	}
	for i := 0; i < weeks; i, week = i+1, week.AddDate(0, 0, 7) {
		if err := ctx.Err(); err != nil {
			return err
		}
		metrics.AttemptedWeeks++
		var trace *racing.ScheduleSearchTrace
		if starts != nil {
			trace = &racing.ScheduleSearchTrace{}
		}
		schedule, err := racing.GenerateScheduleVersion(ctx, master, week, random.Int63(), history, version, trace)
		if trace != nil {
			metrics.Search.observe(*trace)
		}
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			metrics.FailedWeeks++
			metrics.UnobservedPlans++
			if metrics.FirstWeekError == "" {
				metrics.FirstWeekError = fmt.Sprintf("seed %d, %s: %v", seed, week.Format("2006-01-02"), err)
			}
			schedule = racing.Schedule{Week: week}
		} else {
			for _, grade := range schedule.PlannedGrades {
				metrics.GradePlanned[grade]++
			}
			for _, race := range schedule.Races {
				if race.FilliesPlanned {
					metrics.FilliesPlanned++
				}
			}
			metrics.observeEntryRules(master, schedule, history)
			if err := racing.ValidateSchedule(master, schedule, history); err != nil {
				metrics.InvalidWeeks++
				if metrics.FirstWeekError == "" {
					metrics.FirstWeekError = fmt.Sprintf("seed %d, %s: %v", seed, week.Format("2006-01-02"), err)
				}
				schedule = racing.Schedule{Week: week}
			}
		}
		for _, race := range schedule.Races {
			if race.Cancelled {
				continue
			}
			size := len(race.Entries)
			if metrics.AptitudeBySize[size] == nil {
				metrics.AptitudeBySize[size] = make(map[int]int)
			}
			for _, entry := range race.Entries {
				distanceGroup := racing.DistanceGroup(race.Distance)
				metrics.AptitudeBySize[size][horses[entry.HorseID].Distance[distanceGroup]]++
				if starts != nil {
					counts := starts[entry.HorseID]
					counts[distanceGroup]++
					starts[entry.HorseID] = counts
				}
				age := race.Start.Sub(lastStart[entry.HorseID])
				switch {
				case lastStart[entry.HorseID].IsZero():
					metrics.IntervalCounts["first"]++
				case age < 24*time.Hour:
					metrics.IntervalCounts["under1d"]++
				case age < 48*time.Hour:
					metrics.IntervalCounts["1d-<2d"]++
				case age <= 120*time.Hour:
					metrics.IntervalCounts["2d-5d"]++
				case age <= 168*time.Hour:
					metrics.IntervalCounts[">5d-7d"]++
				case age <= 336*time.Hour:
					metrics.IntervalCounts[">7d-14d"]++
				default:
					metrics.IntervalCounts[">14d"]++
				}
				lastStart[entry.HorseID] = race.Start
			}
		}
		history = appendRacingSchedule(history, schedule)

		observations = append(observations, metrics.observeWeek(master, seed, schedule, observations))
		if len(observations) > 3 {
			observations = observations[1:]
		}
	}
	return nil
}

type racingPair struct {
	first  int
	second int
}

func entryPair(a, b racing.Entry) racingPair {
	return racingPair{min(a.HorseID, b.HorseID), max(a.HorseID, b.HorseID)}
}

func (m *RacingMetrics) observeWeek(master racing.Master, seed int64, schedule racing.Schedule, recent []racingObservedWeek) racingObservedWeek {
	observed := racingObservedWeek{counts: make(map[int]int, len(master.Horses))}
	courses := make(map[int]racing.Course, len(master.Courses))
	for _, course := range master.Courses {
		courses[course.ID] = course
	}
	pairs := make(map[racingPair]int)
	var comparable []racing.Race
	for _, week := range recent[max(0, len(recent)-2):] {
		for _, race := range week.races {
			comparable = append(comparable, race)
			for i, entry := range race.Entries {
				for _, other := range race.Entries[i+1:] {
					pairs[entryPair(entry, other)]++
				}
			}
		}
	}
	divisionOneRaces := 0
	horseDivision := make(map[int]int)
	for _, h := range master.Horses {
		horseDivision[h.ID] = h.Division
	}
	for _, race := range schedule.Races {
		if !race.Cancelled && race.Division == 1 {
			divisionOneRaces++
			n := 0
			for _, e := range race.Entries {
				if horseDivision[e.HorseID] == 1 {
					n++
				}
			}
			key := "ordinary"
			if race.FilliesOnly {
				key = "fillies"
			} else if race.FilliesPlanned {
				key = "replacement"
			}
			if m.D1EntrantsByRaceType[key] == nil {
				m.D1EntrantsByRaceType[key] = make(map[int]int)
			}
			m.D1EntrantsByRaceType[key][n]++
		}
		if race.Cancelled {
			m.CancelledSlots++
			continue
		}
		observed.races = append(observed.races, race)
		course := courses[race.CourseID]
		fieldSize := len(race.Entries)
		m.Races++
		m.RaceDivisions[race.Division]++
		if (race.Division == 1 && fieldSize == 8) || (race.Division == 2 && fieldSize == 6) {
			m.StandardFields++
		}
		m.Tracks[course.Name]++
		m.CourseDistances[fmt.Sprintf("%s/%dm", course.Name, race.Distance)]++
		m.Directions[course.Direction]++
		m.DistanceGroups[racing.DistanceGroup(race.Distance)]++
		m.Going[race.Going]++
		m.DistanceThresholds[race.DistanceThreshold]++
		if race.Grade != "" {
			m.GradeCounts[race.Grade]++
		}
		if race.FilliesOnly {
			m.FilliesHeld++
		} else if race.FilliesPlanned {
			m.FilliesReplaced++
		}

		for i, entry := range race.Entries {
			observed.counts[entry.HorseID]++
			for _, other := range race.Entries[i+1:] {
				key := entryPair(entry, other)
				m.PriorPairMeetings[pairs[key]]++
				pairs[key]++
			}
		}
		m.observeOverlap(race, comparable)
		comparable = append(comparable, race)
	}
	m.D1RacesPerWeek[divisionOneRaces]++
	if len(observed.races) == 14 {
		m.FullWeeks++
	}
	if len(recent) == 3 {
		m.FourWeekRuns++
	}
	allRan := true
	for _, horse := range master.Horses {
		count := observed.counts[horse.ID]
		if horse.Division == 1 {
			m.D1HorseWeeks++
			m.D1Starts += count
			m.D1RunsPerWeek[count]++
		} else {
			m.D2HorseWeeks++
			m.D2Starts += count
			m.D2RunsPerWeek[count]++
		}
		if len(recent) == 3 && count+recent[0].counts[horse.ID]+recent[1].counts[horse.ID]+recent[2].counts[horse.ID] == 0 {
			allRan = false
			m.InactiveFourWeek[fmt.Sprintf("%d/%s", seed, horse.Name)]++
		}
	}
	if allRan && len(recent) == 3 {
		m.AllHorsesRan++
	}
	return observed
}

func (m *RacingMetrics) observeOverlap(race racing.Race, previous []racing.Race) {
	fieldSize := len(race.Entries)
	found := false
	identical := false
	largest := 0
	count, latest := 0, 0
	var latestStart time.Time
	observe := func(metric map[int]map[int]int, value int) {
		if metric[fieldSize] == nil {
			metric[fieldSize] = make(map[int]int)
		}
		metric[fieldSize][value]++
	}
	for _, other := range previous {
		if race.Division != other.Division || racing.DistanceGroup(race.Distance) != racing.DistanceGroup(other.Distance) {
			continue
		}
		found = true
		shared := 0
		for _, entry := range race.Entries {
			for _, old := range other.Entries {
				if entry.HorseID == old.HorseID {
					shared++
					break
				}
			}
		}
		largest = max(largest, shared)
		count++
		latest = shared
		latestStart = other.Start
		observe(m.PairOverlap, shared)
		otherSize := len(other.Entries)
		key := fmt.Sprintf("%d/%d", fieldSize, otherSize)
		measures := m.ByFieldSizes[key]
		if measures == nil {
			measures = &PairMeasures{Common: make(map[int]int)}
			m.ByFieldSizes[key] = measures
		}
		measures.Pairs++
		measures.Common[shared]++
		measures.JaccardSum += float64(shared) / float64(fieldSize+otherSize-shared)
		measures.CurrentShareSum += float64(shared) / float64(fieldSize)
		measures.PriorShareSum += float64(shared) / float64(otherSize)
		if fieldSize == otherSize && shared == fieldSize {
			measures.Identical++
		}
		if fieldSize == otherSize && shared == fieldSize-1 {
			measures.OneReplacement++
		}
		identical = identical || shared == fieldSize && shared == len(other.Entries)
	}
	if found {
		observe(m.LatestOverlap, latest)
		if race.Start.Sub(latestStart) < 48*time.Hour {
			m.LatestUnder48h[fieldSize]++
		}
		observe(m.ComparisonCounts, count)
		m.ComparableBySize[fieldSize]++
		if m.MaxOverlapBySize[fieldSize] == nil {
			m.MaxOverlapBySize[fieldSize] = make(map[int]int)
		}
		m.MaxOverlapBySize[fieldSize][largest]++
	}
	if identical {
		m.IdenticalFields++
	}
}

// observeEntryRules counts violations in the returned program separately from
// the generator's validator, including the previous week's final starts.
func (m *RacingMetrics) observeEntryRules(master racing.Master, schedule racing.Schedule, history []racing.Schedule) {
	horses := make(map[int]racing.Horse, len(master.Horses))
	for _, horse := range master.Horses {
		horses[horse.ID] = horse
	}
	latest := make(map[int]racing.Race)
	if len(history) > 0 {
		for _, race := range history[len(history)-1].Races {
			if race.Cancelled {
				continue
			}
			for _, entry := range race.Entries {
				if race.Start.After(latest[entry.HorseID].Start) {
					latest[entry.HorseID] = race
				}
			}
		}
	}
	divOneMinimum := map[int]int{4: 3, 5: 4, 6: 4, 7: 5, 8: 6}
	for _, race := range schedule.Races {
		if race.Cancelled {
			continue
		}
		d1 := 0
		seen := make(map[int]bool, len(race.Entries))
		for _, entry := range race.Entries {
			horse, exists := horses[entry.HorseID]
			if !exists || seen[entry.HorseID] || race.Division == 2 && horse.Division != 2 || race.FilliesOnly && horse.Sex != "female" {
				m.EligibilityViolations++
			}
			seen[entry.HorseID] = true
			if horse.Division == 1 {
				d1++
			}
			if prior, ok := latest[entry.HorseID]; ok {
				conflict := race.Start.Sub(prior.Start) < 24*time.Hour
				if schedule.Version == racing.SlotScheduleVersion {
					priorSlot, slot := prior.ScheduledStart, race.ScheduledStart
					if priorSlot.IsZero() {
						priorSlot = prior.Start
					}
					if slot.IsZero() {
						slot = race.Start
					}
					conflict = racing.NextRaceSlot(priorSlot).Equal(slot) ||
						prior.Start.In(financeJST).Format(financeDate) == race.Start.In(financeJST).Format(financeDate)
				}
				if conflict {
					m.RestViolations++
				}
			}
			latest[entry.HorseID] = race
		}
		if race.Division == 1 && d1 < divOneMinimum[len(race.Entries)] {
			m.EligibilityViolations++
		}
	}
}
