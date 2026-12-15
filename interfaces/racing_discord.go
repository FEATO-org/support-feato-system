package interfaces

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type racingDiscordReader interface {
	Next(context.Context) (usecase.PublicRacingCard, error)
	Schedule(context.Context) ([]usecase.PublicRacingCard, error)
	Card(context.Context, string) (usecase.PublicRacingCard, error)
	BetPreview(context.Context, string, string, int, int64) (usecase.RacingBetPreview, error)
	Account(context.Context, string) (usecase.FinanceAccount, error)
	Tickets(context.Context, string, int64) (usecase.RacingPage[usecase.RacingOwnTicket], error)
	Ledger(context.Context, string, int64) (usecase.RacingPage[usecase.RacingOwnLedger], error)
	Profile(context.Context, int, bool) (usecase.RacingProfile, error)
	RacingRanking(context.Context, bool) ([]usecase.RacingRank, error)
	FGRanking(context.Context, bool) ([]usecase.RacingRank, error)
	Weekly(context.Context, string) (usecase.RacingWeekly, error)
}

type racingDiscordFinance interface {
	Join(context.Context, string, string, string) error
	Leave(context.Context, string, string) error
	Purchase(context.Context, usecase.FinanceBet) (usecase.FinanceBetReceipt, error)
	Change(context.Context, usecase.FinanceBet) (usecase.FinanceBetReceipt, error)
	CancelConfirmedTicket(context.Context, string, string, string, int64) (usecase.FinanceBetReceipt, error)
	SetRankingConsent(context.Context, string, string, string) error
}

// RacingInteractionClient is the SDK boundary for interaction replies.
type RacingInteractionClient interface {
	Acknowledge(context.Context, *discordgo.Interaction, bool) error
	Edit(context.Context, *discordgo.Interaction, string, []discordgo.MessageComponent) error
}

type RacingCommandRegistrar interface {
	RegisterRacingCommand(context.Context, string, *discordgo.ApplicationCommand) error
}

type RacingDiscord struct {
	reader     racingDiscordReader
	finance    racingDiscordFinance
	guild      string
	mode       func(context.Context) (usecase.RacingMode, error)
	now        func() time.Time
	tokens     racingPromptRepository
	dmSettings interface {
		RacingDMSetting(context.Context, string) (bool, error)
		SetRacingDMSetting(context.Context, string, string, bool) error
	}
	RoleSync func(context.Context, string, string) error
}

func NewRacingDiscord(read racingDiscordReader, finance racingDiscordFinance, guild string) *RacingDiscord {
	return &RacingDiscord{reader: read, finance: finance, guild: guild, now: time.Now, tokens: &racingPromptStore{tokens: map[string]racingPrompt{}}}
}

func (s *RacingDiscord) SetModeReader(read func(context.Context) (usecase.RacingMode, error)) {
	s.mode = read
}

func (s *RacingDiscord) ready(ctx context.Context) error {
	if s.mode == nil {
		return nil
	}
	mode, err := s.mode(ctx)
	if err != nil {
		return err
	}
	if mode == usecase.RacingConfigured || mode == usecase.RacingUnconfigured {
		return usecase.ErrFinanceState
	}
	return nil
}

// SetPromptDB enables durable, cross-replica confirmation claims.
func (s *RacingDiscord) SetPromptDB(db *sql.DB) { s.tokens = &racingDBPromptStore{db: db} }

func (s *RacingDiscord) SetDMSettings(settings interface {
	RacingDMSetting(context.Context, string) (bool, error)
	SetRacingDMSetting(context.Context, string, string, bool) error
}) {
	s.dmSettings = settings
}

func (s *RacingDiscord) Register(ctx context.Context, client RacingCommandRegistrar) error {
	if s.guild == "" {
		return errors.New("racing command scope is missing")
	}
	for _, command := range RacingDiscordCommands() {
		if err := client.RegisterRacingCommand(ctx, s.guild, command); err != nil {
			return err
		}
	}
	return nil
}

type RacingDiscordSession struct {
	Session       *discordgo.Session
	ApplicationID string
}

func (s RacingDiscordSession) RegisterRacingCommand(ctx context.Context, guild string, c *discordgo.ApplicationCommand) error {
	_, err := s.Session.ApplicationCommandCreate(s.ApplicationID, guild, c, discordgo.WithContext(ctx))
	return err
}

func racingMentions() *discordgo.MessageAllowedMentions {
	return &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}}
}

