package interfaces

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type racingManagementReader interface {
	TicketManagement(context.Context, string, string) (usecase.RacingTicketManagement, error)
}
type racingStandardFinance interface {
	PurchaseStandard(context.Context, usecase.FinanceBet) (usecase.FinanceBetReceipt, error)
	ChangeStandard(context.Context, usecase.FinanceBet) (usecase.FinanceBetReceipt, error)
	CancelStandard(context.Context, string, string, string, int64) (usecase.FinanceBetReceipt, error)
	CancelAll(context.Context, string, string, string, []int64) (usecase.FinanceCancelReceipt, error)
}

func racingLimitLabel(limit int64) string {
	if limit == fgb.StandardStakeLimit {
		return "1,000"
	}
	return strconv.FormatInt(limit, 10)
}

const (
	quinellaCondition = "選んだ2頭が1・2着なら的中（順不同）"
	wideCondition     = "選んだ2頭とも3着以内なら的中（順不同）"
	trioCondition     = "選んだ3頭が1〜3着を占めれば的中（順不同）"
	exactaCondition   = "1着→2着の順に一致すれば的中。逆順は別の買い目です。"
)

func standardUnorderedCondition(kind string) string {
	switch kind {
	case "quinella":
		return quinellaCondition
	case "wide":
		return wideCondition
	case "trio":
		return trioCondition
	}
	return ""
}

func standardName(kind string) string {
	switch kind {
	case "win", "":
		return "単勝"
	case "place":
		return "複勝"
	case "quinella":
		return "馬連"
	case "exacta":
		return "馬単"
	case "trifecta":
		return "三連単"
	case "wide":
		return "ワイド"
	case "trio":
		return "三連複"
	}
	return "不明"
}
func standardSelection(card usecase.PublicRacingCard, kind string, selection []int) string {
	selected := make([]usecase.PublicFinanceEntry, 0, len(selection))
	for _, id := range selection {
		for _, entry := range card.Entries {
			if entry.HorseID == id {
				selected = append(selected, entry)
				break
			}
		}
	}
	if len(selected) != len(selection) {
		return "買い目を確認できません"
	}
	if len(selected) > 1 && !racing.StandardKind(kind).Ordered() {
		slices.SortFunc(selected, func(a, b usecase.PublicFinanceEntry) int { return a.Number - b.Number })
	}
	entries := make([]string, 0, len(selected))
	for _, entry := range selected {
		entries = append(entries, fmt.Sprintf("%d番 %s", entry.Number, limitRacingOption(entry.Name)))
	}
	separator := "－"
	if racing.StandardKind(kind).Ordered() {
		separator = "→"
	}
	label := strings.Join(entries, separator)
	// 長い馬名で選択欄から相手の馬番が欠落する場合だけ、馬番に絞る。
	if len(entries) > 1 && limitRacingOption(standardName(kind)+" "+label) != standardName(kind)+" "+label {
		for i, entry := range selected {
			entries[i] = fmt.Sprintf("%d番", entry.Number)
		}
		return strings.Join(entries, separator)
	}
	return label
}
func ticketSelection(t usecase.FinanceTicket) []int {
	if len(t.Selection) != 0 {
		return t.Selection
	}
	if t.HorseID != 0 {
		return []int{t.HorseID}
	}
	return nil
}
func (s *RacingDiscord) standardManagement(ctx context.Context, actor racingActor, race string, page int) (string, []discordgo.MessageComponent, error) {
	reader, ok := s.reader.(racingManagementReader)
	if !ok {
		return "", nil, usecase.ErrFinanceState
	}
	view, err := reader.TicketManagement(ctx, actor.User, race)
	if err != nil {
		return "", nil, err
	}
	return s.standardManagementView(ctx, actor, view, page)
}

