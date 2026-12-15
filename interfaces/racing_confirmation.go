package interfaces

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

func racingTradeConfirmation(action string) bool {
	switch action {
	case "buy", "change", "cancel", "standard:confirm-buy", "standard:confirm-change", "standard:confirm-cancel", "standard:confirm-all":
		return true
	default:
		return false
	}
}

// Claim first, before acknowledging a message update. Other prompt actions
// keep their existing private response behavior. A stale or foreign click
// must never replace an already completed confirmation or a public message.
func (s *RacingDiscord) handlePrivatePromptButton(ctx context.Context, client RacingInteractionClient, updater racingUpdateClient, i *discordgo.Interaction, id, value string, scopeOK bool) error {
	privateError := func(err error) error {
		if e := client.Acknowledge(ctx, i, true); e != nil {
			return e
		}
		return client.Edit(ctx, i, racingError(err, racingInvocation{}), nil)
	}
	if !scopeOK {
		return privateError(errRacingPrompt)
	}
	actor := racingActor{i.GuildID, i.ChannelID, i.Member.User.ID}
	authCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	if err := s.ready(authCtx); err != nil {
		return privateError(err)
	}
	var p racingPrompt
	var err error
	if store, ok := s.tokens.(*racingDBPromptStore); ok {
		p, err = store.claimContext(authCtx, id, actor, i.ID, s.now())
	} else {
		p, err = s.tokens.claim(id, actor, i.ID, s.now())
	}
	if err != nil {
		return privateError(err)
	}
	// 専用経路以外から WIN5 の確認を実行しない。逆に通常券の確認を WIN5 に流用しない。
	d, _ := i.Data.(discordgo.MessageComponentInteractionData)
	if strings.HasPrefix(d.CustomID, win5ControlPrefix) != strings.HasPrefix(p.action, "win5:") {
		return privateError(errRacingPrompt)
	}
	if strings.HasPrefix(p.action, "win5:") {
		if err := updater.AcknowledgeUpdate(ctx, i); err != nil {
			return err
		}
		message, components, err := s.win5Prompt(ctx, p, i.ID, value)
		if err != nil {
			message, components = racingError(err, racingInvocation{}), nil
			if p.action == "win5:confirm" {
				if errors.Is(err, usecase.ErrBettingClosed) {
					message = "WIN5は締切済みです。"
				}
				message += "\n/race win5 で本人券を確認してから操作を開き直してください。"
			}
		}
		return client.Edit(ctx, i, message, components)
	}
	// 公開ページの操作も、本人の非公開ボタンを照合してから処理する。
	if p.action == "page:"+fgbRankingPage {
		if err := client.Acknowledge(ctx, i, true); err != nil {
			return err
		}
		if p.cursor < 1 || p.cursor > 100 || (p.alias != "net" && p.alias != "roi") {
			return client.Edit(ctx, i, racingError(errRacingPrompt, racingInvocation{}), nil)
		}
		return s.respondFGBRanking(ctx, client, i, actor, p.alias, int(p.cursor))
	}
	confirm := racingTradeConfirmation(p.action)
	if confirm {
		err = updater.AcknowledgeUpdate(ctx, i)
	} else {
		err = client.Acknowledge(ctx, i, true)
	}
	if err != nil {
		return err
	}
	message, components, err := s.handleClaimedPrompt(ctx, p, i.ID, value)
	if err != nil {
		message, components = racingError(err, racingInvocation{}), nil
		if confirm {
			// Do not tell the user to blindly retry a transaction whose
			// response may have been lost. Verify the current tickets first.
			message += "\n/race tickets で最新の馬券を確認してから操作を開き直してください。"
		}
	}
	return client.Edit(ctx, i, message, components)
}

// Financial amounts and the final selection come from the committed receipt,
// not a subsequently refreshed ticket list. The confirmed input amount is
// also needed to distinguish an increment from the resulting total.
func racingTicketCompletion(p racingPrompt, t usecase.FinanceTicket, card usecase.PublicRacingCard) string {
	kind := string(t.Kind)
	if kind == "" {
		kind = p.kind
	}
	selection := ticketSelection(t)
	label := standardName(kind)
	if len(selection) != 0 {
		name := standardSelection(card, kind, selection)
		if name == "買い目を確認できません" {
			ids := make([]string, 0, len(selection))
			for _, id := range selection {
				ids = append(ids, strconv.Itoa(id))
			}
			separator := "－"
			if kind == "exacta" {
				separator = "→"
			}
			name = "馬ID " + strings.Join(ids, separator)
		}
		label += " " + name
	}
	if p.action == "standard:confirm-cancel" || p.action == "cancel" {
		if t.Stake <= 0 {
			return "**" + label + "を取り消しました。**"
		}
		return fmt.Sprintf("**%sを取り消し、%d F$を返還しました。**", label, t.Stake)
	}
	var message string
	switch p.action {
	case "standard:confirm-change", "change":
		if p.action == "standard:confirm-change" && p.cursor > 0 {
			message = fmt.Sprintf("**%sの購入額を%d → %d F$に変更しました。**", label, p.cursor, t.Stake)
		} else {
			message = fmt.Sprintf("**%sの購入額を%d F$に変更しました。**", label, t.Stake)
		}
	default:
		if p.action == "standard:confirm-buy" && p.ticket > 0 && t.Stake > p.amount && p.amount > 0 {
			message = fmt.Sprintf("**%sを%d F$追加購入しました。（計%d F$）**", label, p.amount, t.Stake)
		} else {
			message = fmt.Sprintf("**%sを%d F$購入しました。**", label, t.Stake)
		}
	}
	if t.OddsTenths > 0 && t.Stake > 0 {
		message += fmt.Sprintf("\n%s｜的中時払戻 %d F$（元本込み）", racingOddsLabel(t.OddsTenths, t.RuleVersion == "2"), t.Stake*int64(t.OddsTenths)/10)
	}
	return message
}
