package racing

func selectionScore(distance int, diversity, opportunity float64, divisionMatch bool) float64 {
	score := 0.35*float64((distance+5)*10) + 0.35*diversity + 0.20*opportunity
	if divisionMatch {
		score += 10
	}
	return score
}

func opportunityScore(starts, maxStarts int) float64 {
	return 100.0 * float64(maxStarts-starts) / float64(maxStarts+1)
}

func divisionMaxStarts(horses []Horse, starts map[int]int) [3]int {
	var maximum [3]int
	for _, horse := range horses {
		maximum[horse.Division] = max(maximum[horse.Division], starts[horse.ID])
	}
	return maximum
}

// weeklySelectionScore uses the same weights as entry selection. It scores
// complete fields symmetrically and updates exposure after each race so that an
// exchange cannot win solely on the condition/overlap penalties.
func weeklySelectionScore(master Master, schedule Schedule, history []Schedule) float64 {
	horses := make(map[int]Horse, len(master.Horses))
	for _, horse := range master.Horses {
		horses[horse.ID] = horse
	}
	starts := make(map[int]int, len(horses))
	pairs := make(map[[2]int]int)
	startWindow := schedule.Week.AddDate(0, 0, -28)
	pairWindow := schedule.Week.AddDate(0, 0, -14)
	for _, week := range history {
		for _, race := range week.Races {
			if race.Cancelled || race.Start.Before(startWindow) {
				continue
			}
			addExposure(starts, pairs, race.Entries, !race.Start.Before(pairWindow))
		}
	}

	total := 0.0
	entries := 0
	for _, race := range schedule.Races {
		if race.Cancelled {
			continue
		}
		distance := DistanceGroup(race.Distance)
		maximum := divisionMaxStarts(master.Horses, starts)
		for _, entry := range race.Entries {
			horse := horses[entry.HorseID]
			diversity := 0.0
			for _, other := range race.Entries {
				if entry.HorseID != other.HorseID {
					diversity += pairScore(pairs[pairKey(entry.HorseID, other.HorseID)])
				}
			}
			diversity /= float64(len(race.Entries) - 1)
			opportunity := opportunityScore(starts[horse.ID], maximum[horse.Division])
			total += selectionScore(horse.Distance[distance], diversity, opportunity, horse.Division == race.Division)
			entries++
		}
		addExposure(starts, pairs, race.Entries, true)
	}
	if entries == 0 {
		return 0
	}
	return total / float64(entries)
}

func addExposure(starts map[int]int, pairs map[[2]int]int, entries []Entry, countPairs bool) {
	for i, entry := range entries {
		starts[entry.HorseID]++
		if countPairs {
			for _, other := range entries[i+1:] {
				pairs[pairKey(entry.HorseID, other.HorseID)]++
			}
		}
	}
}