func (s RacingDiscordSession) Acknowledge(ctx context.Context, i *discordgo.Interaction, private bool) error {
	var flags discordgo.MessageFlags
	if private {
		flags = discordgo.MessageFlagsEphemeral
	}
	return s.Session.InteractionRespond(i, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseDeferredChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Flags: flags, AllowedMentions: racingMentions()}}, discordgo.WithContext(ctx))
}

func (s RacingDiscordSession) Edit(ctx context.Context, i *discordgo.Interaction, msg string, buttons []discordgo.MessageComponent) error {
	empty := ""
	embeds := racingInteractionEmbeds(msg)
	_, err := s.Session.InteractionResponseEdit(i, &discordgo.WebhookEdit{Content: &empty, Embeds: &embeds, Components: &buttons, AllowedMentions: racingMentions()}, discordgo.WithContext(ctx))
	return err
}

func racingInteractionEmbeds(message string) []*discordgo.MessageEmbed {
	const embedLimit, totalLimit = 4000, 5900
	units := utf16.Encode([]rune(message))
	if len(units) > totalLimit {
		end := totalLimit - 1
		if units[end-1] >= 0xd800 && units[end-1] <= 0xdbff {
			end--
		}
		units = append(units[:end], '…')
	}
	if len(units) <= embedLimit {
		return []*discordgo.MessageEmbed{{Description: string(utf16.Decode(units))}}
	}
	split := embedLimit
	if units[split-1] >= 0xd800 && units[split-1] <= 0xdbff {
		split--
	}
	for i := split - 1; i > split-300; i-- {
		if units[i] == '\n' {
			split = i + 1
			break
		}
	}
	return []*discordgo.MessageEmbed{
		{Description: string(utf16.Decode(units[:split]))},
		{Description: string(utf16.Decode(units[split:]))},
	}
}

func racingSlash(name, description string, options ...*discordgo.ApplicationCommandOption) *discordgo.ApplicationCommandOption {
	return &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionSubCommand, Name: name, Description: description, Options: options}
}
func racingTextOption(name, description string, required bool, choices ...string) *discordgo.ApplicationCommandOption {
	option := &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionString, Name: name, Description: description, Required: required}
	for _, choice := range choices {
		option.Choices = append(option.Choices, &discordgo.ApplicationCommandOptionChoice{Name: choice, Value: choice})
	}
	return option
}
func racingIntOption(name, description string, required bool, min, max int) *discordgo.ApplicationCommandOption {
	floor := float64(min)
	return &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionInteger, Name: name, Description: description,
		Required: required, MinValue: &floor, MaxValue: float64(max)}
}

func RacingDiscordCommands() []*discordgo.ApplicationCommand {
	page := func() *discordgo.ApplicationCommandOption {
		return racingIntOption("page", "ページ番号", false, 1, 100)
	}
	id := func() *discordgo.ApplicationCommandOption {
		return racingIntOption("id", "表示対象のID", true, 1, 10000)
	}
	return []*discordgo.ApplicationCommand{
		{Name: "race", Description: "FEATO競馬", Type: discordgo.ChatApplicationCommand,
			Options: []*discordgo.ApplicationCommandOption{
				racingSlash("next", "次競走と発売状況"),
				racingSlash("course", "競馬場ガイド", racingCourseOption()),
				racingSlash("owners", "馬主一覧・検索", ownerSearchOption(), ownerPageOption()),
				racingSlash("owner", "馬主の戦績と現在の所有馬", id(), ownerPageOption()),
				racingSlash("pedigree", "現在の3代血統表と直接産駒（ID省略で一覧）",
					racingTextOption("id", "血統ID（P41 など）。馬IDと同時指定不可", false),
					racingIntOption("horse-id", "競走馬ID。血統IDと同時指定不可", false, 1, 10000)),
				racingSlash("schedule", "確定番組", page(), racingTextOption("week", "対象週の月曜日 YYYY-MM-DD（既定は今週）", false)),
				racingSlash("bet", "馬券を管理する", racingTextOption("action", "旧単勝操作", false, "buy", "change", "cancel"),
					racingIntOption("number", "馬番（購入・変更）", false, 1, 8), racingIntOption("stake", "金額 F$（10単位）", false, 10, 1000)),
				racingSlash("tickets", "自分の馬券", racingTextOption("race-id", "競走ID", false)),
				racingSlash("notifications", "馬券結果の本人DM設定", racingTextOption("action", "確認・有効・無効", true, "status", "on", "off")),
				racingSlash("horse", "競走馬の近走・脚質・条件別成績", id(),
					racingTextOption("race-id", "指定競走の発売時点で比較（JST月曜/枠、例：2026-12-07/01）", false),
					racingTextOption("period", "集計期間", false, horseAll, horseRecent)),
				racingSlash("trainer", "調教師の担当馬・条件別成績・ゲート実績", id(),
					racingTextOption("race-id", "指定競走の発売時点で比較（JST月曜/枠、例：2026-12-07/01）", false),
					racingTextOption("period", "集計期間", false, horseAll, horseRecent)),
				racingSlash("result", "確定結果", racingTextOption("race-id", "JST月曜と枠（YYYY-MM-DD/01）", true)),
				racingSlash("ranking", "通算勝率ランキング", racingTextOption("kind", "対象", true, "horse", "trainer"), page()),
			}},
		{Name: "fgb", Description: "Fドル試験運用", Type: discordgo.ChatApplicationCommand,
			Options: []*discordgo.ApplicationCommandOption{
				racingSlash("join", "参加と同意内容を確認する"), racingSlash("leave", "離脱を確認する"),
				racingSlash("balance", "自分の残高・債務・純資産"), racingSlash("history", "自分の台帳"),
				racingSlash("ranking", "ランキングと公開同意",
					racingTextOption("action", "表示・公開同意・公開撤回", true, "net", "roi", "opt-in", "opt-out"),
					racingTextOption("alias", "公開時の表示名（2〜24文字）", false), page()),
				racingSlash("report", "先週の集計", racingTextOption("scope", "表示範囲", true, "public", "self")),
			}},
	}
}

