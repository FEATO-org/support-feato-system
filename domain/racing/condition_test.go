package racing

import (
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestClassifyRest(t *testing.T) {
	start := time.Date(2027, 1, 10, 15, 0, 0, 0, time.UTC)
	if got, err := ClassifyRest(start, nil); got != RestDebut || err != nil {
		t.Fatalf("debut = %q, %v", got, err)
	}
	for _, tc := range []struct {
		elapsed time.Duration
		want    RestInterval
	}{
		{-time.Hour, ""}, {conditionDay - time.Nanosecond, ""},
		{conditionDay, RestShort}, {2*conditionDay - time.Nanosecond, RestShort},
		{2 * conditionDay, RestStandard}, {5 * conditionDay, RestStandard}, {5*conditionDay + time.Nanosecond, RestMedium},
		{7 * conditionDay, RestMedium}, {7*conditionDay + time.Nanosecond, RestLong},
		{14 * conditionDay, RestLong}, {14*conditionDay + time.Nanosecond, RestExtended},
	} {
		previous := start.Add(-tc.elapsed).In(jst)
		got, err := ClassifyRest(start, &previous)
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("%s: interval = %q, %v, want %q", tc.elapsed, got, err, tc.want)
		}
	}
	zero := time.Time{}
	if _, err := ClassifyRest(zero, nil); err == nil {
		t.Error("missing current start accepted")
	}
	if _, err := ClassifyRest(start, &zero); err == nil {
		t.Error("missing previous start accepted")
	}
}

func TestConditionDistributionTraits(t *testing.T) {
	start := time.Date(2027, 1, 20, 15, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		days   int
		traits []string
		want   [5]float64
	}{
		{"debut", 0, nil, [5]float64{10, 25, 45, 15, 5}},
		{"short", 1, nil, [5]float64{5, 15, 40, 30, 10}},
		{"standard", 3, nil, [5]float64{15, 30, 40, 12, 3}},
		{"medium", 6, nil, [5]float64{10, 25, 40, 20, 5}},
		{"long", 10, nil, [5]float64{5, 20, 40, 25, 10}},
		{"extended", 15, nil, [5]float64{5, 15, 35, 30, 15}},
		{"heavy use", 1, []string{"heavy_use"}, [5]float64{15, 30, 40, 12, 3}},
		{"heavy use inactive", 10, []string{"heavy_use"}, [5]float64{5, 20, 40, 25, 10}},
		{"fresh long", 10, []string{"fresh"}, [5]float64{15, 30, 40, 12, 3}},
		{"fresh extended", 15, []string{"fresh"}, [5]float64{15, 30, 40, 12, 3}},
		{"fresh inactive", 6, []string{"fresh"}, [5]float64{10, 25, 40, 20, 5}},
		{"conditioning", 0, []string{"conditioning"}, [5]float64{10, 33, 37, 15, 5}},
		{"adjustment", 3, []string{"adjustment"}, [5]float64{15, 30, 41.5, 12, 1.5}},
		{"improves", 1, []string{"improves"}, [5]float64{5, 25, 30, 30, 10}},
		{"improves inactive on debut", 0, []string{"improves"}, [5]float64{10, 25, 45, 15, 5}},
		{"overtraining", 1, []string{"overtraining"}, [5]float64{5, 15, 30, 40, 10}},
		{"overtraining inactive", 3, []string{"overtraining"}, [5]float64{15, 30, 40, 12, 3}},
		{"poor rest", 15, []string{"poor_rest"}, [5]float64{5, 15, 25, 40, 15}},
		{"poor rest inactive", 6, []string{"poor_rest"}, [5]float64{10, 25, 40, 20, 5}},
		{"erratic", 3, []string{"erratic"}, [5]float64{20, 30, 30, 12, 8}},
		{"combined", 1, []string{"erratic", "heavy_use", "adjustment", "improves"}, [5]float64{20, 40, 21.5, 12, 6.5}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var previous *time.Time
			if tc.days != 0 {
				value := start.Add(-time.Duration(tc.days) * conditionDay)
				previous = &value
			}
			got, err := ConditionDistribution(start, previous, tc.traits)
			if err != nil || got != tc.want {
				t.Fatalf("distribution = %v, %v, want %v", got, err, tc.want)
			}
			var total float64
			for _, mass := range got {
				if mass < 0 {
					t.Errorf("negative probability %v", got)
				}
				total += mass
			}
			if total != 100 {
				t.Errorf("sum = %v", total)
			}
			reverse := slices.Clone(tc.traits)
			slices.Reverse(reverse)
			reordered, err := ConditionDistribution(start, previous, reverse)
			if err != nil || reordered != got {
				t.Errorf("trait order changed distribution to %v (%v)", reordered, err)
			}
		})
	}
	for _, traits := range [][]string{{"unknown"}, {"gate", "gate"}, {"gate", "bad_gate"}} {
		if _, err := ConditionDistribution(start, nil, traits); err == nil {
			t.Errorf("invalid traits accepted: %v", traits)
		}
	}
}

