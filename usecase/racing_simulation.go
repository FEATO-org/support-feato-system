package usecase

import (
	"context"
	"fmt"
	"math/rand"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

type RacingSimulation struct {
	MasterSeeds       int
	MasterErrors      []string
	SeasonSeeds       int
	WeeksPerSeed      int
	FirstSeed         int64
	MasterVersion     string
	ScheduleVersion   string
	MasterElapsedMS   int64
	ScheduleElapsedMS int64
	Metrics           RacingMetrics
}

type RacingMetrics struct {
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

	DistanceThresholds map[int]int
	MaxOverlapBySize   map[int]map[int]int
	ComparableBySize   map[int]int
	IdenticalFields    int
	PriorPairMeetings  map[int]int
	RaceDivisions      map[int]int
	CourseDistances    map[string]int
	DistanceGroups     map[int]int
	Tracks             map[string]int
	Directions         map[string]int
	Going              map[string]int
	GradeCounts        map[string]int
	GradePlanned       map[string]int
	FilliesPlanned     int
	FilliesHeld        int
}

func newRacingMetrics() RacingMetrics {
	return RacingMetrics{
		D1RunsPerWeek: make(map[int]int), D2RunsPerWeek: make(map[int]int),
		InactiveFourWeek: make(map[string]int), DistanceThresholds: make(map[int]int),
		MaxOverlapBySize: make(map[int]map[int]int), ComparableBySize: make(map[int]int),
		PriorPairMeetings: make(map[int]int), RaceDivisions: make(map[int]int),
		CourseDistances: make(map[string]int), DistanceGroups: make(map[int]int),
		Tracks: make(map[string]int), Directions: make(map[string]int), Going: make(map[string]int),
		GradeCounts: make(map[string]int), GradePlanned: make(map[string]int),
	}
}

func SimulateRacing(ctx context.Context, masterSeeds, seasonSeeds, weeks int, firstSeed int64) (RacingSimulation, error) {
	report := RacingSimulation{
		MasterSeeds: masterSeeds, SeasonSeeds: seasonSeeds, WeeksPerSeed: weeks,
		FirstSeed: firstSeed, Metrics: newRacingMetrics(),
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
		if err := simulateRacingSeasons(ctx, master, seed, weeks, &report.Metrics); err != nil {
			return report, err
		}
	}
	report.ScheduleVersion = racing.ScheduleVersion
	report.ScheduleElapsedMS = time.Since(started).Milliseconds()
	return report, nil
}

type racingObservedWeek struct {
	races  []racing.Race
	counts map[int]int
}

func simulateRacingSeasons(ctx context.Context, master racing.Master, seed int64, weeks int, metrics *RacingMetrics) error {
	week := racing.WeekStart(time.Date(2027, 1, 4, 3, 0, 0, 0, time.UTC))
	random := rand.New(rand.NewSource(seed))
	var history []racing.Schedule
	var observations []racingObservedWeek
	for i := 0; i < weeks; i, week = i+1, week.AddDate(0, 0, 7) {
		if err := ctx.Err(); err != nil {
			return err
		}
		metrics.AttemptedWeeks++
		schedule, err := racing.GenerateSchedule(ctx, master, week, random.Int63(), history)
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
		history = append(history, schedule)
		if len(history) > 8 {
			history = history[1:]
		}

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
	for _, race := range schedule.Races {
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
		identical = identical || shared == fieldSize && shared == len(other.Entries)
	}
	if found {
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
	latest := make(map[int]time.Time)
	if len(history) > 0 {
		for _, race := range history[len(history)-1].Races {
			if race.Cancelled {
				continue
			}
			for _, entry := range race.Entries {
				if race.Start.After(latest[entry.HorseID]) {
					latest[entry.HorseID] = race.Start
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
			if start, ok := latest[entry.HorseID]; ok && race.Start.Sub(start) < 24*time.Hour {
				m.RestViolations++
			}
			latest[entry.HorseID] = race.Start
		}
		if race.Division == 1 && d1 < divOneMinimum[len(race.Entries)] {
			m.EligibilityViolations++
		}
	}
}
