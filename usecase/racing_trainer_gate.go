package usecase

import (
	"math"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// 出遅れの有無・秒数・復帰判定は観測できる範囲が違う。公開するのは集計値のみ。
type RacingGateRecord struct {
	Observed, Delayed, Timed, Generated int
	RecoveryAttempts, Recovered         int
	delayTenths                         int
}

func (g RacingGateRecord) DelayRate() *float64 {
	return racingRatio(g.Delayed, g.Observed)
}

func (g RacingGateRecord) MeanDelaySeconds() *float64 {
	return racingRatio(g.delayTenths, 10*g.Timed)
}

func (g RacingGateRecord) RecoveryRate() *float64 {
	return racingRatio(g.Recovered, g.RecoveryAttempts)
}

func (g *RacingGateRecord) observe(o racingGateObservation, generated bool) {
	if !o.observed || !o.delayed && (o.success || o.failure || o.flow) {
		return // 復帰等だけが残った不完全な記録を「出遅れなし」にしない。
	}
	g.Observed++
	if generated {
		g.Generated++
	}
	if !o.delayed {
		return
	}
	g.Delayed++
	if o.tenths > 0 {
		g.Timed++
		g.delayTenths += o.tenths
	}
	if !o.flow && o.success != o.failure {
		g.RecoveryAttempts++
		if o.success {
			g.Recovered++
		}
	}
}

type racingGateObservation struct {
	observed, delayed, success, failure, flow bool
	tenths                                    int
}

func observedRacingGates(result *racing.EngineResult) map[int]racingGateObservation {
	// 版1・設定1/2だけがこのイベント契約。欠落・null は空配列と区別する。
	if result.Events == nil || result.EngineVersion != racing.EngineVersion ||
		result.ConfigVersion != racing.EngineConfigVersion && result.ConfigVersion != racing.EngineConfigVersion2 {
		return nil
	}
	out := make(map[int]racingGateObservation, len(result.Finish))
	for _, f := range result.Finish {
		out[f.HorseID] = racingGateObservation{observed: true}
	}
	for _, e := range result.Events {
		o, ok := out[e.HorseID]
		switch {
		case e.Phase == "" || e.Type == "":
			if !ok {
				return nil
			}
			o.observed = false
		case e.Type == "start_delay" && e.Phase == "start":
			if !ok {
				return nil // 該当馬を特定できない出遅れがある。
			}
			o.delayed = true
			// 保存された実測値は0.2〜1.0秒、0.1秒刻み。浮動小数点誤差だけを許容。
			v := e.Value * 10
			n := math.Round(v)
			if n >= 2 && n <= 10 && math.Abs(v-n) < 1e-8 {
				if o.tenths != 0 && o.tenths != int(n) {
					o.tenths = -1 // 相反する重複は発生のみ採用。
				} else {
					o.tenths = int(n)
				}
			}
		case e.Phase == "start" || e.Type == "start_delay":
			o.observed = false
		case e.Phase == "early" && e.Type == "recovery_success":
			o.success = true
		case e.Phase == "early" && e.Type == "recovery_failure":
			o.failure = true
		case e.Phase == "early" && e.Type == "flow":
			o.flow = true
		default:
			continue
		}
		if ok {
			out[e.HorseID] = o
		}
	}
	return out
}
