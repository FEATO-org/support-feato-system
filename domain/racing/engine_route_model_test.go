package racing

import (
	"cmp"
	"fmt"
	"math"
	"slices"
)

// 進路は新しい競走規則。設定版2の再解釈にせず、実験のエンジン版と
// 設定版を対で保存する。実サービス・通常の RunRace からは到達しない。
const routeEngine = "straight-route-v1"

type routeConfig struct {
	lanes           int
	horizon         float64
	weights         [3]float64
	penalty, skill  float64
	entryFade, late bool
}

func routeConfigFor(version string) (routeConfig, error) {
	c := routeConfig{lanes: 4, horizon: 2.5, weights: [3]float64{35, 40, 25}, penalty: 1, skill: 1}
	switch version {
	case "2-S1": // 進路のみ
	case "2-S2":
		c.horizon = 1.75
	case "2-S3":
		c.weights = [3]float64{45, 45, 10}
	case "2-S4":
		c.penalty = .7
	case "2-S5":
		c.skill = 0
	case "2-S6":
		c.entryFade = true
	case "2-S7":
		c.lanes = 5
	case "2-S8":
		c.late = true
	default:
		return routeConfig{}, fmt.Errorf("unknown straight route profile %q", version)
	}
	return c, nil
}

// すべて個体・用途別。発走、仕掛け、ゴール前の既存系列は消費しない。
const (
	routeOffset = 7600 + iota
	routeChoice
	routePriority
	routeOutsideCost
	routeSplitCost
	routeLoss
)

const (
	routeBody  = 1.0 // 馬身。同一進路の中心間隔
	routeWide  = 1.75
	routeOut   = "move_out"
	routeSplit = "split_pack"
	routeHeld  = "held_up"
)

type routeHorse struct {
	id, style, lane, timing        int
	timingEvent                    string
	early, at, energy, left, score float64
	speed, power, wisdom           float64
}

type routeAction struct {
	front, target                int
	arrival                      float64
	outcome                      string
	fading, conflict, boxed      bool
	extra, loss, brake, released float64
	releaseLane                  int
}

func (a routeAction) moved() bool {
	return a.outcome == routeOut || a.outcome == routeSplit
}

type routeTrace struct {
	pack    []routeHorse
	actions []routeAction
}

// 馬番や入力順ではなく、序盤の実脚質集団内の縦順位を起点にする。
// 中盤に進出してきた後方馬は一つ外を希望。前方から近い空き列を割当てる。
// 1馬身内に5頭以上が集中しても重ねず、余った馬だけ臨時の列を使う。
// 臨時列は追越しのために選択できる進路には数えない。
func placeRouteLanes(seed int64, lanes int, pack []routeHorse) {
	slices.SortFunc(pack, func(a, b routeHorse) int {
		return cmp.Or(cmp.Compare(b.at, a.at), cmp.Compare(a.id, b.id))
	})
	for i, h := range pack {
		rank := 0
		for _, p := range pack {
			if p.style == h.style && (p.early > h.early || p.early == h.early && p.id < h.id) {
				rank++
			}
		}
		preferred := (rank + int(2*draw(seed, h.id, routeOffset))) % 3
		if h.style >= 2 && h.at-h.early > .5 {
			preferred++
		}
		occupied := [8]bool{}
		for _, p := range pack[:i] {
			if p.at-h.at < routeBody {
				occupied[p.lane] = true
			}
		}
		best := math.Inf(1)
		for lane, used := range occupied {
			if used {
				continue
			}
			distance := math.Abs(float64(lane - preferred))
			if lane >= lanes {
				distance += 8
			}
			if distance < best {
				best, pack[i].lane = distance, lane
			}
		}
	}
}

// 入口から前方馬まで縦に抜けられる実在の空間か。
// 片端の余裕が小さいときだけ「馬群を割る」候補にする。
func routeCorridor(pack []routeHorse, lane int, start, end float64) (open, narrow bool) {
	clearance := math.Inf(1)
	for _, p := range pack {
		if p.lane == lane {
			clearance = math.Min(clearance, math.Max(start-p.at, p.at-end))
		}
	}
	return clearance >= routeBody, clearance < routeWide
}

