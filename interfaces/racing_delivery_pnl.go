package interfaces

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

func (w *RacingDeliveryWorker) racePNLContent(ctx context.Context, j usecase.RacingDeliveryJob) (string, error) {
	pages, ok := w.Store.(interface {
		RacePNLPage(context.Context, string) (string, bool, error)
		PrepareRacePNLPages(context.Context, usecase.RacingDeliveryJob, []string) (string, error)
		RacePNLCountsAnnounced(context.Context, string, string) (bool, error)
	})
	if !ok {
		return "", usecase.ErrFinanceState
	}
	content, found, err := pages.RacePNLPage(ctx, j.Key)
	if err != nil || found {
		return content, err
	}
	if j.Kind != "race_pnl" {
		return "", usecase.ErrFinanceInvariant
	}
	reader, ok := w.Reader.(interface {
		SettlementForRace(context.Context, string) (usecase.RacingSettlement, error)
	})
	if !ok {
		return "", usecase.ErrFinanceState
	}
	settlement, err := reader.SettlementForRace(ctx, j.Subject)
	if err != nil {
		return "", err
	}
	showCounts := false
	if rules := settlement.Race.Standard; rules != nil && (rules.Multi || len(rules.Rules) > 1) {
		showCounts, err = pages.RacePNLCountsAnnounced(ctx, j.Subject, w.Guild)
		if err != nil {
			return "", err
		}
	}
	resolver, ok := w.Client.(interface {
		Member(context.Context, string, string) (*discordgo.Member, error)
	})
	if !ok {
		return "", usecase.ErrFinanceState
	}
	sort.Slice(settlement.Owners, func(i, k int) bool {
		if settlement.Owners[i].Net != settlement.Owners[k].Net {
			return settlement.Owners[i].Net > settlement.Owners[k].Net
		}
		return settlement.Owners[i].User < settlement.Owners[k].User
	})
	lines := make([]string, 0, len(settlement.Owners))
	unknown, tickets := 0, 0
	resolveCtx, stopResolving := context.WithTimeout(ctx, 5*time.Second)
	defer stopResolving()
	for _, owner := range settlement.Owners {
		tickets += len(owner.Tickets)
		name := ""
		if resolveCtx.Err() == nil {
			lookupCtx, cancel := context.WithTimeout(resolveCtx, 500*time.Millisecond)
			member, lookupErr := resolver.Member(lookupCtx, w.Guild, owner.User)
			cancel()
			if lookupErr == nil && member != nil && member.User != nil && member.User.ID == owner.User {
				name = racingSafeDisplayName(member.DisplayName())
				if name == owner.User {
					name = ""
				}
			}
		}
		if name == "" {
			unknown++
			name = fmt.Sprintf("匿名 %d", unknown)
		}
		amount := fmt.Sprintf("%+d F$", owner.Net)
		if settlement.Race.State == usecase.Refunded {
			amount = "返還 0 F$"
		}
		// 確定券の数だけを公開する。増減額の操作回数、買い目、購入額は含めない。
		if showCounts {
			amount = fmt.Sprintf("%d枚｜%s", len(owner.Tickets), amount)
		}
		lines = append(lines, name+"　"+amount)
	}
	if len(lines) == 0 {
		lines = append(lines, "購入者なし")
	}
	return pages.PrepareRacePNLPages(ctx, j, racingPNLPages(j.Subject, len(settlement.Owners), tickets, lines))
}

func racingPNLPages(raceID string, buyers, tickets int, lines []string) []string {
	// Reserve room for a page label on each independently delivered message.
	header := fmt.Sprintf("**競走別収支**\n競走ID %s｜購入者 %d人｜合計 %d枚", raceID, buyers, tickets)
	var bodies []string
	var body strings.Builder
	units := len(utf16.Encode([]rune(header)))
	for _, line := range lines {
		n := len(utf16.Encode([]rune(line))) + 1
		if units+n > 1750 && body.Len() != 0 {
			bodies = append(bodies, body.String())
			body.Reset()
			units = len(utf16.Encode([]rune(header)))
		}
		body.WriteByte('\n')
		body.WriteString(line)
		units += n
	}
	bodies = append(bodies, body.String())
	for i := range bodies {
		bodies[i] = fmt.Sprintf("%s｜%d/%d%s", header, i+1, len(bodies), bodies[i])
	}
	return bodies
}
