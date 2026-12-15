package racing

import (
	"fmt"
	"slices"
	"testing"
)

type gateSwapTally struct {
	Pairs, BetterEarly, WorseEarly, InnerOnlyWins, OuterOnlyWins int
	InnerScoreAhead, TiedScore                                   int
	EarlyRankSquared, GroupRankSquared                           int
	Inner, Outer                                                 gateCounts
}

func (s *gateSwapTally) observe(inner, outer gateObservation, scoreDiff float64) {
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

func TestGateStudySwap(t *testing.T) {
	if *gateSwapPairs == 0 || *gateReportPath == "" {
		t.Skip("explicit -gate-swap-pairs and -gate-report required")
	}
	if *gateSwapPairs < 0 || *gateSwapPairs > 100000 {
		t.Fatal("invalid matrix size")
	}
	candidates, err := selectGateCandidates(*gateCandidateIDs)
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]map[string]*gateSwapTally{}
	for n := 4; n <= 8; n++ {
		for style := range 4 {
			in := gateFixture(t, n, style)
			out := gateExchange(in, 1, n)
			bin := map[string]*gateSwapTally{}
			rows[fmt.Sprintf("%d/%d", n, style)] = bin
			for _, c := range candidates {
				bin[c.name] = &gateSwapTally{}
			}
			for i := range *gateSwapPairs {
				in.Seed = gateSeasonSeed(108500+int64(i), n, style, 1)
				out.Seed = in.Seed
				var start EnginePhase
				var independent []EngineEvent
				for j, c := range candidates {
					inner, err := runRace(in, c.gate)
					if err != nil {
						t.Fatal(err)
					}
					outer, err := runRace(out, c.gate)
					if err != nil {
						t.Fatal(err)
					}
					if j == 0 { // 固定されたリスト順の先頭はG0。
						start = inner.Phases[0]
						independent = gateUnchangedRandomEvents(inner)
					}
					for _, result := range []EngineResult{inner, outer} {
						if !slices.Equal(start.Horses, result.Phases[0].Horses) ||
							!slices.Equal(independent, gateUnchangedRandomEvents(result)) {
							t.Fatalf("%d/%d seed %d %s: changed independent events", n, style, in.Seed, c.name)
						}
					}
					ih, oh := gateObservations(in, inner), gateObservations(out, outer)
					if ih[0].id != oh[n-1].id || ih[0].primary != style || oh[n-1].primary != style {
						t.Fatal("gate swap did not retain subject and first style")
					}
					if c.gate == nil && (ih[0].earlyRank != oh[n-1].earlyRank || ih[0].rank != oh[n-1].rank ||
						ih[0].stamina != oh[n-1].stamina) {
						t.Fatal("control changed under gate swap")
					}
					// 同一条件2頭の序盤素点差を共通乱数から別集計。実際の
					// 集団内順位や勝敗は上で RunRace と同じ経路から取得する。
					scoreDiff := (draw(in.Seed, ih[0].id, 4) - draw(in.Seed, ih[n-1].id, 4)) * 2 * engineConfigV2.earlyNoise
					if c.gate != nil {
						scoreDiff += c.gate.score(1, n, style) - c.gate.score(n, n, style)
					}
					bin[c.name].observe(ih[0], oh[n-1], scoreDiff)
				}
			}
		}
	}
	writeGateReport(t, rows)
}