func TestConditionDrawAndPublication(t *testing.T) {
	start := time.Date(2027, 1, 20, 15, 0, 0, 0, time.UTC)
	prev := start.Add(-3 * conditionDay)
	var counts [5]int
	const draws = 10000
	const publicJSON = "{\"comment\":\""
	for seed := range draws {
		value, err := DrawCondition(start, &prev, nil, int64(seed))
		if err != nil || value.Version != ConditionVersion {
			t.Fatalf("draw %d = %+v, %v", seed, value, err)
		}
		again, err := DrawCondition(start.In(jst), &prev, nil, int64(seed))
		if err != nil || again != value {
			t.Fatalf("second draw %d = %+v, %v, want %+v", seed, again, err, value)
		}
		neighborShares := value.Condition > ConditionExcellent && slices.Contains(conditionComments[value.Condition-2], value.Comment) ||
			value.Condition < ConditionVeryPoor && slices.Contains(conditionComments[value.Condition], value.Comment)
		if !neighborShares {
			t.Errorf("comment %q discloses unique condition %d", value.Comment, value.Condition)
		}
		jsonValue, err := json.Marshal(value.Public())
		if err != nil || string(jsonValue) != publicJSON+value.Comment+"\"}" {
			t.Fatalf("public JSON = %s, %v", jsonValue, err)
		}
		counts[value.Condition-1]++
	}
	want := [5]float64{15, 30, 40, 12, 3}
	for i, n := range counts {
		pct := float64(n) * 100 / draws
		if math.Abs(pct-want[i]) > 1.5 {
			t.Errorf("condition %d frequencies = %v", i+1, counts)
		}
	}
	var got []float64
	for c := ConditionExcellent; c <= ConditionVeryPoor; c++ {
		multiplier, err := c.Multiplier()
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, multiplier)
	}
	if !reflect.DeepEqual(got, []float64{1.08, 1.04, 1, 0.96, 0.92}) {
		t.Errorf("multipliers = %v", got)
	}
	for _, c := range []Condition{0, 6, 255} {
		if _, err := c.Multiplier(); err == nil {
			t.Errorf("invalid condition accepted: %d", c)
		}
	}
}

func TestDrawSlotConditionUsesExistingShortBucket(t *testing.T) {
	now := time.Date(2027, 1, 5, 12, 30, 0, 0, jst)
	exact := now.Add(-24 * time.Hour)
	delayed := exact.Add(5 * time.Second)
	want, err := DrawCondition(now, &exact, []string{"conditioning"}, 7)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DrawSlotCondition(now, &delayed, []string{"conditioning"}, 7)
	if err != nil || got != want {
		t.Fatalf("short slot draw = %+v, %v; want %+v", got, err, want)
	}
	sameDay := now.Add(-time.Hour)
	if _, err := DrawSlotCondition(now, &sameDay, nil, 7); err == nil {
		t.Fatal("accepted a same-day start")
	}
}
