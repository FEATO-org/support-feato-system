package config

import (
	"testing"
	"time"
)

func TestFGBRankingPublication(t *testing.T) {
	const guildKey, fromKey = "RACING_FGB_RANKING_ANNOUNCED_GUILD_ID", "RACING_FGB_RANKING_PUBLIC_FROM"
	const scheduled = "2027-01-04T09:00:00+09:00"
	for _, values := range [][2]string{
		{"", ""}, {"123", ""}, {"", scheduled}, {"0", scheduled}, {"0123", scheduled}, {"123,456", scheduled},
		{"123", "2027-01-04"}, {"123", "2027-01-04T09:00:00+24:00"}, {"123", "true"},
	} {
		t.Setenv(guildKey, values[0])
		t.Setenv(fromKey, values[1])
		if guild, from := FGBRankingPublication(); guild != "" || !from.IsZero() {
			t.Fatalf("invalid gate enabled: %v", values)
		}
	}
	t.Setenv(guildKey, "123")
	t.Setenv(fromKey, scheduled)
	if guild, from := FGBRankingPublication(); guild != "123" || !from.Equal(time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)) {
		t.Fatal(guild, from)
	}
}
