package racing

import (
	"fmt"
	"math"
	"math/rand"
	"time"
)

const (
	challengeInitialFallback = "initial-shortlist"
	challengeFinalFallback   = "final-shortlist"
)

// DefaultScheduleVersion keeps the existing default for an already-confirmed
// legacy master. A newly initialized V9 master uses the V9 schedule.
func DefaultScheduleVersion(masterVersion string) string {
	if masterVersion == V9MasterVersion {
		return V9ScheduleVersion
	}
	return LegacyScheduleVersion
}

func challengeScore(h Horse, group int) int {
	weights := [4][5]int{{35, 10, 30, 10, 15}, {30, 15, 25, 15, 15}, {25, 25, 20, 15, 15}, {15, 40, 15, 15, 15}}
	score := 150 * h.Distance[group]
	for i, value := range h.Abilities {
		score += weights[group][i] * value
	}
	return score
}

func challengeShortlist(horses []Horse, group, threshold int, exclude func(Horse) bool) [3]int {
	var ids, scores [3]int
	for _, horse := range horses {
		if horse.Division != 2 || horse.Distance[group] < threshold || exclude != nil && exclude(horse) {
			continue
		}
		score := challengeScore(horse, group)
		for i, id := range ids {
			if id == 0 || score > scores[i] || score == scores[i] && horse.ID < id {
				copy(ids[i+1:], ids[i:])
				copy(scores[i+1:], scores[i:])
				ids[i], scores[i] = horse.ID, score
				break
			}
		}
	}
	return ids
}

func shortlisted(ids [3]int, id int) bool {
	return id != 0 && (ids[0] == id || ids[1] == id || ids[2] == id)
}

func betterEntrant(score float64, tie int, bestScore float64, bestTie int, rng *rand.Rand) bool {
	return score > bestScore+1e-9 || math.Abs(score-bestScore) < 1e-9 &&
		(tie > bestTie || tie == bestTie && rng.Intn(2) == 0)
}

// Compare the published lineup to the available pool when all other fixed
// slots are held constant. Scheduled slots exclude conflicting entries, never
// influence Q. Actual prior starts are fixed by the supplied history.
func finalChallengeShortlist(master Master, race Race, schedule Schedule, history []Schedule) [3]int {
	blocked := make(map[int]bool)
	check := func(other Race) {
		if other.Cancelled || other.Start.Equal(race.Start) ||
			!sameDate(other.Start, race.Start) && absDuration(other.Start.Sub(race.Start)) >= 24*time.Hour {
			return
		}
		for _, entry := range other.Entries {
			blocked[entry.HorseID] = true
		}
	}
	for _, old := range history {
		for _, other := range old.Races {
			check(other)
		}
	}
	for _, other := range schedule.Races {
		check(other)
	}
	return challengeShortlist(master.Horses, DistanceGroup(race.Distance), race.DistanceThreshold, func(h Horse) bool {
		return blocked[h.ID] || race.FilliesOnly && h.Sex != "female"
	})
}

func reconcileChallenges(master Master, schedule *Schedule, history []Schedule, trace *ScheduleSearchTrace) {
	if schedule.Version != V9ScheduleVersion {
		return
	}
	divisions := make(map[int]int, len(master.Horses))
	for _, h := range master.Horses {
		divisions[h.ID] = h.Division
	}
	for i := range schedule.Races {
		race := &schedule.Races[i]
		if race.Division != 1 || race.Cancelled {
			continue
		}
		hasD2, selected := false, false
		for j := range race.Entries {
			entry := &race.Entries[j]
			hasD2 = hasD2 || divisions[entry.HorseID] == 2
			if !entry.Challenge {
				continue
			}
			if trace != nil {
				trace.ChallengeProposals++
			}
			if shortlisted(finalChallengeShortlist(master, *race, *schedule, history), entry.HorseID) {
				selected = true
				continue
			}
			entry.Challenge = false
			race.ChallengeFallback = challengeFinalFallback
			if trace != nil {
				trace.ChallengeInvalidated++
			}
		}
		if hasD2 && !selected && race.ChallengeFallback == "" {
			race.ChallengeFallback = challengeInitialFallback
		}
	}
}

func validateChallenges(master Master, schedule Schedule, history []Schedule, horses map[int]Horse) error {
	for i, race := range schedule.Races {
		d2, marked := 0, 0
		for _, entry := range race.Entries {
			if horses[entry.HorseID].Division == 2 {
				d2++
			}
			if !entry.Challenge {
				continue
			}
			marked++
			if schedule.Version != V9ScheduleVersion || race.Division != 1 || marked > 1 ||
				horses[entry.HorseID].Division != 2 ||
				!shortlisted(finalChallengeShortlist(master, race, schedule, history), entry.HorseID) {
				return fmt.Errorf("race %d has invalid challenge selection", i)
			}
		}
		wantFallback := schedule.Version == V9ScheduleVersion && race.Division == 1 && d2 > 0 && marked == 0
		hasFallback := race.ChallengeFallback == challengeInitialFallback || race.ChallengeFallback == challengeFinalFallback
		if wantFallback != hasFallback || !hasFallback && race.ChallengeFallback != "" {
			return fmt.Errorf("race %d has inconsistent challenge fallback", i)
		}
	}
	return nil
}

func challengeIDs(schedule Schedule) map[int]int {
	ids := make(map[int]int)
	if schedule.Version == V9ScheduleVersion {
		for i, race := range schedule.Races {
			for _, entry := range race.Entries {
				if entry.Challenge {
					ids[i] = entry.HorseID
				}
			}
		}
	}
	return ids
}

func recordChallenges(trace *ScheduleSearchTrace, before, final Schedule) {
	if trace != nil && final.Version == V9ScheduleVersion {
		recordChallengeCounts(trace, challengeIDs(before), final)
	}
}

func recordChallengeCounts(trace *ScheduleSearchTrace, before map[int]int, final Schedule) {
	if trace == nil || final.Version != V9ScheduleVersion {
		return
	}
	trace.ChallengeBeforeOptimization = len(before)
	for i, id := range challengeIDs(final) {
		trace.ChallengeFinal++
		if before[i] != id {
			trace.ChallengeReplaced++
		}
	}
	for _, race := range final.Races {
		if race.ChallengeFallback != "" {
			trace.ChallengeFallbacks++
		}
	}
}
