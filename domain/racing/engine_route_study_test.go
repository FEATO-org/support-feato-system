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
	routeDirectory  = flag.String("route-dir", "", "new offline study output directory")
	routeSeed       = flag.Int64("route-seed", 25001, "V9 master seed")
	routeWeeks      = flag.Int("route-weeks", 52, "whole weeks, 1–520")
	routeSource     = flag.String("route-schedule", "", "optional R00 gzip JSONL; default: standard generator")
	routeVersions   = flag.String("route-profiles", "2-S1", "comma-separated experimental config versions")
	routeProjection = flag.String("route-projection", "", "exclusive public projection path")
	routeReplay     = flag.String("route-replay", "", "replay saved samples and project to public DTOs")
)

// Affected* は妨害を受けた馬だけを同じ入力のR00と突き合わせる。
// R00では旧 blocked、候補では進路抽選対象。両群の分母は一致しない。
type routeBin struct {
	Starts, Wins, Fades, Zero, Obstructed, Outside, Split, Held, Caught, FaderAhead, Conflict, Overflow, Released int
	AffectedWins, PriorWins, AffectedFade, PriorFade, RankDelta, Improved, Worse, Braking, Over18                 int
	Extra, Loss, MaxLoss, Brake, AffectedGap, PriorGap                                                            float64
}

func (b *routeBin) add(h, ref gateObservation, a routeAction, overflow bool) {
	b.Starts++
	if h.rank == 1 {
		b.Wins++
	}
	if h.faded {
		b.Fades++
	}
	if h.stamina[4] == 0 {
		b.Zero++
	}
	if overflow {
		b.Overflow++
	}
	switch a.outcome {
	case "":
		return
	case routeOut:
		b.Outside++
	case routeSplit:
		b.Split++
	case routeHeld:
		b.Held++
		if a.fading {
			b.Caught++
		}
	}
	b.Obstructed++
	if a.fading {
		b.FaderAhead++
	}
	if a.conflict {
		b.Conflict++
	}
	if a.released > 0 {
		b.Released++
	}
	if h.rank == 1 {
		b.AffectedWins++
	}
	if ref.rank == 1 {
		b.PriorWins++
	}
	if h.faded {
		b.AffectedFade++
	}
	if ref.faded {
		b.PriorFade++
	}
	if h.rank < ref.rank {
		b.Improved++
	}
	if h.rank > ref.rank {
		b.Worse++
	}
	if a.brake > 0 {
		b.Braking++
	}
	if a.loss > 18 {
		b.Over18++
	}
	b.RankDelta += h.rank - ref.rank
	b.Extra += a.extra
	b.Loss += a.loss
	b.MaxLoss = math.Max(b.MaxLoss, a.loss)
	b.Brake += a.brake
	b.AffectedGap += h.gap
	b.PriorGap += ref.gap
}

type routeSeason struct {
	Races, WinnerChanged, OrderChanged, Top3, DivisionOne, ChallengeStarts, ChallengeWins int
	FavoriteRun, LongestHorseRun                                                          int
	FavoriteDays                                                                          [3]int
	FavoriteWeeks                                                                         [15]int
	HorseWins                                                                             map[int]int
	FirstMargin, AdjacentMargin                                                           float64
	Gaps, Large                                                                           int
	By                                                                                    map[string]*routeBin
	dayWins, weekWins, streak                                                             int
	horseStreak                                                                           map[int]int
}

func (s *routeSeason) record(in EngineInput, out, base EngineResult, ref [8]gateObservation, pop map[int]int, tr routeTrace, lanes int) {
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
	stats := gateObservations(in, out)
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
		entry, a := tr.byID(h.id)
		// 対照には比較用の横位置だけ付与。進路の結果・減点は一切使わない。
		if out.EngineVersion == EngineVersion {
			a = routeAction{}
			for _, event := range out.Events {
				if event.HorseID == h.id && event.Type == "blocked" {
					a.outcome, a.loss = "blocked", event.Value
				}
			}
		}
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
		for _, p := range tr.pack {
			if p.at > entry.at {
				rank++
			}
		}
		keys := []string{"all", "division/" + strconv.Itoa(in.Race.Division), "field/" + strconv.Itoa(len(in.Entries)),
			"style/" + strconv.Itoa(h.actual), "distance/" + strconv.Itoa(DistanceGroup(in.Race.Distance)),
			"abilityGap/" + band, "pop/" + strconv.Itoa(pop[h.id]), "timing/" + entry.timingEvent,
			"lane/" + strconv.Itoa(entry.lane+1), "entryRank/" + strconv.Itoa(rank), "going/" + in.Race.Going}
		if a.outcome != "" {
			keys = append(keys, "outcome/"+a.outcome)
		}
		if a.outcome == routeOut {
			keys = append(keys, "steps/"+strconv.Itoa(a.target-entry.lane))
		}
		if a.fading && a.outcome == routeHeld {
			keys = append(keys, "outcome/caught_fader")
		}
		for _, k := range keys {
			if s.By[k] == nil {
				s.By[k] = &routeBin{}
			}
			s.By[k].add(h, ref[j], a, entry.lane >= lanes)
		}
	}
}

