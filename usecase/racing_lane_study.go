package usecase

import (
	"context"
	"fmt"
	"io"
	"math"
	"strconv"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// LaneCandidates は未採用の R1 内で一度に一要素だけを変える。R0 は常に対にする。
func LaneCandidates() map[string]racing.LaneConfig {
	base := racing.LaneR1()
	result := map[string]racing.LaneConfig{"base": base}
	for name, change := range map[string]func(*racing.LaneConfig){
		"lanes3":    func(c *racing.LaneConfig) { c.BaseLanes = 3 },
		"lanes5":    func(c *racing.LaneConfig) { c.BaseLanes = 5 },
		"gap060":    func(c *racing.LaneConfig) { c.MinGap = .6 },
		"gap080":    func(c *racing.LaneConfig) { c.MinGap = .8 },
		"inward010": func(c *racing.LaneConfig) { c.InwardChance = .1 },
		"inward040": func(c *racing.LaneConfig) { c.InwardChance = .4 },
		"move2":     func(c *racing.LaneConfig) { c.MoveLimit = 2 },
		"bias015":   func(c *racing.LaneConfig) { c.InnerBias = .15 },
		"bias055":   func(c *racing.LaneConfig) { c.InnerBias = .55 },
		"jitter0":   func(c *racing.LaneConfig) { c.Jitter = 0 },
		"jitter140": func(c *racing.LaneConfig) { c.Jitter = 1.4 },
	} {
		c := base
		change(&c)
		result[name] = c
	}
	return result
}

type LaneSummary struct {
	Starts, Expanded, Conflicts, Forced, Moved, Movement, BeyondLimit         int
	Lanes, Steps                                                              [8]int
	ForwardPairs, WithinOne, WithinOneHalf, LocalHorses, InnerFree, OuterFree int
	GapSum, MinForwardGap                                                     float64
	Correlation                                                               *float64
	x, y, xx, yy, xy                                                          float64
}

type LaneStudy struct {
	MasterVersion, ScheduleVersion, ConditionVersion, EngineVersion, ConfigVersion, OddsVersion string
	Profile                                                                                     racing.StandardProfile
	Seeds                                                                                       []int64
	Weeks, Races                                                                                int
	Candidates                                                                                  map[string]*LaneComparison
}

type LaneComparison struct {
	Config                          racing.LaneConfig
	MatchedRaces, MatchedSelections int
	Bins                            map[string]*LaneSummary
}

func NewLaneStudy(candidate string) (*LaneStudy, error) {
	s := &LaneStudy{
		MasterVersion: racing.V9MasterVersion, ScheduleVersion: racing.SlotScheduleVersion,
		ConditionVersion: racing.ConditionVersion, EngineVersion: racing.EngineVersion, ConfigVersion: racing.EngineConfigVersion2,
		OddsVersion: racing.OddsVersion, Profile: laneProfile, Candidates: map[string]*LaneComparison{},
	}
	for name, cfg := range LaneCandidates() {
		if candidate == "all" || candidate == name {
			s.Candidates[name] = &LaneComparison{Config: cfg, Bins: map[string]*LaneSummary{}}
		}
	}
	if len(s.Candidates) == 0 {
		return nil, fmt.Errorf("unknown lane candidate %q", candidate)
	}
	return s, nil
}

// ObserveSeason は不一致があれば集計を成功扱いせず、最初の seed/週/枠/候補で中断する。
func (s *LaneStudy) ObserveSeason(ctx context.Context, seed int64, weeks int, schedules io.Reader) error {
	seedKey := "/seed" + strconv.FormatInt(seed, 10)
	err := WalkR00(ctx, seed, weeks, schedules, func(_, _ int, in racing.EngineInput) error {
		control, err := newLaneControl(in)
		if err != nil {
			return err
		}
		for name, c := range s.Candidates {
			result, err := racing.RunRaceWithLanes(in, c.Config)
			if err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			count, err := control.verify(in, result.Result)
			if err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			if err := c.observe(seedKey, result); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			c.MatchedRaces++
			c.MatchedSelections += count
		}
		s.Races++
		return nil
	})
	if err != nil {
		return fmt.Errorf("seed %d: %w", seed, err)
	}
	s.Seeds = append(s.Seeds, seed)
	s.Weeks += weeks
	for _, c := range s.Candidates {
		for _, b := range c.Bins {
			n := float64(b.Starts)
			if d := (n*b.xx - b.x*b.x) * (n*b.yy - b.y*b.y); d > 0 {
				r := (n*b.xy - b.x*b.y) / math.Sqrt(d)
				b.Correlation = &r
			}
		}
	}
	return nil
}

func (c *LaneComparison) observe(seedKey string, result racing.LaneResult) error {
	n := len(result.Result.Finish)
	base := min(c.Config.BaseLanes, n)
	for i, f := range result.Fields {
		phase := f.Phase()
		size := "/n" + strconv.Itoa(n)
		horses := f.Horses()
		if len(horses) != n || phase != result.Result.Phases[i].Name {
			return fmt.Errorf("incomplete %s", phase)
		}
		// Occupied の実装に依存しない、全組の独立検査。
		for j, h := range horses {
			for _, other := range horses[:j] {
				if h.Lane == other.Lane && math.Abs(h.Position-other.Position) < c.Config.MinGap {
					return fmt.Errorf("%s overlap %d/%d", phase, h.HorseID, other.HorseID)
				}
			}
		}
		for _, raw := range result.Result.Phases[i].Horses {
			h, ok := f.Horse(raw.HorseID)
			if !ok || h.EngineHorseState != raw || h.Lane < 1 || h.Lane > n {
				return fmt.Errorf("invalid %s placement for %d", phase, raw.HorseID)
			}
			step := 0
			if i > 0 {
				old, _ := result.Fields[i-1].Horse(h.HorseID)
				step = max(old.Lane-h.Lane, h.Lane-old.Lane)
			}
			if phase == "start" && h.Lane != h.Number || phase == "middle" && !h.Forced && step > c.Config.MoveLimit ||
				(phase == "straight" || phase == "finish") && step > 0 && !h.Forced {
				return fmt.Errorf("invalid %s movement", phase)
			}
			near, hasFront := f.Nearest(h.HorseID, true)
			inner, outer := f.Adjacent(h.HorseID)
			density := f.Density(h.HorseID, 1, 1)
			style, number := "/style"+strconv.Itoa(h.Style), "/number"+strconv.Itoa(h.Number)
			for _, key := range [...]string{phase, phase + size, phase + style, phase + number, phase + size + style + number, phase + seedKey} {
				b := c.Bins[key]
				if b == nil {
					b = &LaneSummary{}
					c.Bins[key] = b
				}
				b.Starts++
				b.Lanes[h.Lane-1]++
				b.Steps[step]++
				b.Movement += step
				if step > 0 {
					b.Moved++
				}
				if step > c.Config.MoveLimit && phase == "middle" {
					b.BeyondLimit++
				}
				if h.Lane > base {
					b.Expanded++
				}
				if h.Preferred != h.Lane {
					b.Conflicts++
				}
				if h.Forced {
					b.Forced++
				}
				if hasFront {
					b.ForwardPairs++
					b.GapSum += near.PositionGap
					if b.ForwardPairs == 1 || near.PositionGap < b.MinForwardGap {
						b.MinForwardGap = near.PositionGap
					}
					if near.PositionGap <= 1 {
						b.WithinOne++
					}
					if near.PositionGap <= 1.5 {
						b.WithinOneHalf++
					}
				}
				b.LocalHorses += density
				if inner {
					b.InnerFree++
				}
				if outer {
					b.OuterFree++
				}
				x, y := float64(h.Number), float64(h.Lane)
				b.x += x
				b.y += y
				b.xx += x * x
				b.yy += y * y
				b.xy += x * y
			}
		}
	}
	return nil
}