// ほかの馬の選択や補正後評価を参照しない。前方馬がいても、自然な
// 伸びで追い越せない場合や、内に十分な空きがある場合は通常判定。
func planRoute(seed int64, scale, mean float64, c routeConfig, pack []routeHorse, index int) routeAction {
	h := pack[index]
	a := routeAction{front: -1, target: h.lane}
	density := 0
	for i, p := range pack {
		if i != index && math.Abs(p.at-h.at) <= c.horizon && p.lane >= h.lane-1 && p.lane <= h.lane+1 {
			density++
		}
		if p.lane == h.lane && p.at > h.at && (a.front < 0 || p.at < pack[a.front].at) {
			a.front = i
		}
	}
	if a.front < 0 {
		return a
	}
	front := pack[a.front]
	gap, closing := front.at-h.at, (h.score-front.score)*scale
	if gap > c.horizon || closing <= gap {
		return a
	}
	outside, split := -1, -1
	if h.lane > 0 && h.lane <= c.lanes {
		open, narrow := routeCorridor(pack, h.lane-1, h.at, front.at)
		if open && !narrow {
			return a
		}
		if open {
			split = h.lane - 1
		}
	}
	for lane := h.lane + 1; lane < c.lanes && lane <= h.lane+3; lane++ {
		// 手前が並走馬で塞がっていたら、その先へ飛び越せない。
		if open, _ := routeCorridor(pack, lane, h.at, h.at); !open {
			break
		}
		open, narrow := routeCorridor(pack, lane, h.at, front.at)
		if !open {
			continue
		}
		if !narrow {
			outside = lane
			break
		}
		if lane == h.lane+1 && split < 0 {
			split = lane
		}
	}
	a.boxed = h.lane == 0 && outside != 1
	a.arrival = gap / closing
	energy := front.left
	if c.entryFade {
		energy = front.energy
	}
	a.fading = energy < engineFadeStamina && front.score < mean
	// 進路確保は賢さ・余力／パワーと賢さ。消費を賄えない進路は重みゼロ。
	skill := func(v float64) float64 { return c.skill * clamp((v-50)/50, -1, 1) }
	wOut, wSplit, wFail := 0.0, 0.0, c.weights[2]*(1+.1*float64(density-1))
	steps := float64(outside - h.lane)
	outCost := steps * (2 + draw(seed, h.id, routeOutsideCost))
	splitCost := 1 + draw(seed, h.id, routeSplitCost)
	if outside >= 0 && h.left >= outCost {
		wOut = c.weights[0] * (1 + .35*skill(h.wisdom)) * (.5 + clamp(h.left/70, 0, 1)) / (1 + .25*(steps-1))
	}
	if split >= 0 && h.left >= splitCost {
		wSplit = c.weights[1] * (1 + .4*skill(h.power) + .4*skill(h.wisdom))
	}
	choice := draw(seed, h.id, routeChoice) * (wOut + wSplit + wFail)
	switch {
	case choice < wOut:
		a.target, a.outcome, a.extra = outside, routeOut, outCost
	case choice < wOut+wSplit:
		a.target, a.outcome, a.extra = split, routeSplit, splitCost
	default:
		a.outcome = routeHeld
	}
	return a
}

// 同じ進路や横切る進路の重複区間は、追い付く時点が早い馬、専用乱数、
// 馬IDの順で一度だけ予約する。敗者を再抽選せず、移動消耗も課さない。
func reserveRoutes(seed int64, pack []routeHorse, actions []routeAction) {
	var moves []int
	for i, a := range actions {
		if a.moved() {
			moves = append(moves, i)
		}
	}
	slices.SortFunc(moves, func(i, j int) int {
		return cmp.Or(cmp.Compare(actions[i].arrival, actions[j].arrival),
			cmp.Compare(randomBits(seed, pack[i].id, routePriority), randomBits(seed, pack[j].id, routePriority)),
			cmp.Compare(pack[i].id, pack[j].id))
	})
	for k, i := range moves {
		a, h := &actions[i], pack[i]
		for _, j := range moves[:k] {
			b, p := actions[j], pack[j]
			if !b.moved() || min(h.lane, a.target) > max(p.lane, b.target) || min(p.lane, b.target) > max(h.lane, a.target) {
				continue
			}
			if h.at-pack[b.front].at < routeBody && p.at-pack[a.front].at < routeBody {
				a.target, a.outcome, a.extra, a.conflict = h.lane, routeHeld, 0, true
				break
			}
		}
	}
}

// 進路確保後に速度で外へのロスを回収する。根性は既存のゴール前疲労式
// にだけ任せる。不成立時は前方馬を貫通しないための制動との「最大値」。
// 入口の前後関係は有向非巡回で、前から一回だけ。原因や抽選を連鎖させない。
func priceRoutes(seed int64, scale float64, c routeConfig, pack []routeHorse, actions []routeAction) {
	for i, h := range pack {
		a := &actions[i]
		d := draw(seed, h.id, routeLoss)
		switch a.outcome {
		case routeOut:
			steps := a.target - h.lane
			speed := c.skill * clamp((h.speed-50)/50, -1, 1)
			a.loss = (float64(steps)*2 - speed) * c.penalty
			if steps == 3 {
				a.loss = (6.5 - 1.5*speed) * c.penalty
			}
		case routeSplit:
			a.loss = 2 * d * c.penalty
		case routeHeld:
			a.loss = (5 + 7*d) * c.penalty
			if a.fading {
				a.loss = (8 + 10*d) * c.penalty
			}
			front := pack[a.front]
			maxScore := front.score - actions[a.front].loss + (front.at-h.at-routeBody)/scale
			a.brake = math.Max(0, h.score-a.loss-maxScore)
			a.loss += a.brake
		}
	}
}

