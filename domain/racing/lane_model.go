package racing

import (
	"cmp"
	"fmt"
	"slices"
)

// 既存用途 1..19 は共有しない。馬IDごとのキーは候補数や配列走査順に依存しない。
// 横位置の同点裁定は start..finish 順に15900..15904、直線入口の進路競合は別枠。
const (
	laneTiePurpose    = 15900
	lanePathPurpose   = 15905
	laneInwardPurpose = 15906
	laneEarlyPurpose  = 15910 // + レーン番号
)

var lanePhases = [...]string{"start", "early", "middle", "straight", "finish"}

// LaneResult は検証専用の別投影。本番の EngineInput / EngineResult と公開・保存形式に項目を足さない。
type LaneResult struct {
	Result EngineResult
	Config LaneConfig
	Fields [5]LaneField
}

// RunRaceWithLanes は R1 のみ。既存判定を確定してから各時点の横位置を復元し、判定への逆流を構造的に防ぐ。
func RunRaceWithLanes(in EngineInput, config LaneConfig) (LaneResult, error) {
	model, err := NewLaneModel(in, config)
	if err != nil {
		return LaneResult{}, err
	}
	out, err := RunRace(in)
	if err != nil {
		return LaneResult{}, err
	}
	result := LaneResult{Result: out, Config: config}
	if len(out.Phases) != len(result.Fields) {
		return LaneResult{}, fmt.Errorf("incomplete engine phases")
	}
	var previous LaneField
	for i, phase := range out.Phases {
		previous, err = model.Advance(previous, phase, out.Events)
		if err != nil {
			return LaneResult{}, err
		}
		result.Fields[i] = previous
	}
	return result, nil
}

// project は全馬の更新済み前後位置と、前区間の横位置を組み合わせた仮配置。
// この時点では重複があり得る。前区間そのものや候補確定途中の状態とは分ける。
func (m LaneModel) project(previous LaneField, current EnginePhase) (LaneField, error) {
	if m.size == 0 || len(current.Horses) != m.size {
		return LaneField{}, fmt.Errorf("invalid lane field size")
	}
	f := LaneField{model: m, phase: current.Name}
	for _, h := range current.Horses {
		i := slices.Index(m.ids[:m.size], h.HorseID)
		if i < 0 || f.horses[i].HorseID != 0 || !finite(h.Position) || !finite(h.Stamina) || h.Stamina < 0 || h.Style < 0 || h.Style > 3 {
			return LaneField{}, fmt.Errorf("invalid lane state for horse %d", h.HorseID)
		}
		f.horses[i] = LaneHorse{EngineHorseState: h, Number: i + 1, Lane: previous.horses[i].Lane}
	}
	return f, nil
}

// WithStamina は配置確定後に別の判定で消費した場合の再投影。消費量や評価はこの基盤で決めない。
// 横位置を再抽選せず、全馬の同一時点の体力だけを値コピーへ反映する。
func (f LaneField) WithStamina(current EnginePhase) (LaneField, error) {
	next, err := f.model.project(f, current)
	if err != nil || current.Name != f.phase {
		return LaneField{}, fmt.Errorf("invalid stamina snapshot")
	}
	for i := range f.model.size {
		newState, old := next.horses[i], &f.horses[i]
		if newState.Position != old.Position || newState.Style != old.Style || newState.Stamina > old.Stamina {
			return LaneField{}, fmt.Errorf("unexpected change to horse %d", old.HorseID)
		}
		old.Stamina = newState.Stamina
	}
	return f, nil
}

// Advance は1区間ずつ進める共通入口。スタートにのみゼロ値の previous を渡す。
// 同じ区間の全馬の希望を作ってから、確定済みの先行馬との競合を一括裁定する。
func (m LaneModel) Advance(previous LaneField, current EnginePhase, events []EngineEvent) (LaneField, error) {
	phase := slices.Index(lanePhases[:], current.Name)
	if phase < 0 || phase == 0 && previous != (LaneField{}) ||
		phase > 0 && (previous.model != m || previous.phase != lanePhases[phase-1]) {
		return LaneField{}, fmt.Errorf("invalid lane transition %q -> %q", previous.phase, current.Name)
	}
	projected, err := m.project(previous, current)
	if err != nil {
		return LaneField{}, err
	}
	var plans [8]lanePlan
	for i, h := range projected.horses[:m.size] {
		p := &plans[i]
		switch current.Name {
		case "start":
			p.add(h.Number)
		case "early":
			p.add(m.earlyTarget(h))
		case "middle":
			p.add(m.middleTarget(previous, projected, h, events))
			p.add(h.Lane) // 希望が競合すれば、まず現状維持を試す。
		default:
			p.add(h.Lane)
		}
		p.voluntary = p.count
		p.complete(m.base(), m.size)
	}
	return projected.resolve(plans, laneTiePurpose+phase)
}

// 序盤は馬番を基本域に圧縮し、目標距離・内寄せ・候補ごとの小さなゆらぎで第1希望を決定。
// 同点は内側。脚質や能力による加点はしない。
func (m LaneModel) earlyTarget(h LaneHorse) int {
	target := 1 + (h.Number-1)*m.base()/m.size
	best, bestScore := 0, 0.0
	for lane := 1; lane <= m.base(); lane++ {
		score := float64(absLane(lane-target)) + m.config.InnerBias*float64(lane-1) +
			m.config.Jitter*(draw(m.seed, h.HorseID, laneEarlyPurpose+lane)-.5)
		if best == 0 || score < bestScore {
			best, bestScore = lane, score
		}
	}
	return best
}

