package racing

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
)

func engineFixture(t *testing.T) EngineInput {
	t.Helper()
	master, err := GenerateMaster(77)
	if err != nil {
		t.Fatal(err)
	}
	in := EngineInput{RaceID: "race-1", Race: Race{CourseID: master.Courses[0].ID, Distance: 1600, Going: "good"}, Course: master.Courses[0], Seed: 99, EngineVersion: EngineVersion, ConfigVersion: EngineConfigVersion}
	for i := 0; i < 8; i++ {
		h := master.Horses[i]
		in.Entries = append(in.Entries, EngineEntry{Horse: h, Trainer: master.Trainers[h.TrainerID-1], Number: i + 1, Condition: ConditionNormal})
	}
	return in
}
func TestEngineReplayAndOrder(t *testing.T) {
	for _, version := range []string{EngineConfigVersion, EngineConfigVersion2} {
		t.Run("config-"+version, func(t *testing.T) {
			for n := 4; n <= 8; n++ {
				t.Run(string(rune('0'+n)), func(t *testing.T) {
					in := engineFixture(t)
					in.ConfigVersion = version
					in.Entries = in.Entries[:n]
					want, err := RunRace(in)
					if err != nil {
						t.Fatal(err)
					}
					for i, j := 0, len(in.Entries)-1; i < j; i, j = i+1, j-1 {
						in.Entries[i], in.Entries[j] = in.Entries[j], in.Entries[i]
					}
					got, err := RunRace(in)
					if err != nil {
						t.Fatal(err)
					}
					if !reflect.DeepEqual(want, got) {
						t.Fatal("race depends on input order")
					}
					if len(got.Phases) != 5 || len(got.Finish) != n {
						t.Fatalf("incomplete race: %+v", got)
					}
					seen := map[int]bool{}
					for i, f := range got.Finish {
						if f.Rank != i+1 || seen[f.HorseID] {
							t.Fatal("non-unique finishing order")
						}
						seen[f.HorseID] = true
					}
					for _, p := range got.Phases {
						for _, s := range p.Horses {
							if s.Stamina < 0 || math.IsNaN(s.Position) || math.IsInf(s.Position, 0) || math.IsNaN(s.Stamina) {
								t.Fatalf("invalid state %+v", s)
							}
						}
					}
				})
			}
		})
	}
}

func TestEngineCoursesAndGoing(t *testing.T) {
	for _, version := range []string{EngineConfigVersion, EngineConfigVersion2} {
		t.Run("config-"+version, func(t *testing.T) {
			in := engineFixture(t)
			in.ConfigVersion = version
			for _, course := range Courses() {
				for _, distance := range course.Distances {
					for _, going := range []string{"good", "yielding", "soft", "heavy"} {
						in.Course = course
						in.Race.CourseID = course.ID
						in.Race.Distance = distance
						in.Race.Going = going
						out, err := RunRace(in)
						if err != nil {
							t.Fatalf("%s %d %s: %v", course.Name, distance, going, err)
						}
						if len(out.Phases) != 5 || len(out.Finish) != 8 {
							t.Fatal("incomplete result")
						}
					}
				}
			}
		})
	}
}