func (s *RacingDiscord) standardManagementView(ctx context.Context, actor racingActor, view usecase.RacingTicketManagement, page int) (string, []discordgo.MessageComponent, error) {
	var err error
	card := view.Card
	rows := view.Tickets
	if card.State != usecase.BettingOpen && len(view.History) != 0 {
		rows = view.History
	}
	page = max(1, page)
	pages := max(1, (len(rows)+usecase.RacingPageSize-1)/usecase.RacingPageSize)
	if page > pages {
		page = pages
	}
	start := (page - 1) * usecase.RacingPageSize
	var b strings.Builder
	fmt.Fprintf(&b, "**%s** `%s`\n締切 %s｜%s\n合計 %d / %s F$｜利用可能 %d F$｜追加可能額 %d F$\n追加可能額は目安です。融資や購入時の状態により変わります。\n", card.Name, card.ID, racingTime(card.Cutoff), card.State, view.Total, racingLimitLabel(card.PurchaseLimit()), view.Account.Balance.Available, view.Additional)
	if card.Standard != nil {
		for _, unavailable := range card.Standard.Unavailable {
			if unavailable.Reason == "field-size" {
				fmt.Fprintf(&b, "%sは5頭以上で発売します。\n", standardName(string(unavailable.Kind)))
			} else {
				fmt.Fprintf(&b, "%sはこの競走では発売しません。\n", standardName(string(unavailable.Kind)))
			}
		}
	}
	if len(rows) == 0 {
		b.WriteString("馬券はありません。\n")
	}
	for _, t := range rows[start:min(start+usecase.RacingPageSize, len(rows))] {
		fmt.Fprintf(&b, "券%d｜%s %s｜%s｜%d F$｜的中時 %d F$｜%s\n", t.ID, standardName(string(t.Kind)), standardSelection(card, string(t.Kind), ticketSelection(t)), racingOddsLabel(t.OddsTenths, card.PurchaseLimit() == fgb.StandardStakeLimit), t.Stake, t.Stake*int64(t.OddsTenths)/10, racingTicketStatuses[t.Status])
		if t.Status == usecase.TicketWon || t.Status == usecase.TicketLost || t.Status == usecase.TicketRefunded {
			fmt.Fprintf(&b, "払戻・返還 %d F$｜純収支 %+d F$\n", t.Payout, t.Payout-t.Stake)
		}
	}
	fmt.Fprintf(&b, "%d / %d ページ", page, pages)
	var components []discordgo.MessageComponent
	var buttons []discordgo.MessageComponent
	for _, step := range []struct {
		label string
		page  int
	}{{"前へ", page - 1}, {"次へ", page + 1}} {
		if step.page < 1 || step.page > pages {
			continue
		}
		id, e := s.flowToken(racingPrompt{actor: actor, action: "standard:page", race: card.ID, cursor: int64(step.page)})
		if e != nil {
			return "", nil, e
		}
		buttons = append(buttons, discordgo.Button{Label: step.label, Style: discordgo.SecondaryButton, CustomID: id})
	}
	mode := usecase.RacingActive
	if s.mode != nil {
		mode, err = s.mode(ctx)
		if err != nil {
			return "", nil, err
		}
	}
	open := card.State == usecase.BettingOpen && !card.Cancelled && (mode == usecase.RacingActive || mode == usecase.RacingSuspended)
	if open && mode == usecase.RacingActive && (card.Standard != nil && len(card.Standard.Rules) > 0 || card.Standard == nil && len(view.Tickets) == 0) {
		id, e := s.flowToken(racingPrompt{actor: actor, action: "standard:buy", race: card.ID})
		if e != nil {
			return "", nil, e
		}
		buttons = append(buttons, discordgo.Button{Label: "購入", Style: discordgo.PrimaryButton, CustomID: id})
	}
	if open && len(view.Tickets) > 0 {
		id, e := s.flowToken(racingPrompt{actor: actor, action: "standard:all", race: card.ID})
		if e != nil {
			return "", nil, e
		}
		buttons = append(buttons, discordgo.Button{Label: "全取消", Style: discordgo.DangerButton, CustomID: id})
		options := make([]discordgo.SelectMenuOption, 0, usecase.RacingPageSize)
		for _, t := range rows[start:min(start+usecase.RacingPageSize, len(rows))] {
			options = append(options, discordgo.SelectMenuOption{Label: limitRacingOption(fmt.Sprintf("%s %s", standardName(string(t.Kind)), standardSelection(card, string(t.Kind), ticketSelection(t)))), Value: strconv.FormatInt(t.ID, 10), Description: fmt.Sprintf("券%d｜%d F$", t.ID, t.Stake)})
		}
		id, e = s.flowToken(racingPrompt{actor: actor, action: "standard:ticket", race: card.ID})
		if e != nil {
			return "", nil, e
		}
		if len(options) > 0 {
			components = append(components, discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{CustomID: id, Placeholder: "変更・取消する券", MaxValues: 1, Options: options}}})
		}
	}
	if len(buttons) > 0 {
		components = append(components, discordgo.ActionsRow{Components: buttons})
	}
	return b.String(), components, nil
}