type racingActor struct{ Guild, Channel, User string }
type racingPrompt struct {
	actor                          racingActor
	expires                        time.Time
	action, race, alias            string
	horse, trainer, odds           int
	amount, ticket, cursor         int64
	interaction                    string
	kind, oddsVersion, ruleVersion string
	selection                      []int
	tickets                        []int64
}
type racingPromptRepository interface {
	add(racingPrompt, time.Time) (string, error)
	claim(string, racingActor, string, time.Time) (racingPrompt, error)
}

type racingPromptStore struct {
	mu     sync.Mutex
	tokens map[string]racingPrompt
}

var (
	errRacingPrompt      = errors.New("expired or invalid racing prompt")
	errRacingRaceChanged = errors.New("racing card changed")
)

const racingPromptPrefix = "sfs-racing:"

func (s *racingPromptStore) add(p racingPrompt, now time.Time) (string, error) {
	var random [18]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	id := racingPromptPrefix + base64.RawURLEncoding.EncodeToString(random[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.tokens) >= 2048 {
		for key, r := range s.tokens {
			if !now.Before(r.expires) {
				delete(s.tokens, key)
			}
		}
		if len(s.tokens) >= 2048 {
			return "", errRacingPrompt
		}
	}
	s.tokens[id] = p
	return id, nil
}

func (s *racingPromptStore) claim(id string, actor racingActor, req string, now time.Time) (racingPrompt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.tokens[id]
	if !ok || p.actor != actor || req == "" || !now.Before(p.expires) || (p.interaction != "" && p.interaction != req) {
		return racingPrompt{}, errRacingPrompt
	}
	p.interaction = req
	s.tokens[id] = p
	return p, nil
}

func (s *RacingDiscord) prompt(now time.Time, p racingPrompt, label string) ([]discordgo.MessageComponent, error) {
	p.expires = now.Add(2 * time.Minute)
	p.interaction = ""
	id, err := s.tokens.add(p, now)
	if err != nil {
		return nil, err
	}
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: label, Style: discordgo.PrimaryButton, CustomID: id},
	}}}, nil
}

type racingInvocation struct {
	root, name string
	options    map[string]*discordgo.ApplicationCommandInteractionDataOption
}

func (i racingInvocation) text(key string) string {
	o := i.options[key]
	if o != nil && o.Type == discordgo.ApplicationCommandOptionString {
		s, _ := o.Value.(string)
		return s
	}
	return ""
}
func (i racingInvocation) integer(key string) int {
	o := i.options[key]
	if o != nil && o.Type == discordgo.ApplicationCommandOptionInteger {
		n, _ := o.Value.(float64)
		if n >= 1 && n <= 10000 && float64(int(n)) == n {
			return int(n)
		}
	}
	return 0
}

