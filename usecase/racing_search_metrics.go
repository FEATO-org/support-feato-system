package usecase

import (
	"fmt"
	"math"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

type RacingSearchMetrics struct {
	WeeklyAttempts       int
	Fallbacks            int
	LocalAttempts        int
	LineupAlternatives   int
	ComparableLineups    int
	SelectedAlternatives int
	Pools                map[string]*RacingPoolMetrics
}

type RacingPoolMetrics struct {
	Selections int
	Totals     [5][2]int
}

func (m *RacingSearchMetrics) observe(trace racing.ScheduleSearchTrace) {
	m.WeeklyAttempts += trace.WeeklyAttempts
	if trace.Fallback {
		m.Fallbacks++
	}
	m.LocalAttempts += trace.LocalAttempts
	m.LineupAlternatives += trace.LineupAlternatives
	m.ComparableLineups += trace.ComparableLineups
	m.SelectedAlternatives += trace.SelectedAlternatives
	if m.Pools == nil {
		m.Pools = make(map[string]*RacingPoolMetrics)
	}
	for _, pool := range trace.Pools {
		key := fmt.Sprintf("order=%d/slot=%d/D%d/fillies=%t/%s", pool.SelectionOrder, pool.TimeSlot, pool.Division, pool.FilliesOnly, pool.Reason)
		totals := m.Pools[key]
		if totals == nil {
			totals = &RacingPoolMetrics{}
			m.Pools[key] = totals
		}
		totals.Selections++
		for i, counts := range pool.Counts {
			for j, count := range counts {
				totals.Totals[i][j] += count
			}
		}
	}
}

type RacingSeasonMetrics struct {
	Seed                     int64
	ElapsedMS                int64
	Weeks                    int
	FullWeeks                int
	D1Starts                 int
	D2Starts                 int
	D1HorseWeeks             int
	D2HorseWeeks             int
	Compared6                int
	Compared8                int
	Overlap6AtLeast4         int
	Overlap8AtLeast6         int
	StartsByHorseAndDistance map[int][4]int
	StartsStdDevByDivision   [2]float64
}

func (m *RacingMetrics) seasonSnapshot(seed int64) RacingSeasonMetrics {
	return RacingSeasonMetrics{
		Seed: seed, Weeks: m.AttemptedWeeks, FullWeeks: m.FullWeeks,
		D1Starts: m.D1Starts, D2Starts: m.D2Starts, D1HorseWeeks: m.D1HorseWeeks, D2HorseWeeks: m.D2HorseWeeks,
		Compared6: m.ComparableBySize[6], Compared8: m.ComparableBySize[8],
		Overlap6AtLeast4: m.MaxOverlapBySize[6][4] + m.MaxOverlapBySize[6][5] + m.MaxOverlapBySize[6][6],
		Overlap8AtLeast6: m.MaxOverlapBySize[8][6] + m.MaxOverlapBySize[8][7] + m.MaxOverlapBySize[8][8],
	}
}

func (m RacingSeasonMetrics) difference(before RacingSeasonMetrics) RacingSeasonMetrics {
	m.Weeks -= before.Weeks
	m.FullWeeks -= before.FullWeeks
	m.D1Starts -= before.D1Starts
	m.D2Starts -= before.D2Starts
	m.D1HorseWeeks -= before.D1HorseWeeks
	m.D2HorseWeeks -= before.D2HorseWeeks
	m.Compared6 -= before.Compared6
	m.Compared8 -= before.Compared8
	m.Overlap6AtLeast4 -= before.Overlap6AtLeast4
	m.Overlap8AtLeast6 -= before.Overlap8AtLeast6
	return m
}

func (m *RacingSeasonMetrics) recordHorseStarts(master racing.Master, starts map[int][4]int) {
	m.StartsByHorseAndDistance = starts
	var count, sum, squares [2]int
	for _, horse := range master.Horses {
		byDistance := starts[horse.ID]
		starts[horse.ID] = byDistance
		total := byDistance[0] + byDistance[1] + byDistance[2] + byDistance[3]
		division := horse.Division - 1
		count[division]++
		sum[division] += total
		squares[division] += total * total
	}
	for i, n := range count {
		if n != 0 {
			mean := float64(sum[i]) / float64(n)
			m.StartsStdDevByDivision[i] = math.Sqrt(max(0, float64(squares[i])/float64(n)-mean*mean))
		}
	}
}
