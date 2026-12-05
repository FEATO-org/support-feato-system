package usecase

import "testing"

func TestWeeklyWinRanksIncludesTiesWithinTopThree(t *testing.T) {
	rows := weeklyWinRanks(map[string]int{"a": 3, "b": 3, "c": 2, "d": 1})
	if len(rows) != 3 || rows[0].Rank != 1 || rows[1].Rank != 1 || rows[2].Rank != 3 {
		t.Fatalf("unexpected rankings: %+v", rows)
	}
}
