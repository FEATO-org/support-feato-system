package racing

import (
	"cmp"
	"fmt"
	"math"
	"slices"
)

// #76の競走規則は test バイナリ内にだけ置く。エンジン1・設定2や
// R1の版を再解釈せず、公開・オッズ・確定処理には新しい入口を作らない。
const r3Engine = "p023-route-r3/1"

type r3Config struct {
	lanes             LaneConfig
	horizon           float64
	weights           [3]float64
	penalty, skill    float64
	entryFade, staged bool
}

func r3Candidate(id string) (r3Config, error) {
	c := r3Config{lanes: LaneR1(), horizon: 2.5, weights: [3]float64{35, 40, 25}, penalty: 1, skill: 1}
	switch id {
	case "R3-A":
	case "R3-B":
		c.horizon = 1.5 // 最低前後間隔ではなく妨害距離だけ変える。
	case "R3-C":
		c.weights = [3]float64{45, 45, 10}
	case "R3-D":
		c.penalty = .65
	case "R3-E":
		c.skill = 0
	case "R3-F":
		c.entryFade = true
	case "R3-G":
		c.lanes.MinGap = .8 // 配置間隔だけ変える。妨害距離はAと同じ。
	case "R3-H", "R3-I", "R3-J":
		c.horizon, c.weights, c.penalty = 2.0, [3]float64{45, 45, 10}, .8
		c.staged = id == "R3-I"
		if id == "R3-J" {
			c.horizon = 1.5
		}
	default:
		return r3Config{}, fmt.Errorf("unrecognized R3 profile %q", id)
	}
	return c, nil
}

// 既存用途1..19、#159 (15900..15919)、#108の実験とは独立した系列。
const (
	r3RouteDraw = 76030 + iota
	r3FallbackDraw
	r3OutsideDraw
	r3SplitDraw
	r3SplitLossDraw
	r3HoldDraw
)

const (
	r3Wide  = 1.75 // 「狭い」進路の上端。重複の最小間隔とは別。
	r3Outer = "move_out"
	r3Split = "split_pack"
	r3Held  = "held_up"
	r3Clear = "clear_inside" // 広い内側は通常進路。実況・追加消耗は発生しない。
)

type r3Forecast struct {
	score, left, speed, power, wisdom float64
	timing                            int
	timingEvent                       string
}

type r3Path struct {
	lane              int
	kind              string
	extra, loss, wait float64
}

type r3Decision struct {
	frontID, lane, target, density              int
	attempted, outcome                          string
	boxed, fader, caught, conflict, frontExited bool
	gap, closing, extra, loss                   float64
	brake, wait                                 float64
	paths                                       [3]r3Path // 通常の内側・抽選した進路・代替。最後は現状維持。
	count                                       int
}

// 入口の横移動は共通占有判定から逸脱しない。直線をいったん等速と
// 見なした両端の前後差から、途中で安全域を横切らないかを判定する。
// 他馬の消耗・選択後の座標や空く予定の入口は経路探索には使わない。
func r3Corridor(field LaneField, fore [8]r3Forecast, h LaneHorse, lane int, scale float64) (bool, bool) {
	if field.Occupied(lane, h.Position, h.HorseID) {
		return false, false
	}
	gap := field.model.config.MinGap
	clearance := math.Inf(1)
	for _, other := range field.Neighbors(h.HorseID, math.Inf(1), absLane(lane-h.Lane)) {
		if other.Other.Lane != lane {
			continue
		}
		start := other.PositionGap
		end := start + (fore[other.Other.Number-1].score-fore[h.Number-1].score)*scale
		if math.Min(start, end) < gap && math.Max(start, end) > -gap {
			return false, false
		}
		clearance = math.Min(clearance, math.Min(math.Abs(start), math.Abs(end)))
	}
	return true, clearance < r3Wide
}

