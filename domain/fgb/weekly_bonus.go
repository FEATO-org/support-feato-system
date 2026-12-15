package fgb

// WeeklyBonus は当該週の成立馬券のみの純利益に対する非累積の V2 報奨。
// 丸め・率計算は行わず、負値や int64 の両端でも乗算による桁あふれはない。
func WeeklyBonus(profit int64) int64 {
	switch {
	case profit >= 5000:
		return 1500
	case profit >= 1000:
		return 500
	default:
		return 0
	}
}