func (s *RacingDiscord) standardFlow(ctx context.Context, p racingPrompt, value string) (string, []discordgo.MessageComponent, error) {
	reader, ok := s.reader.(racingManagementReader)
	if !ok {
		return "", nil, usecase.ErrFinanceState
	}
	view, err := reader.TicketManagement(ctx, p.actor.User, p.race)
	if err != nil {
		return "", nil, err
	}
	card := view.Card
	if p.action == "standard:page" {
		return s.standardManagement(ctx, p.actor, p.race, int(p.cursor))
	}
	if card.State != usecase.BettingOpen || card.Cancelled {
		return "", nil, usecase.ErrBettingClosed
	}
	mode := usecase.RacingActive
	if s.mode != nil {
		mode, err = s.mode(ctx)
		if err != nil {
			return "", nil, err
		}
	}
	if mode != usecase.RacingActive && mode != usecase.RacingSuspended {
		return "", nil, usecase.ErrFinanceState
	}
	switch p.action {
	case "standard:all":
		p.tickets = nil
		ids := make([]string, 0, len(view.Tickets))
		for _, t := range view.Tickets {
			p.tickets = append(p.tickets, t.ID)
			ids = append(ids, strconv.FormatInt(t.ID, 10))
		}
		if len(p.tickets) == 0 {
			return "", nil, usecase.ErrFinanceConflict
		}
		p.action = "standard:confirm-all"
		buttons, e := s.prompt(s.now(), p, "全券を取消")
		return fmt.Sprintf("%d券を全取消し、%d F$を返還します。\n対象券ID %s", len(p.tickets), view.Total, strings.Join(ids, ", ")), buttons, e
	case "standard:ticket":
		ticket, e := strconv.ParseInt(value, 10, 64)
		if e != nil {
			return "", nil, usecase.ErrInvalidBet
		}
		for _, t := range view.Tickets {
			if t.ID == ticket {
				p.ticket = t.ID
				p.kind = string(t.Kind)
				if p.kind == "" {
					p.kind = "win"
				}
				p.selection = append([]int(nil), ticketSelection(t)...)
				p.odds = t.OddsTenths
				p.amount = t.Stake
				p.oddsVersion = t.OddsVersion
				p.ruleVersion = t.RuleVersion
				options := []discordgo.SelectMenuOption{{Label: "取消", Value: "cancel"}}
				if mode == usecase.RacingActive {
					options = append(options, discordgo.SelectMenuOption{Label: "金額変更", Value: "change"})
				}
				p.action = "standard:ticket-action"
				id, e := s.flowToken(p)
				if e != nil {
					return "", nil, e
				}
				return fmt.Sprintf("券%d｜%s %s｜%d F$", t.ID, standardName(p.kind), standardSelection(card, p.kind, p.selection), t.Stake), []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{CustomID: id, Placeholder: "操作を選択", MaxValues: 1, Options: options}}}}, nil
			}
		}
		return "", nil, usecase.ErrFinanceConflict
	case "standard:ticket-action":
		if value == "cancel" {
			p.action = "standard:confirm-cancel"
			buttons, e := s.prompt(s.now(), p, "取消を確定")
			return fmt.Sprintf("券%d｜%s %s を取消し、%d F$を返還します。", p.ticket, standardName(p.kind), standardSelection(card, p.kind, p.selection), p.amount), buttons, e
		}
		if value != "change" || mode != usecase.RacingActive {
			return "", nil, usecase.ErrFinanceState
		}
		p.alias = "change"
		return s.standardStake(p, card)
	case "standard:buy":
		if mode != usecase.RacingActive || card.Standard == nil && len(view.Tickets) != 0 {
			return "", nil, usecase.ErrFinanceState
		}
		p.alias = "buy"
		p.kind, p.selection, p.amount = "", nil, 0
		return s.standardEditor(view, p)
	case "standard:kind":
		if mode != usecase.RacingActive {
			return "", nil, usecase.ErrFinanceState
		}
		valid := false
		if card.Standard != nil {
			for _, rule := range card.Standard.Rules {
				if string(rule.Kind) == value {
					valid = true
				}
			}
		}
		if !valid {
			return "", nil, usecase.ErrInvalidBet
		}
		p.kind = value
		return s.standardHorses(p, card)
	case "standard:horse":
		if mode != usecase.RacingActive {
			return "", nil, usecase.ErrFinanceState
		}
		number, e := strconv.Atoi(value)
		if e != nil {
			return "", nil, usecase.ErrInvalidBet
		}
		found := 0
		for _, entry := range card.Entries {
			if entry.Number == number {
				found = entry.HorseID
				break
			}
		}
		if found == 0 || slices.Contains(p.selection, found) {
			return "", nil, usecase.ErrInvalidBet
		}
		p.selection = append(p.selection, found)
		if len(p.selection) < racing.StandardKind(p.kind).SelectionSize() {
			return s.standardHorses(p, card)
		}
		p.selection = standardCanonicalSelection(p.kind, p.selection)
		return s.standardStake(p, card)
	case "standard:stake", "flow-submit:standard":
		if mode != usecase.RacingActive {
			return "", nil, usecase.ErrFinanceState
		}
		stake, e := strconv.ParseInt(value, 10, 64)
		if e != nil || !fgb.ValidStakeForLimit(stake, card.PurchaseLimit()) {
			return "", nil, usecase.ErrInvalidBet
		}
		return s.standardPreview(view, p, stake)
	}
	return "", nil, errRacingPrompt
}