func (m LaneModel) middleTarget(previous, current LaneField, h LaneHorse, events []EngineEvent) int {
	old := previous.horses[h.Number-1]
	before, after := 0, 0
	closing, passed := false, false
	for i, other := range current.horses[:m.size] {
		lastGap := previous.horses[i].Position - old.Position
		gap := other.Position - h.Position
		if lastGap > 0 {
			before++
		}
		if gap > 0 {
			after++
		}
		if other.Lane == h.Lane {
			closing = closing || gap > 0 && gap <= 1.5 && gap < lastGap
			passed = passed || lastGap > 0 && gap <= 0
		}
	}
	if after > before {
		return h.Lane // 後退時の強制再配置は自主移動に数えない。
	}
	moveUp := slices.ContainsFunc(events, func(e EngineEvent) bool {
		return e.Phase == "middle" && e.Type == "move_up" && e.HorseID == h.HorseID
	})
	free := func(lane int) bool {
		return lane <= max(m.base(), h.Lane) && !current.Occupied(lane, h.Position, h.HorseID)
	}
	if closing || passed || after < before && current.Occupied(h.Lane, h.Position, h.HorseID) {
		first := -1
		if moveUp || passed || after < before {
			first = 1
		}
		for distance := 1; distance <= m.config.MoveLimit; distance++ {
			for _, step := range [2]int{first, -first} {
				if target := h.Lane + distance*step; free(target) {
					return target
				}
			}
		}
	}
	if free(h.Lane-1) && draw(m.seed, h.HorseID, laneInwardPurpose) < m.config.InwardChance {
		return h.Lane - 1
	}
	return h.Lane
}

type lanePlan struct {
	order            [8]int
	count, voluntary int
}

func (p *lanePlan) add(lane int) {
	if !slices.Contains(p.order[:p.count], lane) {
		p.order[p.count] = lane
		p.count++
	}
}

// 既存の拡張レーンも維持候補に残す。自主候補の次は第1希望に近い基本域（同距離は内）→拡張域。
func (p *lanePlan) complete(base, n int) {
	target := p.order[0]
	for _, bounds := range [2][2]int{{1, base}, {base + 1, n}} {
		for distance := 1; distance < n; distance++ {
			for _, lane := range [2]int{target - distance, target + distance} {
				if lane >= bounds[0] && lane <= bounds[1] {
					p.add(lane)
				}
			}
		}
	}
}

func lanePriority(a, b LaneHorse, left, right uint64) int {
	if c := cmp.Compare(b.Position, a.Position); c != 0 {
		return c
	}
	if c := cmp.Compare(right, left); c != 0 {
		return c
	}
	return cmp.Compare(a.HorseID, b.HorseID)
}

func (f LaneField) resolve(plans [8]lanePlan, purpose int) (LaneField, error) {
	m := f.model
	var order [8]int
	var keys [8]uint64
	for i, h := range f.horses[:m.size] {
		order[i], keys[i] = i, randomBits(m.seed, h.HorseID, purpose)
	}
	slices.SortFunc(order[:m.size], func(i, j int) int {
		return lanePriority(f.horses[i], f.horses[j], keys[i], keys[j])
	})
	resolved := LaneField{model: m, phase: f.phase}
	for _, i := range order[:m.size] {
		h, plan := f.horses[i], plans[i]
		h.Preferred, h.Lane = plan.order[0], 0
		for j, lane := range plan.order[:plan.count] {
			if !resolved.Occupied(lane, h.Position, 0) {
				h.Lane, h.Forced = lane, j >= plan.voluntary
				break
			}
		}
		if h.Lane == 0 {
			return LaneField{}, fmt.Errorf("no lane for horse %d", h.HorseID)
		}
		resolved.horses[i] = h
	}
	return resolved, nil
}

// LaneRequest は戦術側が実行可能と判定した候補の優先順。省略馬と全候補失敗馬は元の位置を維持。
type LaneRequest struct {
	HorseID    int
	Candidates []int
}

// ResolvePaths は直線入口で全馬の進路希望だけを裁定する。現時点の占有を予約し、
// 将来の移動で空くはずのレーンや、要求されていない隙間への移動は認めない。
// 戻り値を Advance の previous にすれば、直線終了時には重複だけを解消できる。
func (m LaneModel) ResolvePaths(middle LaneField, requests []LaneRequest) (LaneField, error) {
	if middle.model != m || middle.phase != "middle" {
		return LaneField{}, fmt.Errorf("expected middle lane field")
	}
	var plans [8]lanePlan
	var seen [8]bool
	for _, req := range requests {
		i := slices.Index(m.ids[:m.size], req.HorseID)
		if i < 0 || seen[i] || len(req.Candidates) > m.size {
			return LaneField{}, fmt.Errorf("invalid lane request for %d", req.HorseID)
		}
		seen[i] = true
		h := middle.horses[i]
		for _, lane := range req.Candidates {
			if lane < 1 || lane > m.size {
				return LaneField{}, fmt.Errorf("out of range path %d", lane)
			}
			if !middle.Occupied(lane, h.Position, h.HorseID) {
				plans[i].add(lane)
			}
		}
	}
	for i, h := range middle.horses[:m.size] {
		plans[i].add(h.Lane)
		plans[i].voluntary = plans[i].count
	}
	return middle.resolve(plans, lanePathPurpose)
}