func (s *RacingDiscord) Handle(ctx context.Context, client RacingInteractionClient, i *discordgo.InteractionCreate) (bool, error) {
	if i == nil || i.Interaction == nil {
		return false, nil
	}
	var call racingInvocation
	var custom, publicAction, publicRace, value string
	var modalOpen bool
	switch i.Type {
	case discordgo.InteractionApplicationCommand:
		d, ok := i.Data.(discordgo.ApplicationCommandInteractionData)
		if !ok || (d.Name != "race" && d.Name != "fgb") {
			return false, nil
		}
		call.root = d.Name
		if len(d.Options) == 1 && d.Options[0] != nil && d.Options[0].Type == discordgo.ApplicationCommandOptionSubCommand {
			call.name = d.Options[0].Name
			call.options = map[string]*discordgo.ApplicationCommandInteractionDataOption{}
			for _, option := range d.Options[0].Options {
				if option != nil {
					call.options[option.Name] = option
				}
			}
		}
	case discordgo.InteractionMessageComponent:
		d, ok := i.Data.(discordgo.MessageComponentInteractionData)
		if !ok {
			return false, nil
		}
		if strings.HasPrefix(d.CustomID, racingModalOpenPrefix) {
			custom = strings.TrimPrefix(d.CustomID, racingModalOpenPrefix)
			modalOpen = true
		} else if strings.HasPrefix(d.CustomID, racingPublicPrefix) {
			parts := strings.Split(strings.TrimPrefix(d.CustomID, racingPublicPrefix), ":")
			if len(parts) != 2 || !validRacingPublicRace(parts[1]) {
				return false, nil
			}
			publicAction, publicRace = parts[0], parts[1]
		} else if strings.HasPrefix(d.CustomID, racingPromptPrefix) {
			custom = d.CustomID
			if len(d.Values) == 1 {
				value = d.Values[0]
			}
		} else {
			return false, nil
		}
	case discordgo.InteractionModalSubmit:
		d, ok := i.Data.(discordgo.ModalSubmitInteractionData)
		if !ok || !strings.HasPrefix(d.CustomID, racingPromptPrefix) {
			return false, nil
		}
		custom = d.CustomID
		if len(d.Components) == 1 {
			if row, ok := d.Components[0].(*discordgo.ActionsRow); ok && len(row.Components) == 1 {
				if input, ok := row.Components[0].(*discordgo.TextInput); ok && input.CustomID == "stake" {
					value = input.Value
				}
			}
		}
	default:
		return false, nil
	}
	scopeOK := s.guild != "" && i.GuildID == s.guild && i.Member != nil && i.Member.User != nil && !i.Member.User.Bot && validRacingDiscordID(i.Member.User.ID)
	if id, action, ok := splitStandardEditorID(custom); ok {
		return true, s.handleStandardEditorInteraction(ctx, client, i.Interaction, id, action, value, modalOpen, scopeOK)
	}
	// Only private prompt buttons may update their source message. Claim the
	// token before acknowledging so expired or foreign clicks cannot overwrite it.
	if !modalOpen && custom != "" && i.Type == discordgo.InteractionMessageComponent &&
		i.Message != nil && i.Message.Flags&discordgo.MessageFlagsEphemeral != 0 {
		if d, ok := i.Data.(discordgo.MessageComponentInteractionData); ok && d.ComponentType == discordgo.ButtonComponent {
			if updater, ok := client.(racingUpdateClient); ok {
				return true, s.handlePrivatePromptButton(ctx, client, updater, i.Interaction, custom, value, scopeOK)
			}
		}
	}
	if modalOpen && scopeOK {
		actor := racingActor{i.GuildID, i.ChannelID, i.Member.User.ID}
		if opener, ok := client.(racingModalClient); ok {
			// A modal must be the initial interaction response. Bound the DB
			// claim and token creation so a slow database still leaves time
			// for an ephemeral error acknowledgement.
			modalCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
			defer cancel()
			var p racingPrompt
			err := s.ready(modalCtx)
			dbStore, durable := s.tokens.(*racingDBPromptStore)
			if err == nil && durable {
				p, err = dbStore.claimContext(modalCtx, custom, actor, i.ID, s.now())
			} else if err == nil {
				p, err = s.tokens.claim(custom, actor, i.ID, s.now())
			}
			if err == nil && strings.HasPrefix(p.action, "flow-modal:") {
				p.action = "flow-submit:" + strings.TrimPrefix(p.action, "flow-modal:")
				p.interaction = ""
				p.expires = s.now().Add(2 * time.Minute)
				var id string
				var e error
				if durable {
					id, e = dbStore.addContext(modalCtx, p, s.now())
				} else {
					id, e = s.tokens.add(p, s.now())
				}
				if e == nil && modalCtx.Err() == nil {
					return true, opener.OpenRacingStakeModal(ctx, i.Interaction, id)
				}
				err = e
				if err == nil {
					err = modalCtx.Err()
				}
			}
			if err == nil {
				err = errRacingPrompt
			}
			if e := client.Acknowledge(ctx, i.Interaction, true); e != nil {
				return true, e
			}
			return true, client.Edit(ctx, i.Interaction, racingError(err, call), nil)
		}
	}
	if err := client.Acknowledge(ctx, i.Interaction, true); err != nil {
		return true, err
	}
	var result string
	var buttons []discordgo.MessageComponent
	var err error
	if scopeOK {
		if err := s.ready(ctx); err != nil {
			if call.root == "race" && call.name == "pedigree" && errors.Is(err, usecase.ErrFinanceState) {
				return true, client.Edit(ctx, i.Interaction, "競馬は初期設定中です。血統情報は初週番組の準備後に表示します。", nil)
			}
			if call.root == "race" && (call.name == "owner" || call.name == "owners") && errors.Is(err, usecase.ErrFinanceState) {
				return true, client.Edit(ctx, i.Interaction, "競馬は初期設定中です。馬主情報は初週番組の準備後に表示します。", nil)
			}
			return true, client.Edit(ctx, i.Interaction, "競馬の準備状況を確認できません。運用状況をご確認ください。", nil)
		}
		actor := racingActor{i.GuildID, i.ChannelID, i.Member.User.ID}
		if publicAction != "" {
			result, buttons, err = s.handlePublic(ctx, publicAction, publicRace, actor)
		} else if custom != "" {
			result, buttons, err = s.handlePrompt(ctx, custom, actor, i.ID, value)
		} else if call.root == "race" && call.name == "notifications" {
			result, err = s.racingDMSettingsCommand(ctx, call, actor, i.ID)
		} else {
			result, buttons, err = s.handleCommand(ctx, call, actor)
		}
	} else {
		result = "このサーバーでは利用できません。"
	}
	if err != nil {
		result, buttons = racingError(err, call), nil
	}
	return true, client.Edit(ctx, i.Interaction, result, buttons)
}