func (s *RacingDiscord) standardHorses(p racingPrompt, card usecase.PublicRacingCard) (string, []discordgo.MessageComponent, error) {
	p.action = "standard:horse"
	id, err := s.flowToken(p)
	if err != nil {
		return "", nil, err
	}
	options := standardPrefixOptions(card, p.kind, p.selection, 0)
	if len(options) == 0 || len(options) > 25 {
		return "", nil, usecase.ErrFinanceState
	}
	label := "馬を選択"
	if racing.StandardKind(p.kind).Ordered() {
		label = fmt.Sprintf("%d着馬を選択", len(p.selection)+1)
	} else if p.kind == "quinella" {
		label = "2頭を選択（順不同）"
	} else if p.kind == "wide" || p.kind == "trio" {
		label = standardName(p.kind) + "｜" + standardUnorderedCondition(p.kind)
	} else if p.kind == "place" {
		places := frozenPlaceRanks(card)
		if places == 0 {
			return "", nil, usecase.ErrFinanceState
		}
		label = fmt.Sprintf("複勝（%d着以内）｜馬を選択", places)
	}
	return label, []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{CustomID: id, Placeholder: label, MaxValues: 1, Options: options}}}}, nil
}
func (s *RacingDiscord) standardStake(p racingPrompt, card usecase.PublicRacingCard) (string, []discordgo.MessageComponent, error) {
	p.action = "standard:stake"
	id, err := s.flowToken(p)
	if err != nil {
		return "", nil, err
	}
	p.action = "flow-modal:standard"
	modal, err := s.flowToken(p)
	if err != nil {
		return "", nil, err
	}
	message := "金額を選択または入力してください。金額変更は変更後の金額です。"
	if p.kind == "wide" || p.kind == "trio" {
		message = standardName(p.kind) + " " + standardSelection(card, p.kind, p.selection) + "｜" + standardUnorderedCondition(p.kind) + "。\n" + message
	}
	if p.kind == "exacta" {
		// 逆順の券も同時に持てるため、変更する金額の入力中も順序を残す。
		message = "馬単 " + standardSelection(card, p.kind, p.selection) + "｜" + exactaCondition + "\n" + message
	}
	return message, []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{CustomID: id, Placeholder: "金額", MaxValues: 1, Options: racingStakeOptions(card.PurchaseLimit())}}}, discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.Button{Label: "金額を入力", Style: discordgo.SecondaryButton, CustomID: racingModalOpenPrefix + modal}}}}, nil
}
func (s *RacingDiscord) standardPreview(view usecase.RacingTicketManagement, p racingPrompt, stake int64) (string, []discordgo.MessageComponent, error) {
	card := view.Card
	limit := card.PurchaseLimit()
	if !fgb.ValidStakeForLimit(stake, limit) {
		return "", nil, usecase.ErrInvalidBet
	}
	if p.kind == "" {
		p.kind = "win"
	}
	p.selection = standardCanonicalSelection(p.kind, p.selection)
	odds, model, version := standardPublicQuote(card, p.kind, p.selection)
	p.oddsVersion, p.ruleVersion = model, version
	old := int64(0)
	if odds == 0 || p.oddsVersion == "" || p.ruleVersion == "" {
		return "", nil, usecase.ErrFinanceState
	}
	for _, t := range view.Tickets {
		kind := string(t.Kind)
		if kind == "" {
			kind = "win"
		}
		if kind == p.kind && slices.Equal(ticketSelection(t), p.selection) {
			old = t.Stake
			if p.alias == "buy" {
				p.ticket = t.ID
			}
			if p.alias == "change" && p.ticket != t.ID {
				return "", nil, usecase.ErrFinanceConflict
			}
		}
	}
	if p.alias == "change" && (p.ticket == 0 || old == 0) {
		return "", nil, usecase.ErrFinanceConflict
	}
	total := stake
	if p.alias == "buy" {
		total += old
	}
	if total > limit || view.Total-old+total > limit {
		return "", nil, usecase.ErrInvalidBet
	}
	p.amount = stake
	// The expected ticket ID binds this previous amount to an immutable ticket.
	// Cursor is unused by confirmation tokens; zero also supports old tokens.
	p.cursor = old
	p.odds = odds
	p.action = "standard:confirm-" + p.alias
	message := fmt.Sprintf("**%sの確認**\n%s｜%s｜既存 %d F$｜入力 %d F$｜変更後 %d F$\n競走合計 %d / %s F$｜的中時払戻 %d F$（元本込み）", standardName(p.kind), standardSelection(card, p.kind, p.selection), racingOddsLabel(odds, limit == fgb.StandardStakeLimit), old, stake, total, view.Total-old+total, racingLimitLabel(limit), total*int64(odds)/10)
	if p.kind == "place" {
		places := frozenPlaceRanks(card)
		if places == 0 {
			return "", nil, usecase.ErrFinanceState
		}
		message += fmt.Sprintf("｜%d着以内", places)
	}
	if condition := standardUnorderedCondition(p.kind); condition != "" {
		message += "\n" + condition + "。"
		if old > 0 && p.alias == "buy" {
			if p.kind == "trio" {
				message += fmt.Sprintf("選ぶ順が違っても同じ買い目です。券%dを増額します。", p.ticket)
			} else {
				message += fmt.Sprintf("逆順でも同じ買い目です。券%dを増額します。", p.ticket)
			}
		}
	}
	if p.kind == "exacta" {
		message += "\n" + exactaCondition
		if old > 0 && p.alias == "buy" {
			message += fmt.Sprintf("同じ順の券%dを増額します。", p.ticket)
		}
	}
	buttons, err := s.prompt(s.now(), p, "確認して実行")
	return message, buttons, err
}

