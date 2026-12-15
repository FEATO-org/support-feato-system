package racing

// ScheduleSearchTrace records generation work, including attempts that were
// discarded. A trace belongs to one GenerateScheduleVersion call.
type ScheduleSearchTrace struct {
	WeeklyAttempts              int
	Fallback                    bool
	LocalAttempts               int
	LineupAlternatives          int
	ComparableLineups           int
	SelectedAlternatives        int
	Pools                       []ScheduleCandidatePool
	ChallengeProposals          int `json:",omitempty"`
	ChallengeInvalidated        int `json:",omitempty"`
	ChallengeBeforeOptimization int `json:",omitempty"`
	ChallengeFinal              int `json:",omitempty"`
	ChallengeReplaced           int `json:",omitempty"`
	ChallengeFallbacks          int `json:",omitempty"`
}

// ScheduleCandidatePool counts horses after qualification and spacing checks.
// Counts lists the unrestricted pool, then the +1, 0, -2 and -5 pools. Within
// each row index 0 is D1 and index 1 is D2.
type ScheduleCandidatePool struct {
	TimeSlot       int
	SelectionOrder int
	Division       int
	FilliesOnly    bool
	Reason         string
	Counts         [5][2]int
}

type scheduleSearch struct {
	scheduleCalendar
	version string
	trace   *ScheduleSearchTrace
}

func supportedScheduleVersion(version string) bool {
	return version == LegacyScheduleVersion || optimizedSchedule(version)
}

func optimizedSchedule(version string) bool {
	return version == OptimizedScheduleVersion || challengeSchedule(version)
}

func challengeSchedule(version string) bool {
	return version == V9ScheduleVersion || version == SlotScheduleVersion
}

func SupportsScheduleVersion(version string) bool { return supportedScheduleVersion(version) }

func (s scheduleSearch) poolObserver(race Race, slot, order int, reason string) func([]Horse, int) {
	if s.trace == nil {
		return nil
	}
	return func(eligible []Horse, distanceGroup int) {
		pool := ScheduleCandidatePool{TimeSlot: slot, SelectionOrder: order, Division: race.Division, FilliesOnly: race.FilliesOnly, Reason: reason}
		for _, horse := range eligible {
			division := horse.Division - 1
			pool.Counts[0][division]++
			for i, threshold := range [...]int{1, 0, -2, -5} {
				if horse.Distance[distanceGroup] >= threshold {
					pool.Counts[i+1][division]++
				}
			}
		}
		s.trace.Pools = append(s.trace.Pools, pool)
	}
}