func r3Plan(seed int64, c r3Config, field LaneField, h LaneHorse, fore [8]r3Forecast, mean, scale float64) r3Decision {
	a := r3Decision{lane: h.Lane, target: h.Lane}
	front, found := field.Nearest(h.HorseID, true)
	if !found || front.PositionGap > c.horizon {
		return a
	}
	self, lead := fore[h.Number-1], fore[front.Other.Number-1]
	closing := (self.score - lead.score) * scale
	if closing <= front.PositionGap {
		return a // 位置・低体力だけで妨害にしない。
	}
	a.frontID, a.gap, a.closing = front.Other.HorseID, front.PositionGap, closing
	a.density = field.Density(h.HorseID, c.horizon, 1)
	energy, fadeLine := lead.left, engineFadeStamina
	if c.entryFade {
		energy, fadeLine = front.Other.Stamina, 35
	}
	a.fader = energy < fadeLine && lead.score < mean
	skill := func(value float64) float64 { return c.skill * clamp((value-50)/50, -1, 1) }
	splitCost := 1 + draw(seed, h.HorseID, r3SplitDraw)
	splitLoss := 2 * draw(seed, h.HorseID, r3SplitLossDraw) * c.penalty
	var outside, split r3Path
	innerFree, outerFree := field.Adjacent(h.HorseID)
	if innerFree {
		open, narrow := r3Corridor(field, fore, h, h.Lane-1, scale)
		if open && !narrow {
			a.paths[0], a.count = r3Path{lane: h.Lane - 1, kind: r3Clear}, 1
		} else if open && narrow {
			split = r3Path{lane: h.Lane - 1, kind: r3Split, extra: splitCost, loss: splitLoss}
		}
	}
	if outerFree {
		for step := 1; step <= 3; step++ {
			lane := h.Lane + step
			// 外側の候補に到達するには途中全レーンの入口が空く必要。
			if field.Occupied(lane, h.Position, h.HorseID) {
				break
			}
			cost := float64(step) * (2 + draw(seed, h.HorseID, r3OutsideDraw))
			loss := (float64(2*step) - skill(self.speed)) * c.penalty
			if step == 3 {
				loss = (6.5 - 1.5*skill(self.speed)) * c.penalty
			}
			// 広さ・確保率にスピードによる距離損回収を逆流させない。
			open, narrow := r3Corridor(field, fore, h, lane, scale)
			if open && !narrow {
				outside = r3Path{lane: lane, kind: r3Outer, extra: cost, loss: loss}
				break // 必要以上に外へは回さない。
			}
			if step == 1 && split.lane == 0 && open && narrow {
				split = r3Path{lane: lane, kind: r3Split, extra: splitCost, loss: splitLoss}
			}
		}
	}
	if c.staged && a.count == 0 && outside.lane == 0 && split.lane == 0 {
		// R1が予約できる入口のみ。前に付いていった後、一列だけ
		// 確実に抜ける場合を加える。初めから開いている進路を優先。
		if open, narrow, wait := r3Delayed(c, field, fore, h, front, h.Lane+1, scale); open {
			if narrow {
				split = r3Path{lane: h.Lane + 1, kind: r3Split, extra: splitCost, loss: splitLoss, wait: wait}
			} else {
				outside = r3Path{lane: h.Lane + 1, kind: r3Outer, extra: 2 + draw(seed, h.HorseID, r3OutsideDraw),
					loss: (2 - skill(self.speed)) * c.penalty, wait: wait}
			}
		}
		if split.lane == 0 {
			if open, narrow, wait := r3Delayed(c, field, fore, h, front, h.Lane-1, scale); open && narrow {
				split = r3Path{lane: h.Lane - 1, kind: r3Split, extra: splitCost, loss: splitLoss, wait: wait}
			}
		}
	}
	a.boxed = h.Lane == 1 && a.density >= 2 && outside.lane != h.Lane+1
	weights := [3]float64{0, 0, c.weights[2] * (1 + .1*float64(max(0, a.density-1)))}
	if outside.lane > 0 && self.left >= outside.extra {
		steps := outside.lane - h.Lane
		weights[0] = c.weights[0] * (1 + .35*skill(self.wisdom)) * (.5 + clamp(self.left/70, 0, 1)) / (1 + .25*float64(steps-1))
	}
	if split.lane > 0 && self.left >= split.extra {
		weights[1] = c.weights[1] * (1 + .4*skill(self.power) + .4*skill(self.wisdom))
	}
	add := func(purpose int) bool {
		d := draw(seed, h.HorseID, purpose) * (weights[0] + weights[1] + weights[2])
		for i, p := range [2]r3Path{outside, split} {
			if d < weights[i] {
				a.paths[a.count] = p
				a.count++
				weights[i] = 0
				return true
			}
			d -= weights[i]
		}
		return false
	}
	if add(r3RouteDraw) {
		add(r3FallbackDraw) // 代案も事前決定し、競合の結果を見て抽選し直さない。
	}
	if a.count > 0 {
		a.attempted = a.paths[0].kind
	}
	return a
}