type routeStudyReport struct {
	Seed                                                            int64
	Weeks                                                           int
	Master, Schedule, Condition, Engine, Config, Odds, RouteVersion string
	InputSHA, OddsSHA                                               string
	Candidates                                                      map[string]*routeSeason
}

type routeSample struct {
	Input  EngineInput
	Result EngineResult
}

func saveRouteData(t *testing.T, path string, data any) {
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

func TestRouteStudy(t *testing.T) {
	if *routeDirectory == "" {
		t.Skip("explicit -route-dir required")
	}
	if *routeWeeks < 1 || *routeWeeks > 520 {
		t.Fatal("require 1–520 weeks")
	}
	var source io.Reader
	if *routeSource != "" {
		f, err := os.Open(*routeSource)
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
	versions := strings.Split(*routeVersions, ",")
	report := routeStudyReport{Seed: *routeSeed, Weeks: *routeWeeks, Master: V9MasterVersion, Schedule: SlotScheduleVersion,
		Condition: ConditionVersion, Engine: EngineVersion, Config: EngineConfigVersion2, Odds: OddsVersion, RouteVersion: routeEngine,
		Candidates: map[string]*routeSeason{}}
	for _, id := range append([]string{"R00"}, versions...) {
		if id != "R00" {
			if _, err := routeConfigFor(id); err != nil {
				t.Fatal(err)
			}
		}
		if report.Candidates[id] != nil {
			t.Fatal("duplicate profile")
		}
		report.Candidates[id] = &routeSeason{HorseWins: map[int]int{}, horseStreak: map[int]int{}, By: map[string]*routeBin{}}
	}
	inputHash, oddsHash := sha256.New(), sha256.New()
	encInput, encOdds := json.NewEncoder(inputHash), json.NewEncoder(oddsHash)
	seen := map[string]bool{}
	var samples []routeSample
	err := visitR00Inputs(t.Context(), source, *routeSeed, *routeWeeks*14, func(in EngineInput, _ int) error {
		// 発売時のA0を一度だけ凍結。候補には順位・価格を渡さない。
		odds, err := CalculateOdds(in)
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
		base, err := RunRace(in)
		if err != nil {
			return err
		}
		ref := gateObservations(in, base)
		for i, id := range versions {
			trial := in
			trial.EngineVersion, trial.ConfigVersion = routeEngine, id
			out, tr, err := replayRoute(trial)
			if err != nil {
				return err
			}
			if out.Pace != base.Pace || !reflect.DeepEqual(out.Phases[:3], base.Phases[:3]) {
				return fmt.Errorf("%s changed earlier phases", id)
			}
			assertRouteGeometry(t, tr, out)
			config, _ := routeConfigFor(id)
			if i == 0 {
				report.Candidates["R00"].record(in, base, base, ref, pop, tr, config.lanes)
			}
			report.Candidates[id].record(in, out, base, ref, pop, tr, config.lanes)
			// 各版の代表例を保存。横位置・判定重みや抽選値は保存しない。
			save := false
			for _, ev := range out.Events {
				if ev.Phase != "straight" {
					continue
				}
				if ev.Type == "blocked" {
					return fmt.Errorf("legacy and experimental impediments mixed")
				}
				key := id + "/" + ev.Type
				if !seen[key] {
					seen[key], save = true, true
				}
			}
			if save {
				samples = append(samples, routeSample{trial, out})
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	report.InputSHA, report.OddsSHA = fmt.Sprintf("%x", inputHash.Sum(nil)), fmt.Sprintf("%x", oddsHash.Sum(nil))
	path := filepath.Join(*routeDirectory, strconv.FormatInt(*routeSeed, 10))
	saveRouteData(t, path+".samples.json", samples)
	saveRouteData(t, path+".json", report)
}

// 版付き入力からの再計算と、保存済みの結果からの公開投影は別々に実施。
// 実況側に渡すのは検証後の公開DTOだけ。
func TestRouteSavedReplay(t *testing.T) {
	if *routeReplay == "" {
		t.Skip("explicit -route-replay directory required")
	}
	files, err := filepath.Glob(filepath.Join(*routeReplay, "*.samples.json"))
	if err != nil || len(files) == 0 {
		t.Fatal("no replay samples", err)
	}
	var public []PublicEngineResult
	for _, file := range files {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var samples []routeSample
		if err := json.Unmarshal(b, &samples); err != nil || len(samples) == 0 {
			t.Fatal(file, err)
		}
		for _, s := range samples {
			result, _, err := replayRoute(s.Input)
			if err != nil || !reflect.DeepEqual(result, s.Result) {
				t.Fatalf("replay mismatch %s %s: %v", file, s.Input.RaceID, err)
			}
			public = append(public, s.Result.Public())
		}
	}
	saveRouteData(t, *routeProjection, public)
	t.Logf("verified %d saved results (%d masters)", len(public), len(files))
}
