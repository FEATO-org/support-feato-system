package usecase

import (
	"reflect"
	"testing"
)

func TestV9SimulationProfilesAndRepeatability(t *testing.T) {
	base, err := RacingV9Profile("BASE")
	if err != nil || base.MasterVersion != "1" || base.ScheduleVersion != "2" {
		t.Fatalf("base profile %+v: %v", base, err)
	}
	m, err := RacingV9Profile("M")
	if err != nil || m.MasterVersion != "2" || m.ScheduleVersion != "2" {
		t.Fatalf("distribution profile %+v: %v", m, err)
	}
	v, err := RacingV9Profile("V9")
	if err != nil || v.MasterVersion != "2" || v.ScheduleVersion != "3" {
		t.Fatalf("V9 profile %+v: %v", v, err)
	}
	a, err := SimulateRacingV9(t.Context(), v, 7301, 2)
	if err != nil {
		t.Fatal(err)
	}
	b, err := SimulateRacingV9(t.Context(), v, 7301, 2)
	if err != nil {
		t.Fatal(err)
	}
	a.GenerationTime, b.GenerationTime = 0, 0
	if !reflect.DeepEqual(a, b) || a.Years[0].Weeks != 2 || a.Outcomes.Races != 28 || a.ConfigVersion != "2" ||
		a.Challenge.Final+a.Challenge.Fallbacks != a.Years[0].D2Races {
		t.Fatal("V9 report is not reproducible or contains inconsistent denominators")
	}
}
