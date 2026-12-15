package racing

import (
	"cmp"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

var (
	r3Dir        = flag.String("r3-dir", "", "new offline #76 output directory")
	r3Seed       = flag.Int64("r3-seed", 25001, "R00 master seed")
	r3Weeks      = flag.Int("r3-weeks", 52, "weeks (1–520)")
	r3Schedule   = flag.String("r3-schedule", "", "optional R00 gzip JSONL")
	r3Profiles   = flag.String("r3-profiles", "R3-A", "comma-separated #76 profile IDs")
	r3Projection = flag.String("r3-projection", "", "exclusive output for public-only samples")
	r3Replay     = flag.String("r3-replay", "", "replay saved samples and export public DTOs")
)

type r3Observation struct {
	id, style, rank, straightRank, timing int
	stamina, gap                          float64
	challenger, faded, blocked            bool
	blockedLoss                           float64
}

func r3Observations(in EngineInput, out EngineResult) (hs [8]r3Observation) {
	for _, e := range in.Entries {
		hs[e.Number-1] = r3Observation{id: e.Horse.ID, timing: -1, challenger: in.Race.Division == 1 && e.Horse.Division == 2}
	}
	for i := range out.Phases[1].Horses {
		id := out.Phases[1].Horses[i].HorseID
		j := slices.IndexFunc(hs[:len(in.Entries)], func(h r3Observation) bool { return h.id == id })
		hs[j].style, hs[j].stamina = out.Phases[1].Horses[i].Style, out.Phases[4].Horses[i].Stamina
		hs[j].straightRank = 1
		for _, p := range out.Phases[3].Horses {
			if p.Position > out.Phases[3].Horses[i].Position {
				hs[j].straightRank++
			}
		}
	}
	gap := 0.0
	for _, f := range out.Finish {
		gap += f.Gap
		hs[f.Number-1].rank, hs[f.Number-1].gap = f.Rank, gap
	}
	for _, e := range out.Events {
		if e.Phase != "straight" {
			continue
		}
		j := slices.IndexFunc(hs[:len(in.Entries)], func(h r3Observation) bool { return h.id == e.HorseID })
		switch e.Type {
		case "early":
			hs[j].timing = 0
		case "standard":
			hs[j].timing = 1
		case "late":
			hs[j].timing = 2
		case "fade":
			hs[j].faded = true
		case "blocked":
			hs[j].blocked, hs[j].blockedLoss = true, e.Value
		}
	}
	return hs
}

// Affected* compares the same horse against the frozen R0, not against
// a different set of obstructed horses. Old blocked has its own denominator.
type r3Bin struct {
	Starts, Wins, Fades, Zero, Obstructed, Outside, Split, Held, Caught, FaderAhead, Conflict     int
	Pressure, ClearInside, ClearBraking, Expanded, ForcedStraight, ReleasedFront, Staged          int
	AffectedWins, PriorWins, AffectedFade, PriorFade, RankDelta, Improved, Worse, Braking, Over18 int
	DirectOver18, ConstraintOver18, FinishRecovery                                                int
	Extra, Loss, MaxLoss, Brake, AffectedGap, PriorGap                                            float64
	Direct, MaxDirect, MaxBrake, LossLengths, BrakeLengths, MaxBrakeLengths                       float64
}

func (b *r3Bin) add(h, ref r3Observation, a r3Decision, fields [5]LaneField, number int, scale float64) {
	add := func(value bool, to *int) {
		if value {
			(*to)++
		}
	}
	b.Starts++
	add(h.rank == 1, &b.Wins)
	add(h.faded, &b.Fades)
	add(h.stamina == 0, &b.Zero)
	if fields[2].Phase() == "middle" {
		add(fields[2].horses[number].Lane > fields[2].model.base(), &b.Expanded)
		add(fields[3].horses[number].Forced, &b.ForcedStraight)
	}
	add(a.frontID > 0, &b.Pressure)
	add(a.outcome == r3Clear, &b.ClearInside)
	add(a.outcome == r3Clear && a.brake > 0, &b.ClearBraking)
	if !a.obstructed() && !h.blocked {
		return
	}
	b.Obstructed++
	add(a.outcome == r3Outer, &b.Outside)
	add(a.outcome == r3Split, &b.Split)
	add(a.outcome == r3Held, &b.Held)
	add(a.caught, &b.Caught)
	add(a.fader, &b.FaderAhead)
	add(a.conflict, &b.Conflict)
	add(a.frontExited, &b.ReleasedFront)
	if h.blocked {
		a.loss = h.blockedLoss
	}
	add(h.rank == 1, &b.AffectedWins)
	add(ref.rank == 1, &b.PriorWins)
	add(h.faded, &b.AffectedFade)
	add(ref.faded, &b.PriorFade)
	add(h.rank < ref.rank, &b.Improved)
	add(h.rank > ref.rank, &b.Worse)
	add(a.brake > 0 || a.wait > 0, &b.Braking)
	add(a.wait > 0, &b.Staged)
	constraint := a.brake + a.wait
	direct := math.Max(0, a.loss-constraint)
	add(a.loss > 18, &b.Over18)
	add(direct > 18, &b.DirectOver18)
	add(constraint > 18, &b.ConstraintOver18)
	add(h.rank < h.straightRank, &b.FinishRecovery)
	b.Direct += direct
	b.MaxDirect = math.Max(b.MaxDirect, direct)
	b.MaxBrake = math.Max(b.MaxBrake, constraint)
	b.LossLengths += a.loss * scale
	b.BrakeLengths += constraint * scale
	b.MaxBrakeLengths = math.Max(b.MaxBrakeLengths, constraint*scale)
	b.RankDelta += h.rank - ref.rank
	b.Extra += a.extra
	b.Loss += a.loss
	b.MaxLoss = math.Max(b.MaxLoss, a.loss)
	b.Brake += constraint
	b.AffectedGap += h.gap
	b.PriorGap += ref.gap
}

type r3Season struct {
	Races, WinnerChanged, OrderChanged, Top3, DivisionOne, ChallengeStarts, ChallengeWins int
	FavoriteRun, LongestHorseRun                                                          int
	FavoriteDays                                                                          [3]int
	FavoriteWeeks                                                                         [15]int
	HorseWins                                                                             map[int]int
	FirstMargin, AdjacentMargin                                                           float64
	Gaps, Large                                                                           int
	By                                                                                    map[string]*r3Bin
	dayWins, weekWins, streak                                                             int
	horseStreak                                                                           map[int]int
}

func (s *r3Season) record(in EngineInput, out, base EngineResult, ref [8]r3Observation, pop map[int]int, tr r3Trace) {
	s.Races++
	if in.Race.Division == 1 {
		s.DivisionOne++
	}
	winner := out.Finish[0].HorseID
	s.HorseWins[winner]++
	if pop[winner] <= 3 {
		s.Top3++
	}
	if pop[winner] == 1 {
		s.dayWins++
		s.weekWins++
		s.streak++
		s.FavoriteRun = max(s.FavoriteRun, s.streak)
	} else {
		s.streak = 0
	}
	if s.Races%2 == 0 {
		s.FavoriteDays[s.dayWins]++
		s.dayWins = 0
	}
	if s.Races%14 == 0 {
		s.FavoriteWeeks[s.weekWins]++
		s.weekWins = 0
	}
	if winner != base.Finish[0].HorseID {
		s.WinnerChanged++
	}
	changed := false
	s.FirstMargin += out.Finish[1].Gap
	for i, f := range out.Finish {
		if f.HorseID != base.Finish[i].HorseID {
			changed = true
		}
		if i > 0 {
			s.AdjacentMargin += f.Gap
			s.Gaps++
			if f.GapDisplay == "大差" {
				s.Large++
			}
		}
	}
	if changed {
		s.OrderChanged++
	}
	total := [8]int{}
	best := 0
	for _, e := range in.Entries {
		for _, v := range e.Horse.Abilities {
			total[e.Number-1] += v
		}
		best = max(best, total[e.Number-1])
	}
	stats := r3Observations(in, out)
	for j, h := range stats[:len(in.Entries)] {
		if h.rank == 1 {
			s.horseStreak[h.id]++
			s.LongestHorseRun = max(s.LongestHorseRun, s.horseStreak[h.id])
		} else {
			s.horseStreak[h.id] = 0
		}
		if h.challenger {
			s.ChallengeStarts++
			if h.rank == 1 {
				s.ChallengeWins++
			}
		}
		entry, a := tr.fields[2].horses[j], tr.decisions[j]
		band := "80+"
		switch d := best - total[j]; {
		case d < 10:
			band = "00-09"
		case d < 40:
			band = "10-39"
		case d < 80:
			band = "40-79"
		}
		rank := 1
		for _, p := range tr.fields[2].horses[:len(in.Entries)] {
			if p.Position > entry.Position {
				rank++
			}
		}
		keys := []string{"all", "division/" + strconv.Itoa(in.Race.Division), "field/" + strconv.Itoa(len(in.Entries)),
			"style/" + strconv.Itoa(h.style), "distance/" + strconv.Itoa(DistanceGroup(in.Race.Distance)),
			"abilityGap/" + band, "pop/" + strconv.Itoa(pop[h.id]), "timing/" + strconv.Itoa(h.timing),
			"lane/" + strconv.Itoa(entry.Lane), "entryRank/" + strconv.Itoa(rank), "going/" + in.Race.Going}
		switch {
		case a.obstructed():
			keys = append(keys, "outcome/"+a.outcome)
		case h.blocked:
			keys = append(keys, "outcome/blocked")
		}
		if a.outcome == r3Outer {
			keys = append(keys, "steps/"+strconv.Itoa(a.target-entry.Lane))
		}
		if a.caught {
			keys = append(keys, "outcome/caught_fader")
		}
		if a.frontID > 0 {
			keys = append(keys, "density/"+strconv.Itoa(a.density))
		}
		for _, k := range keys {
			if s.By[k] == nil {
				s.By[k] = &r3Bin{}
			}
			s.By[k].add(h, ref[j], a, tr.fields, j, float64(in.Course.Straight)/2000)
		}
	}
}

type r3Report struct {
	Seed                                                                  int64
	Weeks                                                                 int
	Master, Schedule, Condition, Engine, Config, Odds, LaneVersion, Model string
	InputSHA, OddsSHA, ResultSHA                                          string
	Candidates                                                            map[string]*r3Season
}

type r3Sample struct {
	Input  EngineInput
	Result EngineResult
}

func saveR3(t *testing.T, path string, data any) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	err = json.NewEncoder(f).Encode(data)
	if closeErr := f.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestR3Study(t *testing.T) {
	if *r3Dir == "" {
		t.Skip("explicit -r3-dir required")
	}
	if *r3Weeks < 1 || *r3Weeks > 520 {
		t.Fatal("require 1–520 weeks")
	}
	var source io.Reader
	if *r3Schedule != "" {
		f, err := os.Open(*r3Schedule)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		gz, err := gzip.NewReader(f)
		if err != nil {
			t.Fatal(err)
		}
		defer gz.Close()
		source = gz
	}
	versions := strings.Split(*r3Profiles, ",")
	report := r3Report{Seed: *r3Seed, Weeks: *r3Weeks, Master: V9MasterVersion, Schedule: SlotScheduleVersion,
		Condition: ConditionVersion, Engine: EngineVersion, Config: EngineConfigVersion2, Odds: OddsVersion, LaneVersion: LaneVersionR1,
		Model: r3Engine, Candidates: map[string]*r3Season{}}
	for _, id := range append([]string{"R0", "R1"}, versions...) {
		if id != "R0" && id != "R1" {
			if _, err := r3Candidate(id); err != nil {
				t.Fatal(err)
			}
		}
		if report.Candidates[id] != nil {
			t.Fatal("duplicate profile")
		}
		report.Candidates[id] = &r3Season{HorseWins: map[int]int{}, horseStreak: map[int]int{}, By: map[string]*r3Bin{}}
	}
	inputHash, oddsHash, resultHash := sha256.New(), sha256.New(), sha256.New()
	encInput, encOdds, encResult := json.NewEncoder(inputHash), json.NewEncoder(oddsHash), json.NewEncoder(resultHash)
	seen := map[string]bool{}
	var samples []r3Sample
	err := visitR3R00Inputs(t.Context(), source, *r3Seed, *r3Weeks*14, func(in EngineInput, _ int) error {
		odds, err := CalculateOdds(in) // 一競走一回だけ、候補へは渡さない。
		if err != nil {
			return err
		}
		if err := encInput.Encode(in); err != nil {
			return err
		}
		if err := encOdds.Encode(odds); err != nil {
			return err
		}
		slices.SortFunc(odds.Entries, func(a, b OddsEntry) int {
			return cmp.Or(cmp.Compare(a.Tenths, b.Tenths), cmp.Compare(a.HorseID, b.HorseID))
		})
		pop := map[int]int{}
		for i, e := range odds.Entries {
			pop[e.HorseID] = i + 1
		}
		r0, err := RunRace(in)
		if err != nil {
			return err
		}
		r1, err := RunRaceWithLanes(in, LaneR1())
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(r0, r1.Result) {
			return fmt.Errorf("R1 feedback into R0")
		}
		if err := encResult.Encode(r0); err != nil {
			return err
		}
		ref := r3Observations(in, r0)
		// R0のレーン別集計は比較用の R1 中盤を重ねた観測で、割当は競走に不使用。
		for _, id := range []string{"R0", "R1"} {
			report.Candidates[id].record(in, r0, r0, ref, pop, r3Trace{fields: r1.Fields})
		}
		for _, id := range versions {
			trial := in
			trial.EngineVersion, trial.ConfigVersion = r3Engine, id
			out, tr, err := replayR3(trial)
			if err != nil {
				return err
			}
			if out.Pace != r0.Pace || !reflect.DeepEqual(out.Phases[:3], r0.Phases[:3]) {
				return fmt.Errorf("%s changed earlier phases", id)
			}
			c, _ := r3Candidate(id)
			if c.lanes == LaneR1() && tr.fields[2] != r1.Fields[2] {
				return fmt.Errorf("%s did not inherit real R1 middle", id)
			}
			if err := validateR3Geometry(tr, out); err != nil {
				return fmt.Errorf("%s %s: %w", in.RaceID, id, err)
			}
			report.Candidates[id].record(in, out, r0, ref, pop, tr)
			// 各版の各イベントの初出。内部レーン・抽選値・重みは保存しない。
			save := false
			for _, ev := range out.Events {
				if ev.Phase != "straight" {
					continue
				}
				key := id + "/" + ev.Type
				if !seen[key] {
					seen[key], save = true, true
				}
			}
			if save {
				samples = append(samples, r3Sample{trial, out})
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("R3 replay validation: %v", err)
	}
	report.InputSHA, report.OddsSHA, report.ResultSHA =
		fmt.Sprintf("%x", inputHash.Sum(nil)), fmt.Sprintf("%x", oddsHash.Sum(nil)), fmt.Sprintf("%x", resultHash.Sum(nil))
	path := filepath.Join(*r3Dir, strconv.FormatInt(*r3Seed, 10))
	saveR3(t, path+".samples.json", samples)
	saveR3(t, path+".json", report)
}

func TestR3SavedReplay(t *testing.T) {
	if *r3Replay == "" {
		t.Skip("explicit -r3-replay directory required")
	}
	files, err := filepath.Glob(filepath.Join(*r3Replay, "*.samples.json"))
	if err != nil || len(files) == 0 {
		t.Fatal("no replay samples", err)
	}
	var public []PublicEngineResult
	for _, file := range files {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var samples []r3Sample
		if err := json.Unmarshal(b, &samples); err != nil || len(samples) == 0 {
			t.Fatal(file, err)
		}
		for _, s := range samples {
			result, _, err := replayR3(s.Input)
			if err != nil || !reflect.DeepEqual(result, s.Result) {
				t.Fatalf("saved R3 mismatch %s %s: %v", file, s.Input.RaceID, err)
			}
			public = append(public, s.Result.Public())
		}
	}
	saveR3(t, *r3Projection, public)
	t.Logf("verified %d saved results (%d masters)", len(public), len(files))
}

// R1と同じ配置境界を、配置の生成関数とは別に結果側から検査する。
func validateR3Geometry(tr r3Trace, out EngineResult) error {
	for i, field := range tr.fields {
		for _, h := range field.Horses() {
			phase := out.Phases[i]
			j := slices.IndexFunc(phase.Horses, func(s EngineHorseState) bool { return s.HorseID == h.HorseID })
			if h.Lane < 1 || h.Lane > field.model.size || field.Occupied(h.Lane, h.Position, h.HorseID) ||
				j < 0 || phase.Horses[j] != h.EngineHorseState {
				return fmt.Errorf("invalid %s field for horse %d", field.Phase(), h.HorseID)
			}
		}
	}
	for _, h := range tr.fields[2].Horses() {
		a := tr.decisions[h.Number-1]
		if a.target < 1 || a.target > tr.fields[2].model.size || a.extra < 0 || a.loss < 0 ||
			(a.outcome == r3Held && (a.target != h.Lane || a.extra != 0)) {
			return fmt.Errorf("invalid outcome: %d %+v", h.HorseID, a)
		}
		if a.caught && (a.outcome != r3Held || !a.fader) {
			return fmt.Errorf("irrelevant fader: %d %+v", h.HorseID, a)
		}
		if a.outcome != "" {
			f, _ := tr.fields[3].Horse(h.HorseID)
			for _, p := range tr.fields[2].Horses() {
				if p.Position <= h.Position || tr.decisions[p.Number-1].target != a.target {
					continue
				}
				after, _ := tr.fields[3].Horse(p.HorseID)
				if after.Position-f.Position < tr.fields[2].model.config.MinGap-1e-9 {
					return fmt.Errorf("%s passed through horse %d in resolved lane, gap %.6f", a.outcome, p.HorseID, after.Position-f.Position)
				}
			}
		}
	}
	for _, e := range out.Events {
		if e.Type == "blocked" {
			return fmt.Errorf("legacy block leaked into R3")
		}
	}
	return nil
}
