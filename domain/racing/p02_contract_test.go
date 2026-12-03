package racing

import (
	"encoding/json"
	"math"
	"reflect"
	"testing"
	"time"
)

func TestP02CombinedTrainerConsumptionScopes(t *testing.T) {
	course := Courses()[5] // A medium hill in the middle phase.
	input := EngineInput{Race: Race{Distance: 2000, Going: "heavy"}, Course: course}
	entry := EngineEntry{
		Horse: Horse{
			ID: 1, Abilities: [5]int{50, 50, 50, 50, 50},
			Distance: [4]int{2, 3, -4, 4}, Turf: 2, Dirt: 3, Wet: -2,
		},
		Trainer:   Trainer{Traits: []string{"energy", "rough", "distance", "poor_pace"}},
		Condition: ConditionNormal,
	}
	runner := makeRunner(input, entry)
	// Middle energy applies to the base product. The event and slope
	// increments are added separately. Other traits scale only their excess.
	got := consumption(runner, 36, 1.25, 5, course, 1)
	want := 36*(1+.22*.8)*(1+.25*1.3)*(1+.16*.7)*.92 + 5 + 4
	if math.Abs(got-want) > 1e-12 {
		t.Errorf("middle consumption = %g, want %g", got, want)
	}
	got = consumption(runner, 20, 1, 5, course, 2)
	want = 20*(1+.22*.8)*(1+.16*.7) + 5
	if math.Abs(got-want) > 1e-12 {
		t.Errorf("straight consumption = %g, want %g", got, want)
	}
}

func TestP02RejectsMixedTrainerSnapshots(t *testing.T) {
	input := engineFixture(t)
	a, b := &input.Entries[0], &input.Entries[1]
	// Move these two horses to a synthetic stable not used by the rest.
	a.Horse.TrainerID, b.Horse.TrainerID = 100, 100
	a.Trainer = Trainer{ID: 100, Traits: []string{"position", "rough"}}
	b.Trainer = Trainer{ID: 100, Traits: []string{"rough", "position"}}
	if _, err := RunRace(input); err != nil {
		t.Fatalf("reordered trait set: %v", err)
	}
	for _, traits := range [][]string{{"position"}, {"rough", "rough"}, {"rough", "hill"}} {
		b.Trainer.Traits = traits
		if _, err := RunRace(input); err == nil {
			t.Errorf("accepted conflicting snapshots %v and %v", a.Trainer.Traits, traits)
		}
	}
}

func TestP02StraightFadeOnDepletion(t *testing.T) {
	input := engineFixture(t)
	input.Race.Distance = 3200
	depleting := makeRunner(input, input.Entries[0])
	fresh := makeRunner(input, input.Entries[1])
	depleting.stamina = 26
	fresh.stamina = 100
	result := EngineResult{Pace: "middle"}
	straightPhase(input, &result, []*engineRunner{depleting, fresh})
	fades := 0
	for _, event := range result.Events {
		if event.Type == "fade" {
			fades++
			if event.HorseID != depleting.entry.Horse.ID || event.Value != depleting.stamina {
				t.Errorf("fade does not identify the depleted horse: %+v", event)
			}
		}
	}
	if fades != 1 || depleting.stamina >= engineFadeStamina || fresh.stamina < engineFadeStamina {
		t.Fatalf("fades=%d, stamina=%g and %g", fades, depleting.stamina, fresh.stamina)
	}
}

func TestP02PersistedRaceContract(t *testing.T) {
	master, err := GenerateMaster(4)
	if err != nil {
		t.Fatal(err)
	}
	week := WeekStart(time.Date(2027, time.January, 4, 0, 0, 0, 0, jst))
	schedule, err := GenerateSchedule(t.Context(), master, week, 14, nil)
	if err != nil {
		t.Fatal(err)
	}
	race := schedule.Races[0]
	input := EngineInput{
		RaceID: "2027-01-04/1", Race: race, Course: master.Courses[race.CourseID-1],
		EngineVersion: EngineVersion, ConfigVersion: EngineConfigVersion, Seed: -81,
	}
	opened := make(map[int]ConditionSnapshot, len(race.Entries))
	for _, e := range race.Entries {
		horse := master.Horses[e.HorseID-1]
		trainer := master.Trainers[horse.TrainerID-1]
		frozen, err := DrawCondition(race.Start, nil, trainer.Traits, int64(e.HorseID)+9)
		if err != nil {
			t.Fatal(err)
		}
		opened[horse.ID] = frozen
		input.Entries = append(input.Entries, EngineEntry{
			Number: e.Number, Horse: horse, Trainer: trainer, Condition: frozen.Condition,
		})
	}
	encoded, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	result, err := RunRace(input)
	if err != nil {
		t.Fatal(err)
	}
	unchanged, err := json.Marshal(input)
	if err != nil || string(unchanged) != string(encoded) {
		t.Fatal("RunRace modified its frozen input")
	}

	var restored EngineInput
	if err := json.Unmarshal(encoded, &restored); err != nil {
		t.Fatal(err)
	}
	// Moving the actual start after betting opened preserves the saved condition.
	restored.Race.Start = restored.Race.Start.Add(2 * time.Hour)
	for _, e := range restored.Entries {
		if e.Condition != opened[e.Horse.ID].Condition {
			t.Errorf("lost frozen condition for horse %d", e.Horse.ID)
		}
	}
	replayed, err := RunRace(restored)
	if err != nil || !reflect.DeepEqual(result, replayed) {
		t.Fatalf("replay changed after snapshot reload and delayed start: %v", err)
	}

	var persistedResult EngineResult
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &persistedResult); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(result.Public(), persistedResult.Public()) {
		t.Fatal("public result changed after loading the stored events")
	}

	// P2 does not use assigned numbers as a capability or RNG input.
	n := len(restored.Entries)
	for i := range restored.Race.Entries {
		restored.Race.Entries[i].Number = n + 1 - restored.Race.Entries[i].Number
	}
	for i := range restored.Entries {
		restored.Entries[i].Number = n + 1 - restored.Entries[i].Number
	}
	renumbered, err := RunRace(restored)
	if err != nil {
		t.Fatal(err)
	}
	for i := range renumbered.Finish {
		renumbered.Finish[i].Number = n + 1 - renumbered.Finish[i].Number
	}
	if !reflect.DeepEqual(result, renumbered) {
		t.Fatal("assigned numbers affected the race")
	}
}
