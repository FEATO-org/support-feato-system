package racing

import (
	"fmt"
	"slices"
)

type gateR2CostMode uint8

const (
	gateR2NoCost gateR2CostMode = iota
	gateR2NumberCost
	gateR2LaneCost
)

type gateR2Candidate struct {
	name                string
	lanes               bool
	evaluation, stamina [4]float64 // 逃げ・先行・差し・追込
	midfieldOuter       float64
	costMode            gateR2CostMode
}

// R0はG0。R1は同じ競走規則に横位置の観測だけを足す。L2/L3は
// G2/G3の消費を差し替える比較で、馬番消費と実レーン消費は排他的。
func gateR2Candidates() []gateR2Candidate {
	k, c := [4]float64{1.5, 1, 0, 0}, [4]float64{1.5, 1, .5, .25}
	g3 := func(name string, scale float64, outer float64, mode gateR2CostMode) gateR2Candidate {
		p := gateR2Candidate{name, true, k, c, outer, mode}
		for i := range k {
			p.evaluation[i] *= scale
			p.stamina[i] *= scale
		}
		return p
	}
	return []gateR2Candidate{
		{name: "R0"},
		{name: "R1", lanes: true},
		{name: "G1", lanes: true, evaluation: k},
		{name: "G2", lanes: true, stamina: c, costMode: gateR2NumberCost},
		g3("G3x0.5", .5, 0, gateR2NumberCost),
		g3("G3", 1, 0, gateR2NumberCost),
		g3("G3x1.5", 1.5, 0, gateR2NumberCost),
		g3("G4", 1, .25, gateR2NumberCost),
		{name: "L2", lanes: true, stamina: c, costMode: gateR2LaneCost},
		g3("L3", 1, 0, gateR2LaneCost),
	}
}

func gateR2CandidateByName(name string) (gateR2Candidate, bool) {
	if name == "G0" {
		name = "R0"
	}
	for _, p := range gateR2Candidates() {
		if p.name == name {
			return p, true
		}
	}
	return gateR2Candidate{}, false
}

func (p gateR2Candidate) score(number, field, style int) float64 {
	g := float64(field+1-2*number) / 7
	result := p.evaluation[style] * g
	if style == 2 && p.midfieldOuter != 0 {
		result += p.midfieldOuter * max(0, -g)
	}
	return result
}

func gateR2Nominal(start LaneHorse, model LaneModel) int {
	// #159のN→基本域の名目圧縮を差し引くための基準点。配置はAdvanceだけが行う。
	return 1 + (start.Lane-1)*model.base()/model.size
}

func (p gateR2Candidate) additionalCost(model LaneModel, start, early LaneHorse) float64 {
	var steps int
	switch p.costMode {
	case gateR2NumberCost:
		steps = start.Number - 1
	case gateR2LaneCost:
		residual := absLane(early.Lane - gateR2Nominal(start, model))
		steps = max(early.Lane-1, residual)
	}
	return float64(steps) / 7 * p.stamina[early.Style]
}

// gateR2EarlyStage はR4比較にも利用する検証専用入口。startPhase直後の
// LaneFieldを受け取り、後続に「同じ配置・加算後の体力」の全馬を返す。
// 既存序盤で基礎消費した後、得られた横位置に対して補助消費を一度だけ行う。
func gateR2EarlyStage(in EngineInput, out *EngineResult, runners []*engineRunner, model LaneModel, start LaneField, variant gateR2Candidate) (LaneField, error) {
	if !variant.lanes || model.config != LaneR1() || start.phase != "start" || start.model != model || len(runners) != model.size ||
		model.seed != in.Seed || model.raceID != in.RaceID || model.engineConfig != in.ConfigVersion {
		return LaneField{}, fmt.Errorf("gate R2 requires an R1 start field")
	}
	if variant.name != "R1" && in.ConfigVersion != EngineConfigVersion2 {
		return LaneField{}, fmt.Errorf("gate R2 requires engine config 2")
	}
	var score func(int, int, int) float64
	if variant.evaluation != [4]float64{} || variant.midfieldOuter != 0 {
		score = variant.score
	}
	earlyPhaseWithGateScore(in, out, runners, score)
	phase := &out.Phases[len(out.Phases)-1]
	placed, err := model.Advance(start, *phase, out.Events)
	if err != nil {
		return LaneField{}, err
	}
	if variant.costMode == gateR2NoCost {
		return placed, nil
	}
	for i, runner := range runners {
		id := runner.entry.Horse.ID
		a, aOK := start.Horse(id)
		b, bOK := placed.Horse(id)
		if !aOK || !bOK {
			return LaneField{}, fmt.Errorf("missing lane state for horse %d", id)
		}
		spend(runner, variant.additionalCost(model, a, b))
		phase.Horses[i].Stamina = runner.stamina
	}
	return placed.WithStamina(*phase)
}

func runGateR2Race(in EngineInput, variant gateR2Candidate) (LaneResult, error) {
	if !variant.lanes {
		out, err := RunRace(in)
		return LaneResult{Result: out}, err
	}
	model, err := NewLaneModel(in, LaneR1())
	if err != nil {
		return LaneResult{}, err
	}
	run := LaneResult{Config: LaneR1(), Result: EngineResult{
		RaceID: in.RaceID, EngineVersion: in.EngineVersion, ConfigVersion: in.ConfigVersion,
	}}
	out := &run.Result
	entries := slices.Clone(in.Entries)
	slices.SortFunc(entries, func(a, b EngineEntry) int { return a.Horse.ID - b.Horse.ID })
	runners := make([]*engineRunner, 0, len(entries))
	for _, e := range entries {
		runners = append(runners, makeRunner(in, e))
	}
	startPhase(in, out, runners)
	run.Fields[0], err = model.Advance(LaneField{}, out.Phases[0], out.Events)
	if err != nil {
		return LaneResult{}, err
	}
	run.Fields[1], err = gateR2EarlyStage(in, out, runners, model, run.Fields[0], variant)
	if err != nil {
		return LaneResult{}, err
	}
	for i, phase := range []func(EngineInput, *EngineResult, []*engineRunner){middlePhase, straightPhase, finishPhase} {
		phase(in, out, runners)
		j := i + 2
		run.Fields[j], err = model.Advance(run.Fields[j-1], out.Phases[j], out.Events)
		if err != nil {
			return LaneResult{}, err
		}
	}
	return run, nil
}

func verifyGateR2Lanes(run LaneResult) error {
	for i, f := range run.Fields {
		p := run.Result.Phases[i]
		if f.phase != p.Name || f.model.size != len(p.Horses) {
			return fmt.Errorf("wrong phase or field size")
		}
		for j, s := range f.horses[:f.model.size] {
			if s.Number != j+1 || s.Lane < 1 || s.Lane > f.model.size ||
				!slices.Contains(p.Horses, s.EngineHorseState) {
				return fmt.Errorf("invalid placement/state in %s", f.phase)
			}
			for _, other := range f.horses[:j] {
				gap := s.RelativeTo(other)
				if gap.LaneGap == 0 && gap.PositionGap > -f.model.config.MinGap && gap.PositionGap < f.model.config.MinGap {
					return fmt.Errorf("overlap in %s", f.phase)
				}
			}
		}
	}
	return nil
}
