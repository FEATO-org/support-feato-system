package interfaces

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

// All controls in one editor generation share a durable prompt ID. Only one
// interaction can advance that generation, even across replicas.
const standardEditorAction = "standard:editor"

type racingUpdateClient interface {
	AcknowledgeUpdate(context.Context, *discordgo.Interaction) error
}

func (s RacingDiscordSession) AcknowledgeUpdate(ctx context.Context, i *discordgo.Interaction) error {
	return s.Session.InteractionRespond(i, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredMessageUpdate,
	}, discordgo.WithContext(ctx))
}

func standardEditorID(token, action string) string {
	return token + ":edit-" + action
}

func splitStandardEditorID(custom string) (string, string, bool) {
	if !strings.HasPrefix(custom, racingPromptPrefix) {
		return "", "", false
	}
	base, action, ok := strings.Cut(custom, ":edit-")
	return base, action, ok && action != ""
}

// Opening a modal does not consume the editor generation. Its submission
// claims the same generation as the selects; cancelling a modal is harmless.
func (s *RacingDiscord) standardEditorModalReady(ctx context.Context, id string, actor racingActor) error {
	switch store := s.tokens.(type) {
	case *racingDBPromptStore:
		var raw []byte
		err := store.db.QueryRowContext(ctx, `SELECT payload FROM racing_discord_prompts
			WHERE id=? AND guild_id=? AND channel_id=? AND user_id=? AND interaction_id IS NULL
			AND expires_us > CAST(UNIX_TIMESTAMP(CURRENT_TIMESTAMP(6)) * 1000000 AS UNSIGNED)`,
			id, actor.Guild, actor.Channel, actor.User).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return errRacingPrompt
		}
		if err != nil {
			return err
		}
		var data racingPromptData
		if err := json.Unmarshal(raw, &data); err != nil {
			return err
		}
		if data.Action != standardEditorAction || data.Kind == "" {
			return errRacingPrompt
		}
	case *racingPromptStore:
		store.mu.Lock()
		defer store.mu.Unlock()
		p, ok := store.tokens[id]
		if !ok || p.actor != actor || p.interaction != "" || !s.now().Before(p.expires) ||
			p.action != standardEditorAction || p.kind == "" {
			return errRacingPrompt
		}
	default:
		return errRacingPrompt
	}
	return nil
}