func validRacingDiscordID(s string) bool {
	value, err := strconv.ParseUint(s, 10, 64)
	return err == nil && value != 0 && strconv.FormatUint(value, 10) == s
}

func limitRacingText(s string) string {
	encoded := utf16.Encode([]rune(s))
	if len(encoded) <= 1990 {
		return s
	}
	if encoded[1988] >= 0xd800 && encoded[1988] <= 0xdbff {
		return string(utf16.Decode(encoded[:1988])) + "…"
	}
	return string(utf16.Decode(encoded[:1989])) + "…"
}

func racingError(err error, call racingInvocation) string {
	switch {
	case errors.Is(err, errRacingPrompt):
		return "この確認は期限切れ、操作済み、または本人のものではありません。コマンドから開き直してください。"
	case errors.Is(err, usecase.ErrParticipation):
		return "参加と同意が必要です。入力と /fgb join を確認してください。"
	case errors.Is(err, usecase.ErrInsufficientFunds):
		return "利用可能な残高が足りません。"
	case errors.Is(err, errRacingRaceChanged):
		return "受付対象の競走が切り替わりました。/race next から確認し直してください。"
	case errors.Is(err, usecase.ErrRacingCancelled):
		return "この競走は中止です。"
	case errors.Is(err, usecase.ErrRacingUnopened):
		return "この競走はまだ発売していません。"
	case errors.Is(err, usecase.ErrRacingOpeningUnknown):
		return "発売時刻を確認できないため、この競走の時点比較はできません。"
	case errors.Is(err, usecase.ErrBettingClosed):
		return "この競走は締切済みです。/race next を確認してください。"
	case errors.Is(err, usecase.ErrFinanceConflict):
		return "既存の券や表示内容が変わったか、指定の公開名が使用中です。操作を開き直してください。"
	case errors.Is(err, usecase.ErrInvalidBet):
		return "馬番・金額・操作を確認してください。金額は競走の購入上限以内で、10単位です。"
	case errors.Is(err, usecase.ErrFinanceState):
		return "指定の操作、競走ID、または開催状態を確認してください。"
	case errors.Is(err, usecase.ErrFinanceMissing):
		switch call.root + "/" + call.name {
		case "fgb/balance", "fgb/history", "fgb/report", "race/tickets":
			return "FGB口座がありません。/fgb join から参加できます。"
		case "race/next", "race/schedule":
			return "参照できる番組はまだありません。"
		default:
			return "指定した競走・馬券・記録が見つかりません。"
		}
	default:
		return "現在データを取得できません。しばらくしてからもう一度お試しください。"
	}
}