// S8のみ。直線入口で動けなかった馬も、前に追い付いた後、隣の一列が
// 明らかに空けば待ってから通常の伸びに戻せる。閉鎖中は前を抜けない。
// 隣の馬との前後関係が再開時と直線末で同じ、かつ両端で1.75馬身以上
// 離れていれば等速区間の途中も交差しない。別の待機馬の進路は借りない。
func releaseRoutes(scale float64, lanes int, pack []routeHorse, actions []routeAction) {
	var reserved [8]bool
	clear := func(lane int, t, start, end float64) bool {
		if lane < 0 || lane >= lanes || reserved[lane] {
			return false
		}
		for j, p := range pack {
			b := actions[j]
			if p.lane != lane && b.target != lane {
				continue
			}
			if b.outcome == routeHeld {
				return false
			}
			v := (p.score - b.loss) * scale
			from, to := p.at+v*t-start, p.at+v-end
			if math.Min(from, to) < routeWide && math.Max(from, to) > -routeWide {
				return false
			}
		}
		return true
	}
	for i, h := range pack {
		a := &actions[i]
		if a.outcome != routeHeld {
			continue
		}
		front := pack[a.front]
		relative := h.score - (front.score - actions[a.front].loss)
		margin := (front.at - h.at - routeBody) / scale
		fixed := a.loss - a.brake
		a.loss = math.Max(fixed, relative-margin)
		a.brake = a.loss - fixed
		if a.brake <= 0 || h.left < 1 {
			continue
		}
		for _, t := range []float64{.25, .5, .75} {
			wait := relative*t - margin
			if wait <= 0 {
				continue
			}
			loss := math.Max(fixed, wait)
			start := h.at + (h.score*t-wait)*scale
			end := h.at + (h.score-loss)*scale
			for _, lane := range []int{h.lane - 1, h.lane + 1} {
				if !clear(lane, t, start, end) {
					continue
				}
				reserved[lane] = true
				a.released, a.releaseLane = t, lane
				a.loss, a.brake, a.extra = loss, loss-fixed, 1
				break
			}
			if a.released > 0 {
				break
			}
		}
	}
}

func (tr *routeTrace) straight(in EngineInput, out *EngineResult, runners []*engineRunner, c routeConfig) {
	lead := math.Inf(-1)
	for _, r := range runners {
		lead = math.Max(lead, r.position)
	}
	pack := make([]routeHorse, len(runners))
	mean := 0.0
	for i, r := range runners {
		copyRunner := *r
		timing, cost := straightForecast(in, out.Pace, lead, &copyRunner)
		spend(&copyRunner, cost)
		pack[i] = routeHorse{id: r.entry.Horse.ID, style: r.style, early: out.Phases[1].Horses[i].Position,
			at: r.position, energy: r.stamina, left: copyRunner.stamina, score: copyRunner.evaluation,
			timing: copyRunner.timing, timingEvent: timing, speed: r.a[0], power: r.a[2], wisdom: r.a[4]}
		mean += copyRunner.evaluation
	}
	mean /= float64(len(pack))
	multiplier := float64(in.Course.Straight) / 400
	placeRouteLanes(in.Seed, c.lanes, pack)
	actions := make([]routeAction, len(pack))
	for i := range pack {
		actions[i] = planRoute(in.Seed, multiplier/5, mean, c, pack, i)
	}
	reserveRoutes(in.Seed, pack, actions)
	priceRoutes(in.Seed, multiplier/5, c, pack, actions)
	if c.late {
		releaseRoutes(multiplier/5, c.lanes, pack, actions)
	}
	tr.pack, tr.actions = pack, actions
	// ここで初めて全馬に反映し、従来の公開順（馬ID順）で実イベントを保存。
	for _, r := range runners {
		h, a := tr.byID(r.entry.Horse.ID)
		r.timing, r.evaluation, r.stamina = h.timing, h.score-a.loss, h.left
		spend(r, a.extra)
		event(out, "straight", h.timingEvent, r, 0)
		if a.outcome != "" {
			if a.boxed {
				event(out, "straight", "boxed_inside", r, 0)
			} else {
				event(out, "straight", "route_obstructed", r, 0)
			}
			kind := a.outcome
			if kind == routeHeld && a.fading {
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
}

func (tr routeTrace) byID(id int) (routeHorse, routeAction) {
	for i, h := range tr.pack {
		if h.id == id {
			return h, tr.actions[i]
		}
	}
	panic("horse missing from route snapshot")
}

// 凍結した比較入力の版からのみ候補を決める。正式版の検証・計算には
// ローカルコピーの元版を使い、G3 等の序盤補正とは併用しない。
func replayRoute(in EngineInput) (EngineResult, routeTrace, error) {
	var tr routeTrace
	if in.EngineVersion != routeEngine {
		return EngineResult{}, tr, fmt.Errorf("not a straight route snapshot")
	}
	c, err := routeConfigFor(in.ConfigVersion)
	if err != nil {
		return EngineResult{}, tr, err
	}
	base := in
	base.EngineVersion, base.ConfigVersion = EngineVersion, EngineConfigVersion2
	out, err := runRacePhases(base, nil, func(v EngineInput, o *EngineResult, r []*engineRunner) { tr.straight(v, o, r, c) })
	if err == nil {
		out.EngineVersion, out.ConfigVersion = in.EngineVersion, in.ConfigVersion
	}
	return out, tr, err
}
