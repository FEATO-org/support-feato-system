package config

import (
	"os"
	"strconv"
	"time"
)

// FGBRankingPublication は運用者による告知済み Guild と適用日時の両方を要求する。
// 設定不備はランキングだけを停止し、既発券の精算や離脱を止めない。
func FGBRankingPublication() (string, time.Time) {
	guild := os.Getenv("RACING_FGB_RANKING_ANNOUNCED_GUILD_ID")
	id, err := strconv.ParseUint(guild, 10, 64)
	if err != nil || id == 0 || strconv.FormatUint(id, 10) != guild {
		return "", time.Time{}
	}
	raw := os.Getenv("RACING_FGB_RANKING_PUBLIC_FROM")
	from, err := time.Parse(time.RFC3339, raw)
	_, offset := from.Zone()
	if err != nil || from.IsZero() || from.Format(time.RFC3339) != raw || offset < -14*3600 || offset > 14*3600 {
		return "", time.Time{}
	}
	return guild, from
}
