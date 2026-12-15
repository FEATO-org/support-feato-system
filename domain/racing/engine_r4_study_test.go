//go:build racing_r4

package racing

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/rand"
	"os"
	"testing"
	"time"
)

var (
	r4Output = flag.String("r4-out", "", "new offline #102 report")
	r4Seed   = flag.Int64("r4-seed", 25001, "R00 master seed")
	r4Weeks  = flag.Int("r4-weeks", 52, "R00 weeks")
	r4Cache  = flag.String("r4-cache", "", "optional local R00 gzip JSONL")
)

type r4Interaction struct {
	WinnerVsGate, WinnerVsRoute, NovelWinner, OnlyCombined                           int
	NewObstruction, LostObstruction, NewSevere, LostSevere, NewSevereAfterLaneChange int
}

type r4Season struct {
	r3Season
	Market                              gateR2MarketTally
	Pair                                r4Interaction
	Eight, Inside, Outside, ClearOver18 int
	EarlyExtra                          float64
	profiles                            gateR2PublicProfiles
	history                             map[int]int
	seen                                map[string]bool
}

type r4Report struct {
	Seed                          int64
	Weeks                         int
	Versions                      []string
	InputSHA, OddsSHA, ResultsSHA string
	Runs                          map[string]*r4Season
	Public                        []PublicEngineResult
}

// 組み合わせの前後で同一競走・同一馬を対応付け、重い制動の相殺を分解する。
// 経路が広い内側の場合は、#76の妨害3帰結の分母へ混ぜず別計上する。
func (s *r4Season) paired(runs map[string]*r4Trial, gate, label string) {
	combined, h := runs[label], runs["H"]
	w, g, r, b := combined.out.Finish[0].HorseID, runs[gate].out.Finish[0].HorseID, h.out.Finish[0].HorseID, runs["R1"].out.Finish[0].HorseID
	d := &s.Pair
	if w != g {
		d.WinnerVsGate++
	}
	if w != r {
		d.WinnerVsRoute++
	}
	if w != b && w != g && w != r {
		d.NovelWinner++
		if g == b && r == b {
			d.OnlyCombined++
		}
	}
	for i, a := range combined.decisions {
		prior := h.decisions[i]
		if a.obstructed() && !prior.obstructed() {
			d.NewObstruction++
		}
		if !a.obstructed() && prior.obstructed() {
			d.LostObstruction++
		}
		now, then := a.obstructed() && a.loss > 18, prior.obstructed() && prior.loss > 18
		if now && !then {
			d.NewSevere++
			if a.lane != prior.lane {
				d.NewSevereAfterLaneChange++
			}
		}
		if !now && then {
			d.LostSevere++
		}
	}
}

func TestR4Study(t *testing.T) {
	if *r4Output == "" {
		t.Skip("明示的な -r4-out が必要です")
	}
	if *r4Weeks < 1 || *r4Weeks > 520 || StandardProfileDigest(gateR2TrialProfile) != gateR2TrialDigest {
		t.Fatal("invalid weeks or changed price model")
	}
	var source io.Reader
	if *r4Cache != "" {
		file, err := os.Open(*r4Cache)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		gz, err := gzip.NewReader(file)
		if err != nil {
			t.Fatal(err)
		}
		defer gz.Close()
		source = gz
	}
	report := r4Report{Seed: *r4Seed, Weeks: *r4Weeks, Versions: []string{V9MasterVersion, SlotScheduleVersion,
		ConditionVersion, EngineVersion, EngineConfigVersion2, OddsVersion, LaneVersionR1, r3Engine, r4Version}, Runs: map[string]*r4Season{}}
	// 対照の履歴は全候補を精算した最後に更新する。現在の脚質や結果を予想へ戻さない。
	names := []string{"R1", "G3", "L3", "H", "R4", "R4-L3", "R0"}
	for _, name := range names {
		report.Runs[name] = &r4Season{r3Season: r3Season{HorseWins: map[int]int{}, horseStreak: map[int]int{}, By: map[string]*r3Bin{}},
			profiles: gateR2PublicProfiles{}, history: map[int]int{}, seen: map[string]bool{}}
	}
	ctrl := report.Runs["R0"]
	input, price, results := sha256.New(), sha256.New(), sha256.New()
	encIn, encPrice, encResult := json.NewEncoder(input), json.NewEncoder(price), json.NewEncoder(results)
	rng := rand.New(rand.NewSource(gateR2SeasonSeed(*r4Seed, 0, 0, 2)))
	var previous time.Time
	limit := 14 * report.Weeks
	err := visitR3R00Inputs(t.Context(), source, report.Seed, limit, func(in EngineInput, _ int) error {
		if !previous.Add(3 * time.Minute).Before(in.Race.Start.Add(-6 * time.Minute)) {
			return fmt.Errorf("public history not yet available")
		}
		previous = in.Race.Start
		markets, err := gateR2Quotes(in, ctrl.Races == 0)
		if err != nil {
			return err
		}
		pop := map[int]int{}
		for i, q := range markets[0].Quotes {
			if other := markets[1].Quotes[i]; q.ID != other.ID || q.Tenths != other.Tenths {
				return fmt.Errorf("A0 and certified win prices differ")
			}
			pop[q.ID] = i + 1
		}
		r4Check(t, in, encIn.Encode(in))
		r4Check(t, in, encPrice.Encode(markets))
		runs := compareR4(t, in)
		base := runs["R0"].out
		ref := r3Observations(in, base)
		pick := in.Entries[rng.Intn(len(in.Entries))].Horse.ID
		for _, name := range names {
			x, s := runs[name], report.Runs[name]
			r4Check(t, in, encResult.Encode(x.out))
			tr := x.r3Trace
			if name == "R0" {
				tr = runs["R1"].r3Trace
			} // R0の横位置別集計だけR1を重ねる
			s.record(in, x.out, base, ref, pop, tr)
			win := x.out.Finish[0]
			if len(in.Entries) == 8 {
				s.Eight++
				if win.Number == 1 {
					s.Inside++
				}
				if win.Number == 8 {
					s.Outside++
				}
			}
			for _, a := range x.decisions {
				if a.outcome == r3Clear && a.loss > 18 {
					s.ClearOver18++
				}
			}
			hs := gateR2Observations(in, x.out)
			starters := hs[:len(in.Entries)]
			if name == "R4" || name == "R4-L3" || name == "G3" || name == "L3" {
				gate := "G3"
				if name == "R4-L3" || name == "L3" {
					gate = "L3"
				}
				observeGateR2Lanes(starters, x.fields, mustGateR2Candidate(t, gate))
				for _, h := range starters {
					s.EarlyExtra += h.supplemental
				}
				if name != gate {
					s.paired(runs, gate, name)
					fresh := false
					for _, e := range x.out.Events {
						if e.Phase == "straight" && !s.seen[e.Type] {
							fresh, s.seen[e.Type] = true, true
						}
					}
					if fresh {
						report.Public = append(report.Public, x.out.Public())
					}
				}
			}
			if err := s.Market.record(markets[1], starters, pick, win.HorseID, s.history, ctrl.history, s.profiles, ctrl.profiles, limit); err != nil {
				return err
			}
			recordGatePublicHistory(x.out.Public(), s.history)
			s.profiles.observe(starters)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	report.InputSHA, report.OddsSHA, report.ResultsSHA = fmt.Sprintf("%x", input.Sum(nil)), fmt.Sprintf("%x", price.Sum(nil)), fmt.Sprintf("%x", results.Sum(nil))
	saveR3(t, *r4Output, report)
}