// R3-Iの二時点確認。入口の占有を将来の移動を理由に解除しない。
// 予測上まだ別の前方馬に詰まらない馬を基準に、追い付いて待機した
// 分だけ減速する。横移動後の全区間（距離損の上下端も含む）に隙間が
// あることを先に確認し、同じ一括裁定に希望を渡す。
func r3Delayed(c r3Config, field LaneField, fore [8]r3Forecast, h LaneHorse, front LaneRelation, lane int, scale float64) (bool, bool, float64) {
	if field.Occupied(lane, h.Position, h.HorseID) {
		return false, false, 0
	}
	const t = .45
	gap := field.model.config.MinGap
	self, lead := fore[h.Number-1], fore[front.Other.Number-1]
	if next, ok := field.Nearest(front.Other.HorseID, true); ok && next.PositionGap <= c.horizon &&
		(lead.score-fore[next.Other.Number-1].score)*scale > next.PositionGap {
		return false, false, 0
	}
	wait := (self.score-lead.score)*t - (front.PositionGap-gap)/scale
	if wait <= 0 {
		return false, false, 0
	}
	clearance := math.Inf(1)
	for _, rel := range field.Neighbors(h.HorseID, math.Inf(1), 1) {
		if rel.Other.Lane != lane {
			continue
		}
		change := (fore[rel.Other.Number-1].score - self.score) * scale
		from := rel.PositionGap + change*t + wait*scale
		to := rel.PositionGap + change + wait*scale
		// 追加距離損の実現値で可否を変えない。最小・最大を両方検査。
		a, b := math.Min(from, to), math.Max(from, to+3*c.penalty*scale)
		if a < gap && b > -gap {
			return false, false, 0
		}
		clearance = math.Min(clearance, math.Min(math.Abs(a), math.Abs(b)))
	}
	return true, clearance < r3Wide, wait
}

func r3HoldLoss(seed int64, c r3Config, id int, caught bool) float64 {
	if caught {
		return (8 + 10*draw(seed, id, r3HoldDraw)) * c.penalty
	}
	return (5 + 7*draw(seed, id, r3HoldDraw)) * c.penalty
}

// #159 に全競合を一括委譲。そこへ安全と判定した候補だけを渡す。
// 加速上限は確定した同路の前方馬から後方へ一度伝えるだけで、妨害原因・
// 抽選・体力消費・レーンは再評価しない。累積加算ではなく減点の最大値。
func r3Resolve(seed int64, c r3Config, model LaneModel, middle LaneField, fore [8]r3Forecast, actions *[8]r3Decision, scale float64) (LaneField, error) {
	requests := make([]LaneRequest, 0, model.size)
	for _, h := range middle.Horses() {
		a := &actions[h.Number-1]
		if a.count == 0 {
			continue
		}
		req := LaneRequest{HorseID: h.HorseID}
		for _, p := range a.paths[:a.count] {
			req.Candidates = append(req.Candidates, p.lane)
		}
		requests = append(requests, req)
	}
	paths, err := model.ResolvePaths(middle, requests)
	if err != nil {
		return LaneField{}, err
	}
	order := paths.Horses()
	slices.SortFunc(order, func(a, b LaneHorse) int {
		return cmp.Or(cmp.Compare(b.Position, a.Position), cmp.Compare(a.HorseID, b.HorseID))
	})
	for _, h := range order {
		a, f := &actions[h.Number-1], fore[h.Number-1]
		a.target = h.Lane
		if a.frontID == 0 {
			continue
		}
		a.conflict = a.count > 0 && h.Lane != a.paths[0].lane
		for _, p := range a.paths[:a.count] {
			if p.lane == h.Lane {
				a.outcome, a.extra, a.loss, a.wait = p.kind, p.extra, p.loss+p.wait, p.wait
				break
			}
		}
		if a.outcome == "" {
			a.outcome = r3Held
			foremost, _ := paths.Horse(a.frontID)
			a.frontExited = foremost.Lane != h.Lane
			a.caught = a.fader && !a.frontExited
			a.loss = r3HoldLoss(seed, c, h.HorseID, a.caught)
		}
		// 別々の入口を予約した場合でも、同一列へ追い付いた馬は
		// 前の馬を貫通しない。移動で元の前方馬が列を離れたら拘束しない。
		for _, front := range paths.Neighbors(h.HorseID, math.Inf(1), 0) {
			if front.PositionGap <= 0 {
				continue
			}
			j := front.Other.Number - 1
			upper := fore[j].score - actions[j].loss + (front.PositionGap-model.config.MinGap)/scale
			a.brake = math.Max(a.brake, f.score-a.loss-upper)
		}
		a.loss += a.brake
	}
	return paths, nil
}

