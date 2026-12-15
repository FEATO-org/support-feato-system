package interfaces

import (
	"fmt"
	"strings"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

// 旧形式2では4頭でも複勝を発売した。現在の頭数条件から推測せず、
// 購入・精算と同じ、競走ごとに凍結された着順を使う。
func frozenPlaceRanks(card usecase.PublicRacingCard) int {
	if card.Standard != nil {
		for _, rule := range card.Standard.Rules {
			if rule.Kind == racing.TicketPlace && (rule.Places == 2 || rule.Places == 3) {
				return rule.Places
			}
		}
	}
	return 0
}

func withRacingPlaceOdds(body string, card usecase.PublicRacingCard, entries []usecase.PublicFinanceEntry) string {
	places := frozenPlaceRanks(card)
	if places == 0 || len(entries) == 0 {
		return body
	}
	// 馬番順に全頭を併記する。一部だけの倍率表を発売対象の一覧と誤認させない。
	prices := make([]string, 0, len(entries))
	for _, entry := range entries {
		odds, _, _ := standardPublicQuote(card, "place", []int{entry.HorseID})
		if odds < 10 {
			return body
		}
		prices = append(prices, fmt.Sprintf("%d番 %s", entry.Number, racingOddsLabel(odds, card.Standard.Limit > 0)))
	}
	full := fmt.Sprintf("%s\n**複勝（%d着以内）**　※各馬の紹介欄は単勝オッズ\n%s", body, places, strings.Join(prices, "｜"))
	// 締切前の再掲でも本文や一部の馬だけが切れないよう、追加欄ごと省略する。
	reminder := racingReminderHeading + full
	if limitRacingText(reminder) != reminder {
		return body
	}
	return full
}