func TestEnginePublicResultAndValidation(t *testing.T) {
	in := engineFixture(t)
	out, err := RunRace(in)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(out.Public())
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"Seed", "Condition", "Traits", "Stamina", "Position", "Value", "Abilities"} {
		if strings.Contains(string(data), private) {
			t.Fatalf("private field %s in public output", private)
		}
	}
	cases := []func(*EngineInput){
		func(v *EngineInput) { v.EngineVersion = "other" }, func(v *EngineInput) { v.ConfigVersion = "other" },
		func(v *EngineInput) { v.Race.Cancelled = true }, func(v *EngineInput) { v.Race.Going = "unknown" },
		func(v *EngineInput) { v.Entries[1].Number = v.Entries[0].Number },
		func(v *EngineInput) { v.Entries[1].Horse.ID = v.Entries[0].Horse.ID },
		func(v *EngineInput) { v.Entries[0].Condition = 0 },
		func(v *EngineInput) { v.Entries[0].Trainer.Traits = []string{"unknown"} },
		func(v *EngineInput) { v.Race.Entries = []Entry{{HorseID: 1, Number: 1}} },
	}
	for i, change := range cases {
		v := engineFixture(t)
		change(&v)
		if _, err := RunRace(v); err == nil {
			t.Errorf("invalid input %d accepted", i)
		}
	}
}
func TestGapDisplayBoundaries(t *testing.T) {
	for _, tc := range []struct {
		gap  float64
		want string
	}{{0, "ハナ"}, {.05, "アタマ"}, {.15, "クビ"}, {.30, "1/2"}, {.625, "3/4"}, {.875, "1"}, {9.99, "10"}, {10, "大差"}} {
		if got := GapDisplay(tc.gap); got != tc.want {
			t.Errorf("%v: %q != %q", tc.gap, got, tc.want)
		}
	}
}
func TestEngineSurfaceAndTraits(t *testing.T) {
	for _, version := range []string{EngineConfigVersion, EngineConfigVersion2} {
		t.Run("config-"+version, func(t *testing.T) {
			in := engineFixture(t)
			in.ConfigVersion = version
			e := in.Entries[0]
			e.Trainer.Traits = nil
			in.Race.Going = "good"
			good := makeRunner(in, e)
			e.Trainer.Traits = []string{"wet"}
			wetGood := makeRunner(in, e)
			if good.wetScore != 0 || good.wetRate != 0 || !reflect.DeepEqual(good.a, wetGood.a) || good.wetRate != wetGood.wetRate {
				t.Fatal("wet trait affected good track")
			}
			in.Race.Going = "heavy"
			wet := makeRunner(in, e)
			e.Trainer.Traits = nil
			normal := makeRunner(in, e)
			if wet.wetScore <= normal.wetScore || wet.wetRate > normal.wetRate {
				t.Fatal("wet trait direction")
			}
			e.Trainer.Traits = []string{"rough"}
			rough := makeRunner(in, e)
			base := consumption(normal, 30, 1, 0, in.Course, 1)
			reduced := consumption(rough, 30, 1, 0, in.Course, 1)
			if reduced >= base {
				t.Fatal("rough trait did not reduce wet expenditure")
			}
			e.Trainer.Traits = []string{"energy"}
			efficient := makeRunner(in, e)
			if math.Abs(consumption(efficient, 30, 1, 0, in.Course, 1)/base-.92) > 1e-9 {
				t.Fatal("energy effect")
			}
			e.Trainer.Traits = []string{"tenacity"}
			tenacious := makeRunner(in, e)
			tenacious.stamina = 10
			normal.stamina = 10
			if math.Abs(fatigue(tenacious)/fatigue(normal)-.8) > 1e-9 {
				t.Fatal("fatigue effect")
			}
			e.Trainer.Traits = []string{"hill"}
			hill := makeRunner(in, e)
			if math.Abs(slopeCost(hill, "finish_strong", 3)/slopeCost(normal, "finish_strong", 3)-.7) > 1e-9 {
				t.Fatal("hill effect")
			}
		})
	}
}

