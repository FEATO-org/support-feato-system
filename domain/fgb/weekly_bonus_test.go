package fgb

import (
	"math"
	"testing"
)

func TestWeeklyBonus(t *testing.T) {
	for profit, want := range map[int64]int64{
		math.MinInt64: 0, -1: 0, 0: 0, 999: 0, 1000: 500, 1001: 500, 4999: 500, 5000: 1500, 5001: 1500, math.MaxInt64: 1500,
	} {
		if got := WeeklyBonus(profit); got != want {
			t.Errorf("profit=%d: got %d, want %d", profit, got, want)
		}
	}
}
