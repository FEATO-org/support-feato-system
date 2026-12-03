package racing

import (
	"reflect"
	"testing"
	"unicode/utf8"
)

func TestMasterDeterministicAndValidAcrossSeeds(t *testing.T) {
	for seed := int64(0); seed < 1000; seed++ {
		m, err := GenerateMaster(seed)
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		if err := ValidateMaster(m); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		if m.Seed != seed {
			t.Fatalf("seed not saved: %d", seed)
		}
		if seed == 0 {
			again, err := GenerateMaster(seed)
			if err != nil || !reflect.DeepEqual(m, again) {
				t.Fatal("same seed did not reproduce master")
			}
		}
	}
}

func TestMasterRejectsBrokenInvariants(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Master)
	}{
		{"duplicate name", func(m *Master) { m.Horses[1].Name = m.Horses[0].Name }},
		{"invalid distance", func(m *Master) { m.Horses[0].Distance[0] = 9 }},
		{"invalid course", func(m *Master) { m.Courses[0].Distances[0] = 1000 }},
		{"invalid stable", func(m *Master) { m.Horses[0].TrainerID = 100 }},
		{"invalid class", func(m *Master) { m.Horses[0].Abilities = [5]int{1, 1, 1, 1, 1} }},
		{"duplicate trait", func(m *Master) { m.Trainers[0].Traits[1] = m.Trainers[0].Traits[0] }},
		{"conflicting traits", func(m *Master) {
			m.Trainers[0].Type = "individual"
			m.Trainers[0].Traits = []string{"heavy_use", "overtraining", "gate", "finish"}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, err := GenerateMaster(42)
			if err != nil {
				t.Fatal(err)
			}
			tc.mutate(&m)
			if ValidateMaster(m) == nil {
				t.Fatal("broken master passed validation")
			}
		})
	}
}

func TestCatalogNamesAndAptitudes(t *testing.T) {
	names := horseNames()
	if len(names) != 100 || len(trainerNames()) != 30 || len(Traits()) != 30 || len(Courses()) != 6 {
		t.Fatal("catalog count")
	}
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] || utf8.RuneCountInString(name) < 2 || utf8.RuneCountInString(name) > 9 {
			t.Fatalf("invalid name %q", name)
		}
		seen[name] = true
	}
	aptitudeOnce.Do(prepareAptitudes)
	for i := 0; i < 4; i++ {
		if len(distanceOptions[i]) == 0 || len(styleOptions[i]) == 0 {
			t.Fatalf("no options for %d", i)
		}
	}
}
