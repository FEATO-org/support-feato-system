package usecase

import (
	"errors"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

func TestRacingActivationCutoffs(t *testing.T) {
	monday := racing.WeekStart(time.Date(2026, 12, 5, 5, 27, 0, 0, time.UTC))
	schedule := racing.Schedule{Week: monday}
	for slot := range 14 {
		start := monday.AddDate(0, 0, slot/2)
		if slot%2 == 0 {
			start = start.Add(12*time.Hour + 30*time.Minute)
		} else {
			start = start.Add(21 * time.Hour)
		}
		schedule.Races = append(schedule.Races, racing.Race{Start: start})
	}
	for i, race := range schedule.Races {
		cutoff := race.Start.Add(-5 * time.Minute)
		for _, delta := range []time.Duration{-time.Microsecond, 0, time.Microsecond} {
			now := cutoff.Add(delta)
			preview, err := RacingActivationForSchedule(now, schedule)
			want := i + 1
			if delta >= 0 {
				want++
			}
			if want == 15 {
				if !errors.Is(err, ErrBettingClosed) || !RacingFirstScheduleWeek(now).Equal(monday.AddDate(0, 0, 7)) {
					t.Fatalf("after final cutoff at %v got %+v, %v", now, preview, err)
				}
				continue
			}
			if err != nil || preview.Slot != want || preview.Skipped != want-1 || preview.Races != 15-want {
				t.Fatalf("cutoff %d delta %v got %+v, %v", i+1, delta, preview, err)
			}
		}
	}
	schedule.Races[11].Cancelled = true
	preview, err := RacingActivationForSchedule(monday.AddDate(0, 0, 5).Add(14*time.Hour+27*time.Minute), schedule)
	if err != nil || preview.Slot != 13 || preview.Skipped != 12 || preview.Races != 2 {
		t.Fatalf("cancelled first available slot: %+v %v", preview, err)
	}
}

func TestRacingLoanStartCalendar(t *testing.T) {
	monday := racing.WeekStart(time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC))
	for _, tt := range []struct {
		name                           string
		activated, week, resumed, want time.Time
	}{
		{"same midnight", monday, monday, time.Time{}, monday},
		{"after midnight", monday.Add(time.Microsecond), monday, time.Time{}, monday.AddDate(0, 0, 1)},
		{"following week", monday.AddDate(0, 0, 6).Add(21 * time.Hour), monday.AddDate(0, 0, 7), time.Time{}, monday.AddDate(0, 0, 7)},
		{"after suspension", monday, monday, monday.Add(25 * time.Hour), monday.AddDate(0, 0, 2)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := RacingLoanStart(tt.activated, tt.week, tt.resumed); !got.Equal(tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}