func (s *RacingDiscord) standardConfirm(ctx context.Context, p racingPrompt, req string) (string, []discordgo.MessageComponent, error) {
	finance, ok := s.finance.(racingStandardFinance)
	if !ok {
		return "", nil, usecase.ErrFinanceState
	}
	bet := usecase.FinanceBet{User: p.actor.User, RaceID: p.race, Interaction: req, Kind: racing.StandardKind(p.kind), Selection: p.selection, Stake: p.amount, ExpectedTicketID: p.ticket, ExpectedOddsTenths: p.odds, ExpectedOddsVersion: p.oddsVersion, ExpectedRuleVersion: p.ruleVersion}
	var err error
	var receipt usecase.FinanceBetReceipt
	var cancelled usecase.FinanceCancelReceipt
	switch p.action {
	case "standard:confirm-buy":
		receipt, err = finance.PurchaseStandard(ctx, bet)
	case "standard:confirm-change":
		receipt, err = finance.ChangeStandard(ctx, bet)
	case "standard:confirm-cancel":
		receipt, err = finance.CancelStandard(ctx, p.race, p.actor.User, req, p.ticket)
	case "standard:confirm-all":
		cancelled, err = finance.CancelAll(ctx, p.race, p.actor.User, req, p.tickets)
	default:
		return "", nil, errRacingPrompt
	}
	if err != nil {
		return "", nil, err
	}
	var view usecase.RacingTicketManagement
	readErr := usecase.ErrFinanceState
	if reader, ok := s.reader.(racingManagementReader); ok {
		view, readErr = reader.TicketManagement(ctx, p.actor.User, p.race)
	}
	completion := racingTicketCompletion(p, receipt.Ticket, view.Card)
	if p.action == "standard:confirm-all" {
		var returned int64
		for _, ticket := range cancelled.Tickets {
			returned += ticket.Stake
		}
		completion = fmt.Sprintf("**%d枚の馬券を取り消し、%d F$を返還しました。**", len(cancelled.Tickets), returned)
	}
	if readErr == nil {
		message, buttons, err := s.standardManagementView(ctx, p.actor, view, 1)
		if err == nil {
			return completion + "\n\n" + message, buttons, nil
		}
	}
	return completion + "\n最新一覧は /race tickets から確認してください。", nil, nil
}
