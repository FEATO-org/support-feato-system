package racing

import (
	"fmt"
	"slices"
	"testing"
)

type gateR2SwapTally struct {
	Pairs, BetterEarly, WorseEarly, InnerOnlyWins, OuterOnlyWins int
	InnerScoreAhead, TiedScore                                   int
	EarlyRankSquared, GroupRankSquared                           int
	Inner, Outer                                                 gateR2Counts
}

func (s *gateR2SwapTally) observe(inner, outer gateR2Observation, scoreDiff float64) {
	s.Pairs++
	s.Inner.add(inner)
	s.Outer.add(outer)
	delta := outer.earlyRank - inner.earlyRank
	groupDelta := outer.groupRank - inner.groupRank
	s.EarlyRankSquared += delta * delta
	s.GroupRankSquared += groupDelta * groupDelta
	switch {
	case delta > 0:
		s.BetterEarly++
	case delta < 0:
		s.WorseEarly++
	}
	if inner.rank == 1 && outer.rank != 1 {
		s.InnerOnlyWins++
	}
	if outer.rank == 1 && inner.rank != 1 {
		s.OuterOnlyWins++
	}
	if scoreDiff > 0 {
		s.InnerScoreAhead++
	} else if scoreDiff == 0 {
		s.TiedScore++
	}
}

func TestGateR2StudySwap(t *testing.T) {
	if *gateR2SwapPairs == 0 || *gateR2ReportPath == "" {
		t.Skip("explicit -gate-r2-swap-pairs and -gate-r2-report required")
	}
	if *gateR2SwapPairs < 0 || *gateR2SwapPairs > 100000 {
		t.Fatal("invalid matrix size")
	}
	candidates, err := selectGateR2Candidates(*gateR2CandidateIDs)
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]map[string]*gateR2SwapTally{}
	for n := 4; n <= 8; n++ {
		for style := range 4 {
			in := gateR2Fixture(t, n, style)
			out := gateR2Exchange(in, 1, n)
			bin := map[string]*gateR2SwapTally{}
			rows[fmt.Sprintf("%d/%d", n, style)] = bin
			for _, c := range candidates {
				bin[c.name] = &gateR2SwapTally{}
			}
			for i := range *gateR2SwapPairs {
				in.Seed = gateR2SeasonSeed(108500+int64(i), n, style, 1)
				out.Seed = in.Seed
				var start EnginePhase
				var independent []EngineEvent
				for j, c := range candidates {
					innerRun, err := runGateR2Race(in, c)
					if err != nil {
						t.Fatal(err)
					}
					outerRun, err := runGateR2Race(out, c)
					if err != nil {
						t.Fatal(err)
					}
					inner, outer := innerRun.Result, outerRun.Result
					if j == 0 { // 固定されたリスト順の先頭はR0。
						start = inner.Phases[0]
						independent = gateR2UnchangedRandomEvents(inner)
					}
					for _, result := range []EngineResult{inner, outer} {
						if !slices.Equal(start.Horses, result.Phases[0].Horses) ||
							!slices.Equal(independent, gateR2UnchangedRandomEvents(result)) {
							t.Fatalf("%d/%d seed %d %s: changed independent events", n, style, in.Seed, c.name)
						}
					}
					ih, oh := gateR2Observations(in, inner), gateR2Observations(out, outer)
					if ih[0].id != oh[n-1].id || ih[0].primary != style || oh[n-1].primary != style {
						t.Fatal("gate swap did not retain subject and first style")
					}
					if (c.name == "R0" || c.name == "R1") && (ih[0].earlyRank != oh[n-1].earlyRank || ih[0].rank != oh[n-1].rank ||
						ih[0].stamina != oh[n-1].stamina) {
						t.Fatal("control changed under gate swap")
					}
					// 同一条件2頭の序盤素点差を共通乱数から別集計。実際の
					// 集団内順位や勝敗は上で RunRace と同じ経路から取得する。
					scoreDiff := (draw(in.Seed, ih[0].id, 4) - draw(in.Seed, ih[n-1].id, 4)) * 2 * engineConfigV2.earlyNoise
					scoreDiff += c.score(1, n, style) - c.score(n, n, style)
					if c.lanes {
						for _, run := range []LaneResult{innerRun, outerRun} {
							if err := verifyGateR2Lanes(run); err != nil {
								t.Fatal(err)
							}
						}
						observeGateR2Lanes(ih[:n], innerRun.Fields, c)
						observeGateR2Lanes(oh[:n], outerRun.Fields, c)
					}
					bin[c.name].observe(ih[0], oh[n-1], scoreDiff)
				}
			}
		}
	}
	writeGateReport(t, rows)
}