func (s *RacingDiscord) handleStandardEditorInteraction(ctx context.Context, client RacingInteractionClient, i *discordgo.Interaction, id, action, value string, modalOpen, scopeOK bool) error {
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
	// Claim before acknowledging an update: a stale or foreign interaction
	// must never replace the newer editor (or a public message) with an error.
	authCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	if err := s.ready(authCtx); err != nil {
		return privateError(err)
	}
	if modalOpen {
		opener, ok := client.(racingModalClient)
		if !ok || action != "modal" {
			return privateError(errRacingPrompt)
		}
		if err := s.standardEditorModalReady(authCtx, id, actor); err != nil {
			return privateError(err)
		}
		return opener.OpenRacingStakeModal(ctx, i, standardEditorID(id, "amount"))
	}
	if i.Type == discordgo.InteractionModalSubmit && action != "amount" {
		return privateError(errRacingPrompt)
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
	if p.action != standardEditorAction {
		return privateError(errRacingPrompt)
	}
	if updater, ok := client.(racingUpdateClient); ok && i.Message != nil && i.Message.Flags&discordgo.MessageFlagsEphemeral != 0 {
		err = updater.AcknowledgeUpdate(ctx, i)
	} else {
		err = client.Acknowledge(ctx, i, true)
	}
	if err != nil {
		return err
	}
	message, components, err := s.advanceStandardEditor(ctx, p, action, value)
	if err != nil {
		message, components = racingError(err, racingInvocation{}), nil
	}
	return client.Edit(ctx, i, message, components)
}

func standardEditorKinds(card usecase.PublicRacingCard) []string {
	if card.Standard == nil {
		return []string{"win"}
	}
	var kinds []string
	for _, rule := range card.Standard.Rules {
		kind := string(rule.Kind)
		if standardName(kind) != "不明" && !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

func standardCanonicalSelection(kind string, selection []int) []int {
	result := slices.Clone(selection)
	if len(result) > 1 && !racing.StandardKind(kind).Ordered() {
		slices.Sort(result)
	}
	return result
}

// Quote only from the race's frozen public price table. The legacy single-win
// contract has no Standard table, so its saved Entries are the source.
func standardPublicQuote(card usecase.PublicRacingCard, kind string, selection []int) (odds int, model, version string) {
	if kind == "" {
		kind = "win"
	}
	key, _, err := racing.NormalizeStandardSelection(racing.StandardKind(kind), selection)
	if err != nil {
		return
	}
	if card.Standard == nil {
		if kind == "win" {
			for _, entry := range card.Entries {
				if entry.HorseID == selection[0] {
					return entry.OddsTenths, "1", "1"
				}
			}
		}
		return
	}
	for _, rule := range card.Standard.Rules {
		if string(rule.Kind) == kind {
			model, version = rule.ModelVersion, rule.Version
			break
		}
	}
	if model == "" || version == "" {
		return 0, "", ""
	}
	for _, price := range card.Standard.Prices {
		if string(price.Kind) == kind && slices.Equal(price.Selection, key) {
			return price.Tenths, model, version
		}
	}
	return 0, "", ""
}

func standardPrefixOptions(card usecase.PublicRacingCard, kind string, prefix []int, selected int) []discordgo.SelectMenuOption {
	var options []discordgo.SelectMenuOption
	market := racing.StandardKind(kind)
	size := market.SelectionSize()
	if len(prefix) >= size {
		return nil
	}
	for _, entry := range card.Entries {
		if entry.HorseID <= 0 || entry.Number < 1 || entry.Number > 8 || slices.Contains(prefix, entry.HorseID) {
			continue
		}
		selection := append(slices.Clone(prefix), entry.HorseID)
		var description string
		if len(selection) < size {
			// 凍結済み価格に続く候補だけ残し、最終段階まで組合せ倍率を表示しない。
			if card.Standard == nil || !slices.ContainsFunc(card.Standard.Prices, func(p racing.StandardPrice) bool {
				if p.Kind != market || p.Tenths <= 0 || len(p.Selection) != size {
					return false
				}
				if market.Ordered() {
					return slices.Equal(p.Selection[:len(selection)], selection)
				}
				for _, id := range selection {
					if !slices.Contains(p.Selection, id) {
						return false
					}
				}
				return true
			}) {
				continue
			}
		} else {
			odds, _, _ := standardPublicQuote(card, kind, selection)
			if odds <= 0 {
				continue
			}
			description = racingOddsLabel(odds, card.PurchaseLimit() == fgb.StandardStakeLimit)
		}
		options = append(options, discordgo.SelectMenuOption{
			Label: limitRacingOption(fmt.Sprintf("%d番 %s", entry.Number, entry.Name)),
			Value: strconv.Itoa(entry.Number), Description: description, Default: entry.HorseID == selected,
		})
	}
	return options
}

func (s *RacingDiscord) startStandardPurchase(ctx context.Context, actor racingActor, race string) (string, []discordgo.MessageComponent, error) {
	reader, ok := s.reader.(racingManagementReader)
	if !ok {
		return "", nil, usecase.ErrFinanceState
	}
	view, err := reader.TicketManagement(ctx, actor.User, race)
	if err != nil {
		return "", nil, err
	}
	mode := usecase.RacingActive
	if s.mode != nil {
		mode, err = s.mode(ctx)
		if err != nil {
			return "", nil, err
		}
	}
	if mode != usecase.RacingActive || view.Card.State != usecase.BettingOpen || view.Card.Cancelled ||
		len(standardEditorKinds(view.Card)) == 0 || view.Card.Standard == nil && len(view.Tickets) != 0 {
		return s.standardManagement(ctx, actor, view.Card.ID, 1)
	}
	return s.standardEditor(view, racingPrompt{actor: actor, race: view.Card.ID, alias: "buy"})
}

func (s *RacingDiscord) standardEditor(view usecase.RacingTicketManagement, p racingPrompt) (string, []discordgo.MessageComponent, error) {
	card := view.Card
	kinds := standardEditorKinds(card)
	if len(kinds) == 0 {
		return "", nil, usecase.ErrFinanceState
	}
	if p.kind == "" && len(kinds) == 1 {
		p.kind = kinds[0]
	}
	if p.kind != "" && !slices.Contains(kinds, p.kind) {
		return "", nil, usecase.ErrInvalidBet
	}
	p.action, p.alias = standardEditorAction, "buy"
	token, err := s.flowToken(p)
	if err != nil {
		return "", nil, err
	}
	limit := card.PurchaseLimit()
	remaining := max(int64(0), limit-view.Total)
	text := fmt.Sprintf("**馬券購入｜%s** `%s`\n締切 %s｜利用可能 %d F$｜残り購入枠 %d / %s F$\n",
		card.Name, card.ID, racingTime(card.Cutoff), view.Account.Balance.Available, remaining, racingLimitLabel(limit))
	var components []discordgo.MessageComponent
	if len(kinds) > 5 {
		// 券種追加時にもボタン5個、メッセージ5行の上限を維持する。
		var options []discordgo.SelectMenuOption
		for _, kind := range kinds {
			options = append(options, discordgo.SelectMenuOption{Label: standardName(kind), Value: kind, Default: p.kind == kind})
		}
		components = append(components, discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.SelectMenu{CustomID: standardEditorID(token, "market"), Placeholder: "券種", MaxValues: 1, Options: options},
		}})
	} else if len(kinds) > 1 {
		var buttons []discordgo.MessageComponent
		for _, kind := range kinds {
			style := discordgo.SecondaryButton
			if kind == p.kind {
				style = discordgo.PrimaryButton
			}
			buttons = append(buttons, discordgo.Button{Label: standardName(kind), Style: style,
				CustomID: standardEditorID(token, "kind-"+kind), Disabled: kind == p.kind})
		}
		components = append(components, discordgo.ActionsRow{Components: buttons})
	}
	manage := discordgo.Button{Label: "馬券管理", Style: discordgo.SecondaryButton, CustomID: standardEditorID(token, "manage")}
	if p.kind == "" {
		text += "券種を選択してください。"
		return text, append(components, discordgo.ActionsRow{Components: []discordgo.MessageComponent{manage}}), nil
	}
	text += "**" + standardName(p.kind) + "**"
	if condition := standardUnorderedCondition(p.kind); condition != "" {
		// 選択後はプレースホルダーが消えるので、本文にも的中条件を残す。
		text += "\n" + condition + "。"
	}
	if p.kind == "exacta" {
		text += "\n" + exactaCondition
		if len(p.selection) == 1 {
			text += "\n1着：" + standardSelection(card, p.kind, p.selection) + "｜2着馬を選択してください。"
		}
	}
	if p.kind == "place" {
		places := frozenPlaceRanks(card)
		if places == 0 {
			return "", nil, usecase.ErrFinanceState
		}
		text += fmt.Sprintf("（%d着以内で的中）", places)
	}
	text += "\n馬番と金額を選択してください。金額は今回の追加購入額です。"
	market := racing.StandardKind(p.kind)
	size := market.SelectionSize()
	if size == 0 || len(p.selection) > size {
		return "", nil, usecase.ErrFinanceState
	}
	// 馬選択は最大2行。3頭目を選べる段階は1頭目を本文に固定し、戻る操作を付ける。
	last := min(size-1, len(p.selection))
	if market == racing.TicketTrio {
		text += "\n3頭目の候補に組み合わせの固定倍率を表示します。"
		if len(p.selection) > 0 && len(p.selection) < 3 {
			// 3頭目の選択時は、メニューから隠れる1頭目も本文で確認できるようにする。
			text += "\n選択済み：" + standardSelection(card, p.kind, p.selection)
		}
	}
	if size == 3 && market.Ordered() {
		text += "\n1着 → 2着 → 3着の順に指定し、3着候補で固定倍率を確認できます。"
		if len(p.selection) > 0 {
			text += "\n選択順：" + standardSelection(card, p.kind, p.selection)
		}
	}
	for i := max(0, last-1); i <= last; i++ {
		label := "馬番・固定オッズ"
		if market.Ordered() {
			label = fmt.Sprintf("%d着馬", i+1)
			if i == size-1 {
				label += "・組み合わせオッズ"
			}
		} else if size > 1 {
			label = fmt.Sprintf("%d頭目（順不同）", i+1)
			if i == size-1 {
				if market == racing.TicketTrio {
					label = "3頭目・組み合わせオッズ（順不同）"
				} else {
					label = "相手馬・組み合わせオッズ"
				}
			}
		}
		selected := 0
		if len(p.selection) > i {
			selected = p.selection[i]
		}
		options := standardPrefixOptions(card, p.kind, p.selection[:i], selected)
		if len(options) == 0 || len(options) > 25 {
			return "", nil, usecase.ErrFinanceState
		}
		action := [...]string{"first", "second", "third"}[i]
		components = append(components, discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.SelectMenu{CustomID: standardEditorID(token, action), Placeholder: label, MaxValues: 1, Options: options},
		}})
	}
	stakes := racingStakeOptions(limit)
	selected := false
	for i := range stakes {
		stakes[i].Default = stakes[i].Value == strconv.FormatInt(p.amount, 10)
		selected = selected || stakes[i].Default
	}
	if p.amount > 0 && !selected {
		stakes = append(stakes, discordgo.SelectMenuOption{Label: fmt.Sprintf("%d F$（入力額）", p.amount),
			Value: strconv.FormatInt(p.amount, 10), Default: true})
	}
	components = append(components, discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.SelectMenu{CustomID: standardEditorID(token, "amount"), Placeholder: "購入金額", MaxValues: 1, Options: stakes},
	}})
	odds, _, _ := standardPublicQuote(card, p.kind, p.selection)
	if odds > 0 {
		text += fmt.Sprintf("\n買い目：%s｜%s", standardSelection(card, p.kind, p.selection), racingOddsLabel(odds, limit == fgb.StandardStakeLimit))
	}
	if p.amount > 0 {
		text += fmt.Sprintf("\n今回 %d F$", p.amount)
		if odds > 0 {
			var old int64
			for _, ticket := range view.Tickets {
				kind := string(ticket.Kind)
				if kind == "" {
					kind = "win"
				}
				if kind == p.kind && slices.Equal(standardCanonicalSelection(kind, ticketSelection(ticket)), standardCanonicalSelection(kind, p.selection)) {
					old = ticket.Stake
				}
			}
			text += fmt.Sprintf("｜変更後 %d F$｜的中時払戻見込 %d F$（元本込み）", old+p.amount, (old+p.amount)*int64(odds)/10)
		}
		if p.amount > remaining {
			text += "\n残り購入枠を超えています。金額を変更してください。"
		}
	}
	review := discordgo.Button{Label: "購入内容を確認", Style: discordgo.PrimaryButton,
		CustomID: standardEditorID(token, "review"), Disabled: odds <= 0 || !fgb.ValidStakeForLimit(p.amount, limit) || p.amount > remaining}
	modal := discordgo.Button{Label: "金額を入力", Style: discordgo.SecondaryButton,
		CustomID: racingModalOpenPrefix + standardEditorID(token, "modal")}
	actions := []discordgo.MessageComponent{review, modal, manage}
	if last == 2 {
		actions = append(actions, discordgo.Button{Label: "馬を選び直す", Style: discordgo.SecondaryButton, CustomID: standardEditorID(token, "reset")})
	}
	components = append(components, discordgo.ActionsRow{Components: actions})
	return text, components, nil
}

