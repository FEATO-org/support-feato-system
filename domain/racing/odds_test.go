package racing

import (
	"encoding/json"
	"math"
	"math/rand"
	"reflect"
	"strings"
	"testing"
)

func TestOddsDistanceWeights(t *testing.T) {
	in := engineFixture(t)
	in.Entries = in.Entries[:4]
	for i := range in.Entries {
		h := &in.Entries[i].Horse
		h.Abilities = [5]int{10, 20, 30, 40, 50}
		h.Distance = [4]int{0, 0, 0, 0}
		h.Style = [4]int{0, 0, 0, 0}
		h.Left, h.Right, h.Turf, h.Dirt = 2, 3, 3, 2
		in.Entries[i].Condition = ConditionNormal
	}
	for _, tc := range []struct {
		distance int
		base     float64
	}{{1400, 26.0}, {1600, 27.0}, {2000, 27.0}, {3200, 27.5}} {
		for _, course := range Courses() {
			found := false
			for _, distance := range course.Distances {
				found = found || distance == tc.distance
			}
			if !found {
				continue
			}
			in.Course = course
			in.Race.CourseID = course.ID
			in.Race.Distance = tc.distance
			got, err := CalculateOdds(in)
			if err != nil {
				t.Fatal(err)
			}
			direction := 2.0
			if course.Direction == "right" {
				direction = 3
			}
			want := tc.base + .8*(direction-2.5) + .5
			if math.Abs(got.Entries[0].Rating-want) > 1e-10 {
				t.Errorf("distance %d: got %v, want %v", tc.distance, got.Entries[0].Rating, want)
			}
			break
		}
	}
}

func TestOddsFloatAgainstHighPrecision(t *testing.T) {
	rng := rand.New(rand.NewSource(22))
	for trial := 0; trial < 200; trial++ {
		ratings := make([]int64, 4+rng.Intn(5))
		maximum := int64(-1 << 62)
		for i := range ratings {
			ratings[i] = int64(rng.Intn(1500001) - 200000)
			if ratings[i] > maximum {
				maximum = ratings[i]
			}
		}
		values := make([]float64, len(ratings))
		sum := 0.0
		for i, rating := range ratings {
			values[i] = math.Exp(float64(rating-maximum) / 150000)
			sum += values[i]
		}
		for i := range ratings {
			raw := 9 * sum / values[i]
			if raw < 11 || raw >= 1001 {
				continue
			}
			got := int(math.Floor(raw))
			if math.Abs(raw-math.Round(raw)) < 1e-9 {
				got = preciseOddsTenths(ratings, i)
			}
			if want := preciseOddsTenths(ratings, i); got != want {
				t.Fatalf("trial %d, ratings %v: got %d, want %d", trial, ratings, got, want)
			}
		}
	}
}

func TestOddsFormulaAndPrice(t *testing.T) {
	in := engineFixture(t)
	in.Entries = in.Entries[:4]
	for i := range in.Entries {
		h := &in.Entries[i].Horse
		h.Abilities = [5]int{50, 50, 50, 50, 50}
		h.Distance = [4]int{0, 0, 0, 0}
		h.Style = [4]int{5, 5, -2, -3}
		h.Left, h.Right, h.Turf, h.Dirt = 2, 3, 3, 2
		in.Entries[i].Condition = ConditionGood
	}
	got, err := CalculateOdds(in)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != OddsVersion || got.RaceID != in.RaceID {
		t.Fatal("missing snapshot identity or version")
	}
	direction := 2
	if in.Course.Direction == "right" {
		direction = 3
	}
	wantRating := 50*1.04 + .8*(float64(direction)-2.5) + .6*5 + (3 - 2.5)
	for _, entry := range got.Entries {
		if math.Abs(entry.Rating-wantRating) > 1e-10 || entry.Probability != .25 || entry.Tenths != 36 || entry.Rank != "C" {
			t.Fatalf("unexpected equal-field odds: %+v, rating want %v", entry, wantRating)
		}
	}
	// Seed, going, grade and trainer traits do not directly affect odds.
	in.Seed++
	in.Race.Going = "heavy"
	in.Race.Grade = "G1"
	for i := range in.Entries {
		in.Entries[i].Trainer.Traits = nil
	}
	replay, err := CalculateOdds(in)
	if err != nil || !reflect.DeepEqual(got, replay) {
		t.Fatalf("irrelevant race inputs changed odds: %+v, %v", replay, err)
	}
	for i, j := 0, len(in.Entries)-1; i < j; i, j = i+1, j-1 {
		in.Entries[i], in.Entries[j] = in.Entries[j], in.Entries[i]
	}
	reordered, err := CalculateOdds(in)
	if err != nil || !reflect.DeepEqual(got, reordered) {
		t.Fatalf("entry input ordering changed odds: %+v, %v", reordered, err)
	}
}