// R4からも呼べる試験専用の直線一段。middle は実中盤終了、返却値は
// 直線終了時点。後続判定は既存の finishPhase と LaneModel.Advance。
func runR3Straight(in EngineInput, out *EngineResult, runners []*engineRunner, model LaneModel, middle LaneField, c r3Config) (LaneField, [8]r3Decision, error) {
	var actions [8]r3Decision
	if middle.Phase() != "middle" || middle.model != model || model.config != c.lanes ||
		model.seed != in.Seed || model.raceID != in.RaceID || model.engineConfig != in.ConfigVersion ||
		len(runners) != model.size || model.size == 0 {
		return LaneField{}, actions, fmt.Errorf("R3 requires matching middle field and runners")
	}
	runners = slices.Clone(runners)
	slices.SortFunc(runners, func(a, b *engineRunner) int { return cmp.Compare(a.entry.Horse.ID, b.entry.Horse.ID) })
	lead := math.Inf(-1)
	for i, r := range runners {
		h, ok := middle.Horse(r.entry.Horse.ID)
		if !ok || h.Number != r.entry.Number || r.position != h.Position || r.stamina != h.Stamina || r.style != h.Style ||
			i > 0 && r.entry.Horse.ID == runners[i-1].entry.Horse.ID {
			return LaneField{}, actions, fmt.Errorf("R3 stale runner %d", r.entry.Horse.ID)
		}
		lead = math.Max(lead, r.position)
	}
	var fore [8]r3Forecast
	mean := 0.0
	for _, r := range runners {
		copy := *r
		timing, cost := straightForecast(in, out.Pace, lead, &copy)
		spend(&copy, cost)
		fore[r.entry.Number-1] = r3Forecast{copy.evaluation, copy.stamina, r.a[0], r.a[2], r.a[4], copy.timing, timing}
		mean += copy.evaluation
	}
	mean /= float64(len(runners))
	multiplier := float64(in.Course.Straight) / 400
	scale := multiplier / 5
	for _, h := range middle.Horses() {
		actions[h.Number-1] = r3Plan(in.Seed, c, middle, h, fore, mean, scale)
	}
	paths, err := r3Resolve(in.Seed, c, model, middle, fore, &actions, scale)
	if err != nil {
		return LaneField{}, actions, err
	}
	for _, r := range runners {
		f, a := fore[r.entry.Number-1], actions[r.entry.Number-1]
		r.timing, r.evaluation, r.stamina = f.timing, f.score-a.loss, f.left
		spend(r, a.extra)
		event(out, "straight", f.timingEvent, r, 0)
		if a.obstructed() {
			kind := "route_obstructed"
			if a.boxed {
				kind = "boxed_inside"
			}
			event(out, "straight", kind, r, 0)
			kind = a.outcome
			if a.caught {
				kind = "caught_fader"
			}
			event(out, "straight", kind, r, a.loss)
		}
		if r.stamina < engineFadeStamina {
			event(out, "straight", "fade", r, r.stamina)
		}
	}
	updatePositions(runners, 5, multiplier)
	snapshot(out, "straight", runners)
	straight, err := model.Advance(paths, out.Phases[len(out.Phases)-1], out.Events)
	return straight, actions, err
}

func (a r3Decision) obstructed() bool {
	return a.outcome == r3Outer || a.outcome == r3Split || a.outcome == r3Held
}

type r3Trace struct {
	fields    [5]LaneField
	decisions [8]r3Decision
}

// 保存するのは固定版の入力と結果。試験だけで元版の値コピーを使い、
// R3と旧版を同じ RunRace の入口に載せない。
func replayR3(in EngineInput) (EngineResult, r3Trace, error) {
	var tr r3Trace
	if in.EngineVersion != r3Engine {
		return EngineResult{}, tr, fmt.Errorf("not an R3 snapshot")
	}
	c, err := r3Candidate(in.ConfigVersion)
	if err != nil {
		return EngineResult{}, tr, err
	}
	base := in
	base.EngineVersion, base.ConfigVersion = EngineVersion, EngineConfigVersion2
	model, err := NewLaneModel(base, c.lanes)
	if err != nil {
		return EngineResult{}, tr, err
	}
	var runners []*engineRunner
	for _, e := range base.Entries {
		runners = append(runners, makeRunner(base, e))
	}
	slices.SortFunc(runners, func(a, b *engineRunner) int { return cmp.Compare(a.entry.Horse.ID, b.entry.Horse.ID) })
	out := EngineResult{RaceID: in.RaceID, EngineVersion: in.EngineVersion, ConfigVersion: in.ConfigVersion}
	startPhase(base, &out, runners)
	earlyPhase(base, &out, runners)
	middlePhase(base, &out, runners)
	var prev LaneField
	for i, phase := range out.Phases {
		prev, err = model.Advance(prev, phase, out.Events)
		if err != nil {
			return EngineResult{}, tr, err
		}
		tr.fields[i] = prev
	}
	tr.fields[3], tr.decisions, err = runR3Straight(base, &out, runners, model, prev, c)
	if err != nil {
		return EngineResult{}, tr, err
	}
	finishPhase(base, &out, runners)
	tr.fields[4], err = model.Advance(tr.fields[3], out.Phases[4], out.Events)
	return out, tr, err
}
