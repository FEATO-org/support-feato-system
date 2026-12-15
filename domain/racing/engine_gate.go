package racing

// earlyGateConfig は試験専用の序盤補正。凍結入力・設定版には追加せず、
// 本番の RunRace からは渡さない。添字は逃げ・先行・差し・追込。
type earlyGateConfig struct {
	position, stamina [4]float64
	midfieldOuter     float64
}

// 馬番は発走時の枠順。走行中の横位置や最初のコーナーまでの距離ではない。
// 分母を7に固定し、少頭数では内外差も小さくする。
func (g earlyGateConfig) score(number, field, style int) float64 {
	v := float64(field+1-2*number) / 7
	score := v * g.position[style]
	if style == 2 {
		score += g.midfieldOuter * max(0, -v)
	}
	return score
}

func (g earlyGateConfig) cost(number, style int) float64 {
	return float64(number-1) / 7 * g.stamina[style]
}