func (s *RacingDiscord) handlePrompt(ctx context.Context, custom string, actor racingActor, req, value string) (string, []discordgo.MessageComponent, error) {
	p, err := s.tokens.claim(custom, actor, req, s.now())
	if err != nil {
		return "", nil, err
	}
	return s.handleClaimedPrompt(ctx, p, req, value)
}

func (s *RacingDiscord) handleClaimedPrompt(ctx context.Context, p racingPrompt, req, value string) (string, []discordgo.MessageComponent, error) {
	actor := p.actor
	var err error
	if strings.HasPrefix(p.action, "course:") {
		return s.handleCoursePrompt(ctx, p, value)
	}
	if strings.HasPrefix(p.action, "horse:") {
		return s.showHorse(ctx, p)
	}
	if strings.HasPrefix(p.action, "trainer:") {
		return s.showTrainer(ctx, p)
	}
	if strings.HasPrefix(p.action, "pedigree:") {
		return s.pedigreePrompt(ctx, p, value)
	}
	if strings.HasPrefix(p.action, "owner:") {
		return s.ownerPrompt(ctx, p, value)
	}
	if strings.HasPrefix(p.action, "page:") {
		return s.handlePagePrompt(ctx, p)
	}
	if strings.HasPrefix(p.action, "standard:confirm-") {
		return s.standardConfirm(ctx, p, req)
	}
	if strings.HasPrefix(p.action, "standard:") || p.action == "flow-submit:standard" {
		return s.standardFlow(ctx, p, value)
	}
	if strings.HasPrefix(p.action, "flow-") {
		return s.handleBetFlow(ctx, p, value)
	}
	bet := usecase.FinanceBet{User: actor.User, RaceID: p.race, Interaction: req, HorseID: p.horse, Stake: p.amount, ExpectedTicketID: p.ticket, ExpectedOddsTenths: p.odds}
	var receipt usecase.FinanceBetReceipt
	switch p.action {
	case "join":
		err = s.finance.Join(ctx, actor.User, req, usecase.FGBConsentVersion)
		return "FGBに参加しました。", nil, err
	case "leave":
		err = s.finance.Leave(ctx, actor.User, req)
		message := "FGBから離脱しました。既発券は精算され、残高・債務・履歴は保持されます。"
		if err == nil && s.RoleSync != nil {
			if syncErr := s.RoleSync(ctx, actor.Guild, actor.User); syncErr != nil && !errors.Is(syncErr, ErrRacingDiscordMemberMissing) {
				message += "\nDiscordロールは更新できませんでした。口座の離脱は完了しています。"
			}
		}
		return message, nil, err
	case "ranking":
		err = s.finance.SetRankingConsent(ctx, actor.User, req, p.alias)
		if p.alias == "" {
			return "ランキング公開同意を撤回しました。", nil, err
		}
		return "ランキングの公開に同意しました。", nil, err
	case "buy":
		receipt, err = s.finance.Purchase(ctx, bet)
	case "change":
		receipt, err = s.finance.Change(ctx, bet)
	case "cancel":
		receipt, err = s.finance.CancelConfirmedTicket(ctx, p.race, actor.User, req, p.ticket)
	case "tickets", "history":
		return s.renderPrivatePage(ctx, p.action, actor, p.cursor)
	default:
		return "", nil, errRacingPrompt
	}
	if err != nil {
		if errors.Is(err, usecase.ErrBettingClosed) || errors.Is(err, usecase.ErrFinanceMissing) {
			if next, readErr := s.reader.Next(ctx); readErr == nil && next.ID != p.race {
				return "", nil, errRacingRaceChanged
			}
		}
		return "", nil, err
	}
	card, _ := s.reader.Card(ctx, p.race)
	return racingTicketCompletion(p, receipt.Ticket, card), nil, nil
}
