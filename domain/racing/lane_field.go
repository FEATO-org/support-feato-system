package racing

import (
	"fmt"
	"math"
	"slices"
)

// LaneVersionR1 は既存のエンジン版・設定版とは独立した検証専用の版。
const LaneVersionR1 = "R1"

type LaneConfig struct {
	Version              string
	BaseLanes, MoveLimit int
	MinGap, InwardChance float64
	InnerBias, Jitter    float64
}

// LaneR1 は比較の基準であって、本番の既定値ではない。
func LaneR1() LaneConfig {
	return LaneConfig{Version: LaneVersionR1, BaseLanes: 4, MoveLimit: 1, MinGap: 1, InwardChance: .25, InnerBias: .35, Jitter: 1}
}

func (c LaneConfig) valid() bool {
	return c.Version == LaneVersionR1 && c.BaseLanes >= 3 && c.BaseLanes <= 5 &&
		c.MoveLimit >= 1 && c.MoveLimit <= 2 && c.MinGap > 0 && c.MinGap <= 1 &&
		c.InwardChance >= 0 && c.InwardChance <= 1 && c.InnerBias >= 0 && c.InnerBias <= 1 &&
		c.Jitter >= 0 && c.Jitter <= 2
}

// LaneModel は馬番順のIDだけを複製し、入力のスライスを保持しない。
// モデルを含む LaneField も値型のため、前区間を変更したり別レースを混ぜたりしない。
type LaneModel struct {
	config               LaneConfig
	raceID, engineConfig string
	seed                 int64
	ids                  [8]int
	size                 int
}

func NewLaneModel(in EngineInput, config LaneConfig) (LaneModel, error) {
	if err := ValidateEngineInput(in); err != nil {
		return LaneModel{}, err
	}
	if !config.valid() {
		return LaneModel{}, fmt.Errorf("invalid lane configuration")
	}
	m := LaneModel{config: config, raceID: in.RaceID, engineConfig: in.ConfigVersion, seed: in.Seed, size: len(in.Entries)}
	for _, entry := range in.Entries {
		m.ids[entry.Number-1] = entry.Horse.ID
	}
	return m, nil
}

func (m LaneModel) base() int { return min(m.config.BaseLanes, m.size) }

// LaneHorse は区間終了時の内部観測。Preferred は第1希望、Forced は自主候補も維持も不可能だった再配置。
type LaneHorse struct {
	EngineHorseState
	Number, Lane, Preferred int
	Forced                  bool
}

type LaneField struct {
	model  LaneModel
	phase  string
	horses [8]LaneHorse
}

func (f LaneField) Phase() string { return f.phase }

// Horses は馬番順のコピーを返す。0 は旧結果・未設定であり、実際のレーンは 1..N。
func (f LaneField) Horses() []LaneHorse { return slices.Clone(f.horses[:f.model.size]) }

func (f LaneField) Horse(id int) (LaneHorse, bool) {
	for i := range f.model.size {
		if f.horses[i].HorseID == id {
			return f.horses[i], true
		}
	}
	return LaneHorse{}, false
}

// LaneRelation は基準馬から見た符号付き差。前方・外側が正、並走は前後差0。
type LaneRelation struct {
	Other       LaneHorse
	PositionGap float64
	LaneGap     int
}

func (h LaneHorse) RelativeTo(other LaneHorse) LaneRelation {
	return LaneRelation{Other: other, PositionGap: other.Position - h.Position, LaneGap: other.Lane - h.Lane}
}

// Nearest は同レーンの前 (ahead=true) または後の最寄り馬。並走を含めない。
func (f LaneField) Nearest(id int, ahead bool) (LaneRelation, bool) {
	h, ok := f.Horse(id)
	if !ok {
		return LaneRelation{}, false
	}
	var best LaneRelation
	for _, other := range f.horses[:f.model.size] {
		gap := h.RelativeTo(other)
		if gap.LaneGap != 0 || gap.PositionGap == 0 || (gap.PositionGap > 0) != ahead {
			continue
		}
		if best.Other.HorseID == 0 || math.Abs(gap.PositionGap) < math.Abs(best.PositionGap) {
			best = gap
		}
	}
	return best, best.Other.HorseID != 0
}

// Neighbors は指定した長方形（境界を含む）内の他馬を馬番順で返す。
// 妨害判定の探索範囲は呼び手の指定。配置用の最低間隔とは独立。
func (f LaneField) Neighbors(id int, lengths float64, lanes int) []LaneRelation {
	h, ok := f.Horse(id)
	if !ok {
		return nil
	}
	var result []LaneRelation
	for _, other := range f.horses[:f.model.size] {
		gap := h.RelativeTo(other)
		if other.HorseID != id && math.Abs(gap.PositionGap) <= lengths && absLane(gap.LaneGap) <= lanes {
			result = append(result, gap)
		}
	}
	return result
}

// Density は同じ範囲の自馬を除く頭数（0..N-1）。
func (f LaneField) Density(id int, lengths float64, lanes int) int {
	return len(f.Neighbors(id, lengths, lanes))
}

// Occupied は指定位置での配置不可判定。境界外は空きとしない。exceptID=0 は全馬を対象にする。
// フェーズ時点の関係だけを扱い、そこに至る経路の安全性を保証しない。
func (f LaneField) Occupied(lane int, position float64, exceptID int) bool {
	if lane < 1 || lane > f.model.size || !finite(position) {
		return true
	}
	for _, other := range f.horses[:f.model.size] {
		if other.HorseID != exceptID && other.Lane == lane && math.Abs(position-other.Position) < f.model.config.MinGap {
			return true
		}
	}
	return false
}

func (f LaneField) Adjacent(id int) (innerFree, outerFree bool) {
	h, ok := f.Horse(id)
	if !ok {
		return false, false
	}
	return !f.Occupied(h.Lane-1, h.Position, id), !f.Occupied(h.Lane+1, h.Position, id)
}

func absLane(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