func (s *RacingDiscord) advanceStandardEditor(ctx context.Context, p racingPrompt, action, value string) (string, []discordgo.MessageComponent, error) {
	if action == "manage" {
		return s.standardManagement(ctx, p.actor, p.race, 1)
	}
	reader, ok := s.reader.(racingManagementReader)
	if !ok {
		return "", nil, usecase.ErrFinanceState
	}
	view, err := reader.TicketManagement(ctx, p.actor.User, p.race)
	if err != nil {
		return "", nil, err
	}
	card := view.Card
	if card.ID != p.race || card.State != usecase.BettingOpen || card.Cancelled {
		return "", nil, usecase.ErrBettingClosed
	}
	if s.mode != nil {
		mode, err := s.mode(ctx)
		if err != nil {
			return "", nil, err
		}
		if mode != usecase.RacingActive {
			return "", nil, usecase.ErrFinanceState
		}
	}
	if card.Standard == nil && len(view.Tickets) != 0 {
		return s.standardManagement(ctx, p.actor, p.race, 1)
	}
	kinds := standardEditorKinds(card)
	// Invalid input gets a fresh generation of the unchanged editor instead
	// of discarding all selections (e.g. a non-multiple of ten in a modal).
	invalid := func() (string, []discordgo.MessageComponent, error) {
		message, components, err := s.standardEditor(view, p)
		return "入力内容を確認してください。\n" + message, components, err
	}
	if action == "market" && len(kinds) > 5 {
		action = "kind-" + value
	}
	if strings.HasPrefix(action, "kind-") {
		kind := strings.TrimPrefix(action, "kind-")
		if !slices.Contains(kinds, kind) {
			return invalid()
		}
		if p.kind != kind {
			p.kind, p.selection = kind, nil
		}
		return s.standardEditor(view, p)
	}
	if !slices.Contains(kinds, p.kind) {
		return invalid()
	}
	switch action {
	case "reset":
		if racing.StandardKind(p.kind).SelectionSize() != 3 || len(p.selection) < 2 {
			return invalid()
		}
		p.selection = nil
	case "first", "second", "third":
		step := map[string]int{"first": 0, "second": 1, "third": 2}[action]
		last := min(racing.StandardKind(p.kind).SelectionSize()-1, len(p.selection))
		if step > last || step < last-1 {
			return invalid()
		}
		available := standardPrefixOptions(card, p.kind, p.selection[:step], 0)
		if !slices.ContainsFunc(available, func(o discordgo.SelectMenuOption) bool { return o.Value == value }) {
			return invalid()
		}
		for _, entry := range card.Entries {
			if strconv.Itoa(entry.Number) != value {
				continue
			}
			if len(p.selection) == step || p.selection[step] != entry.HorseID {
				p.selection = append(slices.Clone(p.selection[:step]), entry.HorseID)
			}
			break
		}
	case "amount":
		stake, err := strconv.ParseInt(value, 10, 64)
		if err != nil || !fgb.ValidStakeForLimit(stake, card.PurchaseLimit()) {
			return invalid()
		}
		p.amount = stake
	case "review":
		if !fgb.ValidStakeForLimit(p.amount, card.PurchaseLimit()) || p.amount > card.PurchaseLimit()-view.Total {
			return invalid()
		}
		odds, _, _ := standardPublicQuote(card, p.kind, p.selection)
		if odds <= 0 {
			return invalid()
		}
		return s.standardPreview(view, p, p.amount)
	default:
		return invalid()
	}
	return s.standardEditor(view, p)
}
