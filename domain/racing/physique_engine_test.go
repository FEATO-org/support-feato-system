package racing

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"slices"
)

func (r bodyRule) valid() bool {
	switch r.Weight {
	case "W00", "W01", "W02", "H", "S":
		return r.Scale == .5 || r.Scale == 1 || r.Scale == 1.5
	}
	return false
}

// R03。符号反転は W01 のみ。H と S は作用点を分離した診断専用。
func (r bodyRule) effects(x float64) (h, s float64, err error) {
	if !r.valid() || !finite(x) || math.Abs(x) > 8 {
		return 0, 0, fmt.Errorf("invalid weight rule or deviation")
	}
	if r.Weight == "W00" || x == 0 {
		return 0, 0, nil
	}
	if r.Weight == "W01" {
		x = -x
	}
	a := math.Abs(x)
	e := max(0, a-2)
	floor := 0.
	if e > 0 {
		floor = .2
	}
	if x > 0 {
		h = clamp(r.Scale*(-.9*e-.5*e*e), -15, 0)
		s = clamp(r.Scale*(.6*min(a, 2)-.15*e*e), floor, 2)
	} else {
		h = clamp(r.Scale*(.9*min(a, 2)-.15*e*e), floor, 4)
		s = clamp(r.Scale*(-.6*e-.5*e*e), -12, 0)
	}
	if r.Weight == "H" {
		s = 0
	}
	if r.Weight == "S" {
		h = 0
	}
	return h, s, nil
}

// R03/R04。必ず未補正の makeRunner から開始。調子 clamp と芝砂補正後の
// 実効速度、初期最大体力だけを1回補正し、基礎スタミナや消耗率には触れない。
func (r bodyRule) runner(in EngineInput, e EngineEntry, v bodyMeasure) (*engineRunner, error) {
	if !v.Profile.valid() || !validKG(v.Profile.Base, v.KG) {
		return nil, fmt.Errorf("invalid measurement")
	}
	h, s, err := r.effects(v.deviation())
	if err != nil {
		return nil, err
	}
	row := makeRunner(in, e)
	row.a[0] *= 1 + s/100
	row.stamina *= 1 + h/100
	if r.Gait {
		q := float64(v.Profile.Gait) / 5 * r.Scale
		row.earlyBonus = -q
		row.sharpRate = .25 * q
		row.straightBonus = 2 * q * clamp(float64(in.Course.Straight-400)/150, -1, 1)
	}
	return row, nil
}

// 既存の5フェーズと目的別乱数を再利用し、旧版の RunRace には試験設定を渡さない。
func (card bodyCard) run(in EngineInput) (EngineResult, error) {
	if err := ValidateEngineInput(in); err != nil {
		return EngineResult{}, err
	}
	data, err := json.Marshal(in)
	if err != nil || sha256.Sum256(data) != card.InputSHA || card.Version != bodyVersion || card.RaceID != in.RaceID || card.MasterSHA == ([32]byte{}) ||
		!card.At.Equal(in.Race.Start) || bodyModels[card.Model].Tau == 0 || len(card.Rows) != len(in.Entries) {
		return EngineResult{}, fmt.Errorf("wrong weight snapshot")
	}
	out := EngineResult{RaceID: in.RaceID, EngineVersion: in.EngineVersion, ConfigVersion: in.ConfigVersion}
	rows := make([]*engineRunner, 0, len(in.Entries))
	for _, e := range in.Entries {
		row, err := card.Rule.runner(in, e, card.Rows[e.Horse.ID])
		if err != nil {
			return EngineResult{}, err
		}
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b *engineRunner) int { return a.entry.Horse.ID - b.entry.Horse.ID })
	startPhase(in, &out, rows)
	earlyPhase(in, &out, rows)
	middlePhase(in, &out, rows)
	straightPhase(in, &out, rows)
	finishPhase(in, &out, rows)
	for _, p := range out.Phases {
		for _, h := range p.Horses {
			if !finite(h.Stamina) || !finite(h.Position) {
				return EngineResult{}, fmt.Errorf("non-finite snapshot")
			}
		}
	}
	return out, nil
}