func TestOddsBoundaries(t *testing.T) {
	for _, tc := range []struct {
		value int64
		want  string
	}{{849999, "A"}, {850000, "S"}, {749999, "B"}, {750000, "A"}, {649999, "C"}, {650000, "B"}, {549999, "D"}, {550000, "C"}, {449999, "E"}, {450000, "D"}, {349999, "F"}, {350000, "E"}} {
		if got := oddsRank(tc.value); got != tc.want {
			t.Errorf("rank at %d: got %s, want %s", tc.value, got, tc.want)
		}
	}
	// Four equal runners are exactly 3.6. A tiny rating difference on
	// either side of that boundary must not be rounded up or down incorrectly.
	if got := preciseOddsTenths([]int64{0, 0, 0, 0}, 0); got != 36 {
		t.Fatalf("exact boundary: %d", got)
	}
	if got := preciseOddsTenths([]int64{0, 0, 0, 1}, 0); got != 36 {
		t.Fatalf("above boundary: %d", got)
	}
	if got := preciseOddsTenths([]int64{0, 0, 0, 1}, 3); got != 35 {
		t.Fatalf("below boundary: %d", got)
	}
	in := engineFixture(t)
	in.Entries = in.Entries[:4]
	for i := range in.Entries {
		h := &in.Entries[i].Horse
		h.Abilities = [5]int{1, 1, 1, 1, 1}
		h.Distance = [4]int{-5, -5, -5, -5}
		h.Style = [4]int{-3, -3, -3, -3}
		h.Left, h.Right, h.Turf, h.Dirt = 0, 5, 0, 5
		in.Entries[i].Condition = ConditionVeryPoor
	}
	h := &in.Entries[0].Horse
	h.Abilities = [5]int{100, 100, 100, 100, 100}
	h.Distance = [4]int{5, 5, 5, 5}
	h.Style = [4]int{10, 10, 10, 10}
	h.Left, h.Right, h.Turf, h.Dirt = 5, 0, 5, 0
	in.Entries[0].Condition = ConditionExcellent
	got, err := CalculateOdds(in)
	if err != nil {
		t.Fatal(err)
	}
	if got.Entries[0].Tenths != 11 || got.Entries[1].Tenths != 1000 {
		t.Fatalf("price clamps failed: %+v", got.Entries)
	}
	probability := 0.0
	for _, entry := range got.Entries {
		probability += entry.Probability
		if entry.Probability <= 0 || math.IsNaN(entry.Probability) || math.IsInf(entry.Probability, 0) {
			t.Fatalf("invalid probability: %+v", entry)
		}
	}
	if math.Abs(probability-1) > 1e-14 {
		t.Fatalf("probabilities sum to %v", probability)
	}
}

func TestOddsPublicAndValidation(t *testing.T) {
	in := engineFixture(t)
	got, err := CalculateOdds(in)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(got.Public())
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"Rating", "Probability", "Seed", "Condition", "Abilities", "Traits"} {
		if strings.Contains(string(data), private) {
			t.Fatalf("%s leaked in public odds", private)
		}
	}
	in.Entries[0].Condition = 0
	if _, err := CalculateOdds(in); err == nil {
		t.Fatal("invalid input accepted")
	}
}