func TestPaceCompetition(t *testing.T) {
	in := engineFixture(t)
	runners := make([]*engineRunner, 6)
	for i := range runners {
		runners[i] = &engineRunner{entry: in.Entries[i], style: 2}
	}
	runners[0].style = 0
	runners[1].style = 0
	runners[0].position = 0
	runners[1].position = -2
	found := false
	for seed := int64(0); seed < 100; seed++ {
		in.Seed = seed
		unopposed := racePace(in, runners)
		runners[1].position = -.5
		opposed := racePace(in, runners)
		runners[1].position = -2
		if unopposed == 1 && opposed == 2 {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("competition did not change an eligible pace")
	}
}
func TestCloserRecoveryFailureBehindGroup(t *testing.T) {
	for _, version := range []string{EngineConfigVersion, EngineConfigVersion2} {
		t.Run("config-"+version, func(t *testing.T) {
			in := engineFixture(t)
			in.ConfigVersion = version
			in.Entries = in.Entries[:4]
			for i := range in.Entries {
				in.Entries[i].Horse.Style = [4]int{-3, -3, -3, 10}
				in.Entries[i].Trainer.Traits = nil
			}
			for seed := int64(0); seed < 10000; seed++ {
				in.Seed = seed
				out, err := RunRace(in)
				if err != nil {
					t.Fatal(err)
				}
				failed := 0
				for _, e := range out.Events {
					if e.Phase == "early" && e.Type == "recovery_failure" {
						failed = e.HorseID
						break
					}
				}
				if failed == 0 {
					continue
				}
				states := out.Phases[1].Horses
				var pos float64
				for _, s := range states {
					if s.HorseID == failed {
						pos = s.Position
					}
				}
				for _, s := range states {
					if s.HorseID != failed && s.Position < pos {
						t.Fatalf("failed closer was not behind: %+v", states)
					}
				}
				return
			}
			t.Fatal("did not observe a failed recovery")
		})
	}
}

func TestStandardTimingRecorded(t *testing.T) {
	for _, version := range []string{EngineConfigVersion, EngineConfigVersion2} {
		t.Run("config-"+version, func(t *testing.T) {
			in := engineFixture(t)
			in.ConfigVersion = version
			out, err := RunRace(in)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, e := range out.Events {
				if e.Phase == "straight" && (e.Type == "early" || e.Type == "standard" || e.Type == "late") {
					count++
				}
			}
			if count != len(in.Entries) {
				t.Fatalf("got %d timing events", count)
			}
		})
	}
}

func TestRunawayUsesOriginalFrontPosition(t *testing.T) {
	for _, version := range []string{EngineConfigVersion, EngineConfigVersion2} {
		t.Run("config-"+version, func(t *testing.T) {
			in := engineFixture(t)
			in.ConfigVersion = version
			in.Entries = in.Entries[:4]
			in.Race.Going = "good"
			runners := make([]*engineRunner, 4)
			for i, e := range in.Entries {
				runners[i] = makeRunner(in, e)
				runners[i].style = 1
				runners[i].position = -float64(i)
				runners[i].a = [5]float64{1, 1, 1, 1, 1}
				runners[i].direction = 0
			}
			// The trailing front-runner has a superior middle score but cannot run away.
			runners[0].style = 0
			runners[1].style = 0
			runners[1].a = [5]float64{100, 100, 100, 100, 100}
			out := EngineResult{}
			middlePhase(in, &out, runners)
			for _, e := range out.Events {
				if e.Type == "runaway" {
					t.Fatalf("trailing runner got runaway: %+v", e)
				}
			}
		})
	}
}

func TestEarlyGroupsDoNotOverlap(t *testing.T) {
	for _, version := range []string{EngineConfigVersion, EngineConfigVersion2} {
		t.Run("config-"+version, func(t *testing.T) {
			in := engineFixture(t)
			in.ConfigVersion = version
			for i := range in.Entries {
				in.Entries[i].Horse.Style = [4]int{10, -3, -3, -3}
				in.Entries[i].Trainer.Traits = nil
				in.Entries[i].Horse.Abilities = [5]int{75, 75, 75, 75, 75}
			}
			in.Entries[7].Horse.Style = [4]int{-3, 10, -3, -3}
			for seed := int64(0); seed < 100; seed++ {
				in.Seed = seed
				out, err := RunRace(in)
				if err != nil {
					t.Fatal(err)
				}
				firstBack := math.Inf(-1)
				lastFront := math.Inf(1)
				front, back := 0, 0
				for _, s := range out.Phases[1].Horses {
					if s.Style == 0 {
						lastFront = math.Min(lastFront, s.Position)
						front++
					}
					if s.Style == 1 {
						firstBack = math.Max(firstBack, s.Position)
						back++
					}
				}
				if front >= 7 && back > 0 {
					if lastFront <= firstBack {
						t.Fatal("running style groups overlap")
					}
					return
				}
			}
			t.Fatal("failed to produce 7+1 layout")
		})
	}
}

func TestFrontDropThreshold(t *testing.T) {
	r := &engineRunner{primary: 0, evaluation: 57, traits: map[string]bool{}}
	if !earlyDrop(r, 80) {
		t.Fatal("normal runner should drop")
	}
	r.traits["front"] = true
	if earlyDrop(r, 80) {
		t.Fatal("front trait should protect score 57")
	}
	r.evaluation = 54
	if !earlyDrop(r, 70) {
		t.Fatal("front trait must not relax top difference")
	}
	if earlyDrop(r, 69) {
		t.Fatal("difference of 15 must not trigger")
	}
	r.primary = 1
	r.evaluation = 57
	if !earlyDrop(r, 80) {
		t.Fatal("front trait applies only to leaders")
	}
}
func TestAllDelayedAndZeroStamina(t *testing.T) {
	for _, version := range []string{EngineConfigVersion, EngineConfigVersion2} {
		t.Run("config-"+version, func(t *testing.T) {
			in := engineFixture(t)
			in.ConfigVersion = version
			runners := make([]*engineRunner, len(in.Entries))
			for i, e := range in.Entries {
				runners[i] = makeRunner(in, e)
				runners[i].delay = 1
				runners[i].stamina = 0
			}
			out := EngineResult{}
			earlyPhase(in, &out, runners, nil)
			middlePhase(in, &out, runners)
			straightPhase(in, &out, runners)
			finishPhase(in, &out, runners)
			if len(out.Finish) != len(runners) {
				t.Fatal("zero-stamina runners did not finish")
			}
			for _, r := range runners {
				if r.stamina != 0 || math.IsNaN(r.position) {
					t.Fatalf("invalid runner %+v", r)
				}
			}
		})
	}
}

func TestExactTieBreakIsStable(t *testing.T) {
	a := &engineRunner{entry: EngineEntry{Horse: Horse{ID: 1}}, position: 10}
	b := &engineRunner{entry: EngineEntry{Horse: Horse{ID: 2}}, position: 10}
	if finishLess(1, a, b) == finishLess(1, b, a) {
		t.Fatal("tie did not get a unique ordering")
	}
	for i := 0; i < 10; i++ {
		if finishLess(1, a, b) != finishLess(1, a, b) {
			t.Fatal("tie break changed")
		}
	}
}
func TestInvalidListedDistance(t *testing.T) {
	for _, distance := range []int{0, -1} {
		in := engineFixture(t)
		in.Race.Distance = distance
		in.Course.Distances = []int{distance}
		if _, err := RunRace(in); err == nil {
			t.Fatalf("distance %d accepted", distance)
		}
	}
}
