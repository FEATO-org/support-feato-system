package racing

import (
	"math"
	"strconv"
	"time"
)

// 合算できる分子・分母を保存し、マスター間の不確かさを後から計算する。
type bodyMoments struct {
	N, Within2, Over4, AtEdge, Changes              int
	SumX, SquareX, SumKG, SumChange, AbsoluteChange float64
}

func (b *bodyMoments) add(v bodyMeasure) {
	x := v.deviation()
	b.N++
	b.SumX += x
	b.SquareX += x * x
	b.SumKG += float64(v.KG)
	if math.Abs(x) <= 2 {
		b.Within2++
	}
	if math.Abs(x) > 4 {
		b.Over4++
	}
	if absKG := math.Abs(float64(v.KG - v.Profile.Base)); absKG == float64(2*(v.Profile.Base*8/200)) {
		b.AtEdge++
	}
	if v.PreviousKG != 0 {
		b.Changes++
		d := float64(v.KG - v.PreviousKG)
		b.SumChange += d
		b.AbsoluteChange += math.Abs(d)
	}
}

type bodyBin struct {
	bodyMoments
	Wins, ReturnedTenths, Rank, ChangedRank, NewWin, LostWin, Fatigue, Fade, LargeGap, ControlLargeGap int
	Gap, Initial, Remaining                                                                            float64
}

type bodyStudy struct {
	Rule                 bodyRule
	NoCorrelation        bool
	Races, ChangedWinner int
	Upsets               [10]int
	Random, LogLoss      float64
	Bins                 map[string]*bodyBin
	Markets              map[StandardKind]bodyReturns
	Accounts             map[string]bodyAccount
}

type bodyDistribution struct {
	KG, Change, XTenths, Gait map[int]int
	BaseBySex                 map[string][]int
}

func bodyDistributionFor(m Master, book bodyBook) bodyDistribution {
	d := bodyDistribution{map[int]int{}, map[int]int{}, map[int]int{}, map[int]int{}, map[string][]int{}}
	for _, h := range m.Horses {
		p := book.Horses[h.ID]
		d.BaseBySex[h.Sex] = append(d.BaseBySex[h.Sex], p.Base)
		d.Gait[p.Gait]++
	}
	return d
}

func (d bodyDistribution) add(v bodyMeasure) {
	d.KG[v.KG]++
	if v.PreviousKG != 0 {
		d.Change[v.KG-v.PreviousKG]++
	}
	d.XTenths[int(math.Round(10*v.deviation()))]++
}

func (r *bodyStudy) observe(in EngineInput, card bodyCard, week int, result, control EngineResult, market bodyMarket, last map[int]actualWeight) {
	r.Races++
	if result.Finish[0].HorseID != control.Finish[0].HorseID {
		r.ChangedWinner++
	}
	var rank, baseline, pop [41]int
	var gap, baseGap [41]float64
	distance := "distance/" + strconv.Itoa(DistanceGroup(in.Race.Distance))
	var horses [41]EngineEntry
	delta, baseDelta := 0., 0.
	for i, e := range in.Entries {
		horses[e.Horse.ID] = e
		a, b := result.Finish[i], control.Finish[i]
		delta += a.Gap
		baseDelta += b.Gap
		rank[a.HorseID], baseline[b.HorseID] = a.Rank, b.Rank
		gap[a.HorseID], baseGap[b.HorseID] = delta, baseDelta
		pop[market.Ordered[i].HorseID] = i + 1
	}
	for i, start := range result.Phases[0].Horses {
		id := start.HorseID
		e := horses[id]
		v := card.Rows[id]
		gait := v.public().Gait
		won := rank[id] == 1
		challenge := in.Race.Division == 1 && e.Horse.Division == 2
		if won && challenge {
			r.Upsets[week/52]++
		}
		rest := "debut"
		if !last[id].Start.IsZero() {
			rest = strconv.Itoa(int(in.Race.Start.Sub(last[id].Start) / time.Minute))
		}
		style := "style/" + strconv.Itoa(result.Phases[1].Horses[i].Style)
		keys := []string{"all", distance, "pace/" + control.Pace + "/" + distance,
			"kg/" + strconv.Itoa(v.KG/20*20), "condition/" + strconv.Itoa(int(e.Condition)), "restMinutes/" + rest,
			"division/" + strconv.Itoa(e.Horse.Division), "pop/" + strconv.Itoa(pop[id]), style,
			"primary/" + strconv.Itoa(start.Style), "gait/" + gait + "/course/" + strconv.Itoa(in.Course.ID),
			"gait/" + gait + "/primary/" + strconv.Itoa(start.Style), "gait/" + gait + "/" + distance}
		if challenge {
			keys = append(keys, "challenge")
		}
		x := v.deviation()
		// 体力・速度のプラス側を元のペースと距離で分離。補正後の展開で再分類しない。
		if x != 0 && math.Abs(x) <= 2 {
			direction := "light"
			if x > 0 {
				direction = "heavy"
			}
			keys = append(keys, direction+"/"+control.Pace+"/"+distance)
		}
		if math.Abs(x) > 4 {
			keys = append(keys, "extreme")
		}
		switch {
		case x < -4:
			keys = append(keys, "x/<-4")
		case x < -2:
			keys = append(keys, "x/[-4,-2)")
		case x < 0:
			keys = append(keys, "x/[-2,0)")
		case x == 0:
			keys = append(keys, "x/0")
		case x <= 2:
			keys = append(keys, "x/(0,2]")
		case x <= 4:
			keys = append(keys, "x/(2,4]")
		default:
			keys = append(keys, "x/>4")
		}
		for _, key := range keys {
			b := r.Bins[key]
			if b == nil {
				b = &bodyBin{}
				r.Bins[key] = b
			}
			b.add(v)
			b.Rank += rank[id]
			b.Gap += gap[id]
			if won {
				b.Wins++
				b.ReturnedTenths += market.Ordered[pop[id]-1].Tenths
			}
			if rank[id] != baseline[id] {
				b.ChangedRank++
			}
			if won && baseline[id] != 1 {
				b.NewWin++
			}
			if !won && baseline[id] == 1 {
				b.LostWin++
			}
			if gap[id] >= 10 {
				b.LargeGap++
			}
			if baseGap[id] >= 10 {
				b.ControlLargeGap++
			}
			b.Initial += start.Stamina
			b.Remaining += result.Phases[4].Horses[i].Stamina
			// 直線終了時点で、次の評価時に疲労減点を受けるか。失速イベントもこの時点。
			stamina := result.Phases[3].Horses[i].Stamina
			if stamina < 35 {
				b.Fatigue++
			}
			if stamina < engineFadeStamina {
				b.Fade++
			}
		}
	}
}
