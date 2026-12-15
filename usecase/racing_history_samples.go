package usecase

import "github.com/FEATO-org/support-feato-system/domain/racing"

// 分母は成立した延べ出走。観測0件と0勝の区別を保ち、偏りは採否に使わない。
type RacingHistorySample struct {
	Starts, Wins int
	WinRate      *float64
}

type RacingHistorySamples struct {
	ByHorse, ByMeters, ByDistanceGroup, ByDivision map[int]RacingHistorySample
	ByDirection, ByGoing, ByWeather                map[string]RacingHistorySample
}

func newHistorySamples(master racing.Master) RacingHistorySamples {
	samples := RacingHistorySamples{
		ByHorse: map[int]RacingHistorySample{}, ByMeters: map[int]RacingHistorySample{},
		ByDistanceGroup: map[int]RacingHistorySample{}, ByDivision: map[int]RacingHistorySample{}, ByDirection: map[string]RacingHistorySample{},
		ByGoing:   map[string]RacingHistorySample{"good": {}, "yielding": {}, "soft": {}, "heavy": {}},
		ByWeather: map[string]RacingHistorySample{"unknown": {}},
	}
	for _, h := range master.Horses {
		samples.ByHorse[h.ID] = RacingHistorySample{}
	}
	for _, c := range master.Courses {
		for _, m := range c.Distances {
			samples.ByMeters[m] = RacingHistorySample{}
			samples.ByDistanceGroup[racing.DistanceGroup(m)] = RacingHistorySample{}
		}
	}
	return samples
}

func addHistorySample[K comparable](bucket map[K]RacingHistorySample, key K, won bool) {
	s := bucket[key]
	s.Starts++
	if won {
		s.Wins++
	}
	s.WinRate = racingRatio(s.Wins, s.Starts)
	bucket[key] = s
}

func (s *RacingHistorySamples) observe(input racing.EngineInput, result racing.EngineResult) {
	for _, finish := range result.Finish {
		won := finish.Rank == 1
		addHistorySample(s.ByHorse, finish.HorseID, won)
		addHistorySample(s.ByMeters, input.Race.Distance, won)
		addHistorySample(s.ByDistanceGroup, racing.DistanceGroup(input.Race.Distance), won)
		addHistorySample(s.ByDivision, input.Race.Division, won)
		addHistorySample(s.ByDirection, input.Course.Direction, won)
		addHistorySample(s.ByGoing, input.Race.Going, won)
		addHistorySample(s.ByWeather, "unknown", won)
	}
}
