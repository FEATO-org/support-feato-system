package interfaces

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type RacingAdminStore interface {
	RacingSettings(context.Context) (usecase.RacingSettings, error)
	SaveRacingSettings(context.Context, usecase.RacingSettings, usecase.RacingAdminActor) error
	PreviewRacingActivation(context.Context) (usecase.RacingActivation, error)
	ConfirmRacingActivation(context.Context, usecase.RacingActivation, usecase.RacingAdminActor) error
	SetRacingSuspended(context.Context, bool, usecase.RacingAdminActor) error
}
type racingAdminQueue interface {
	Enqueue(context.Context, usecase.RacingAdminJob) error
}
type racingAdminJobReader interface {
	RecentAdminJobs(context.Context, string) ([]usecase.RacingAdminJob, error)
}

// RacingAdminValidateSettings must verify the selected Discord channel and role,
// including the bot's permissions and role hierarchy, immediately before saving.
type RacingAdminValidateSettings func(context.Context, usecase.RacingSettings) error

type racingAdminPrompt struct {
	Standard                     usecase.StandardAdminPlan
	Action                       string
	Settings                     usecase.RacingSettings
	Activation                   usecase.RacingActivation
	Correction                   usecase.FinanceCorrection
	RaceID, Reason               string
	TipsMode                     string
	DMUser                       string
	DeliveryKey, DeliveryMessage string
	DeliveryAbsent               bool
	PNLEnabled                   bool
}
type racingAdminConfirmations interface {
	SaveAdminConfirmation(context.Context, usecase.RacingAdminConfirmation) error
	ClaimAdminConfirmation(context.Context, string, string, string, string, string) (string, error)
}
type RacingAdminDiscord struct {
	ownerPrompts ownerPromptCache
	store        RacingAdminStore
	jobs         racingAdminQueue
	jobReader    racingAdminJobReader
	operations   *usecase.RacingOperations
	allowed      map[string]bool
	validate     RacingAdminValidateSettings
	finance      *usecase.RacingFinance
	delivery     interface {
		AdminDeliverySummary(context.Context) (string, error)
		RetryAs(context.Context, string, string, bool, usecase.RacingAdminActor) error
	}
}

func (a *RacingAdminDiscord) SetFinance(finance *usecase.RacingFinance) { a.finance = finance }
func (a *RacingAdminDiscord) SetDeliveryDiagnostics(delivery interface {
	AdminDeliverySummary(context.Context) (string, error)
	RetryAs(context.Context, string, string, bool, usecase.RacingAdminActor) error
}) {
	a.delivery = delivery
}

func NewRacingAdminDiscord(store RacingAdminStore, jobs racingAdminQueue, reader racingAdminJobReader, operations *usecase.RacingOperations, guilds []string, validate RacingAdminValidateSettings) *RacingAdminDiscord {
	a := &RacingAdminDiscord{store: store, jobs: jobs, jobReader: reader, operations: operations, allowed: map[string]bool{}, validate: validate}
	for _, g := range guilds {
		if g != "" {
			a.allowed[g] = true
		}
	}
	return a
}
func RacingAdminCommand() *discordgo.ApplicationCommand {
	permissions := int64(discordgo.PermissionAdministrator)
	dm := false
	channel := &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionChannel, Name: "channel", Description: "通知チャンネル", Required: true, ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}}
	role := &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionRole, Name: "role", Description: "負け犬ロール", Required: true}
	boolean := func(n, d string) *discordgo.ApplicationCommandOption {
		return &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionBoolean, Name: n, Description: d, Required: true}
	}
	return &discordgo.ApplicationCommand{Name: "race-admin", Description: "競馬運用管理", Type: discordgo.ChatApplicationCommand, DefaultMemberPermissions: &permissions, DMPermission: &dm, Options: []*discordgo.ApplicationCommandOption{
		racingSlash("setup", "導入と通知設定", channel, role, boolean("notifications", "通知を有効にする"), boolean("role-sync", "ロール同期を有効にする")),
		racingOwnerAdminOption(),
		racingSlash("standard", "通常馬券基盤の発売設定", racingTextOption("action", "操作", true, "status", "enable", "disable")),
		racingSlash("status", "運用状況とジョブ"), racingSlash("init", "マスターを初期化または採用", racingTextOption("seed", "再現用の整数（省略時は乱数）", false)),
		racingSlash("schedule", "初週番組を作成または採用", racingTextOption("week", "月曜日 YYYY-MM-DD（省略時は開始候補週）", false)),
		racingSlash("activate", "開催開始を確認"), racingSlash("suspend", "受付停止"), racingSlash("resume", "受付再開"), racingSlash("audit", "金融整合性を確認"),
		racingSlash("reconcile", "安全な再照合を実行"), racingSlash("delivery", "配送状況を確認"),
		racingSlash("delivery-retry", "失敗した配送を照合し再試行", racingTextOption("job", "配送ジョブキー", true), racingTextOption("message-id", "送信済みと確認したメッセージID", false), &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionBoolean, Name: "confirmed-absent", Description: "送信がないと確認済み", Required: false}),
		racingSlash("pnl", "競走別収支の公開設定", boolean("enabled", "事前告知後に有効化")),
		racingSlash("result-dm", "馬券結果DMの全体設定", boolean("enabled", "本人DMを有効にする")),
		racingSlash("dm-retry", "照合済みの本人DMを再試行", racingTextOption("race-id", "競走ID", true), &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionUser, Name: "user", Description: "通知先の本人", Required: true}, racingTextOption("message-id", "送信済みと確認したメッセージID", false), &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionBoolean, Name: "confirmed-absent", Description: "送信がないと確認済み", Required: false}),
		racingSlash("tips", "毎朝09:00の予想Tipsの設定・状態", racingTextOption("mode", "投稿方法（省略で状態表示）", false, usecase.TipsSequential, usecase.TipsRandom, usecase.TipsOff)),
		racingSlash("report", "指定週の試験集計", racingTextOption("week", "月曜日 YYYY-MM-DD", true)),
		racingSlash("cancel-race", "競走の中止を確認", racingTextOption("race-id", "競走ID YYYY-MM-DD/01", true), racingTextOption("reason", "中止理由", true)),
		racingSlash("correct", "監査付き金融訂正を確認", &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionUser, Name: "user", Description: "対象利用者", Required: true},
			&discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionInteger, Name: "available", Description: "残高の増減", Required: true},
			&discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionInteger, Name: "debt", Description: "債務の増減", Required: true}, racingTextOption("reason", "訂正理由", true)),
	}}
}

const adminPromptPrefix = "sfs-racing-admin:"

func (a *RacingAdminDiscord) prompt(ctx context.Context, actor racingActor, p racingAdminPrompt) ([]discordgo.MessageComponent, error) {
	store, ok := a.jobReader.(racingAdminConfirmations)
	if !ok {
		return nil, errors.New("confirmation store unavailable")
	}
	var b [18]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, err
	}
	token := base64.RawURLEncoding.EncodeToString(b[:])
	payload, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	if err = store.SaveAdminConfirmation(ctx, usecase.RacingAdminConfirmation{Token: token, GuildID: actor.Guild, ChannelID: actor.Channel, ActorID: actor.User, Payload: string(payload)}); err != nil {
		return nil, err
	}
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.Button{Label: "確認して実行", Style: discordgo.PrimaryButton, CustomID: adminPromptPrefix + token}}}}, nil
}
func (a *RacingAdminDiscord) Handle(ctx context.Context, c RacingInteractionClient, event *discordgo.InteractionCreate) (bool, error) {
	if event == nil || event.Interaction == nil {
		return false, nil
	}
	i := event.Interaction
	var sub *discordgo.ApplicationCommandInteractionDataOption
	var custom string
	switch i.Type {
	case discordgo.InteractionApplicationCommand:
		d, ok := i.Data.(discordgo.ApplicationCommandInteractionData)
		if !ok || d.Name != "race-admin" {
			return false, nil
		}
		if len(d.Options) == 1 {
			sub = d.Options[0]
		}
	case discordgo.InteractionMessageComponent:
		d, ok := i.Data.(discordgo.MessageComponentInteractionData)
		if !ok || !strings.HasPrefix(d.CustomID, adminPromptPrefix) {
			return false, nil
		}
		custom = d.CustomID
	default:
		return false, nil
	}
	if err := c.Acknowledge(ctx, i, true); err != nil {
		return true, err
	}
	msg := "この操作は利用できません。"
	var buttons []discordgo.MessageComponent
	if i.Member == nil || i.Member.User == nil || i.Member.User.Bot || !validRacingDiscordID(i.Member.User.ID) || !a.allowed[i.GuildID] || i.Member.Permissions&discordgo.PermissionAdministrator == 0 {
		return true, c.Edit(ctx, i, msg, nil)
	}
	actor := racingActor{Guild: i.GuildID, Channel: i.ChannelID, User: i.Member.User.ID}
	admin := usecase.RacingAdminActor{GuildID: actor.Guild, UserID: actor.User, InteractionID: i.ID}
	settings, err := a.store.RacingSettings(ctx)
	if err != nil {
		return true, c.Edit(ctx, i, "運用データベースを確認できません。", nil)
	}
	if settings.GuildID != "" && settings.GuildID != actor.Guild {
		return true, c.Edit(ctx, i, msg, nil)
	}
	if strings.HasPrefix(custom, ownerPromptPrefix) || sub != nil && sub.Type == discordgo.ApplicationCommandOptionSubCommand && sub.Name == "owner" {
		if settings.GuildID != actor.Guild {
			return true, c.Edit(ctx, i, "先に /race-admin setup を実行してください。", nil)
		}
		msg, buttons, err = a.ownerAdmin(ctx, sub, custom, actor, admin)
		if err != nil {
			return true, c.Edit(ctx, i, ownerError(err), nil)
		}
		return true, c.Edit(ctx, i, msg, buttons)
	}
	if custom != "" {
		store, ok := a.jobReader.(racingAdminConfirmations)
		if !ok {
			return true, c.Edit(ctx, i, "確認を取得できません。", nil)
		}
		raw, claimErr := store.ClaimAdminConfirmation(ctx, strings.TrimPrefix(custom, adminPromptPrefix), actor.Guild, actor.Channel, actor.User, i.ID)
		var p racingAdminPrompt
		if claimErr != nil || json.Unmarshal([]byte(raw), &p) != nil {
			return true, c.Edit(ctx, i, "確認の期限が切れました。コマンドからやり直してください。", nil)
		}
		switch p.Action {
		case "standard":
			service, ok := a.store.(standardAdminStore)
			if !ok {
				err = usecase.ErrFinanceState
			} else {
				var result usecase.StandardAdminPlan
				result, err = service.ApplyStandardAdmin(ctx, p.Standard, admin)
				if err == nil {
					return true, c.Edit(ctx, i, "設定を確定しました。\n"+standardAdminText(result), nil)
				}
			}
		case "setup":
			if a.validate == nil {
				err = errors.New("settings validation unavailable")
			} else if err = a.validate(ctx, p.Settings); err == nil {
				err = a.store.SaveRacingSettings(ctx, p.Settings, admin)
			}
		case "activate":
			err = a.store.ConfirmRacingActivation(ctx, p.Activation, admin)
		case "correct":
			if a.finance == nil {
				err = errors.New("finance unavailable")
			} else {
				p.Correction.Actor, p.Correction.Request = actor.User, i.ID
				err = a.finance.Correct(ctx, p.Correction)
			}
		case "cancel-race":
			if a.finance == nil {
				err = errors.New("finance unavailable")
			} else {
				_, err = a.finance.CancelRaceAs(ctx, p.RaceID, p.Reason, admin)
			}
		case "delivery-retry":
			if a.delivery == nil {
				err = errors.New("delivery diagnostics unavailable")
			} else {
				err = a.delivery.RetryAs(ctx, p.DeliveryKey, p.DeliveryMessage, p.DeliveryAbsent, admin)
			}
		case "pnl", "pnl-counts":
			// 旧版の確認ボタンでは個人別の購入枚数を公開しない。停止は旧版でも受け付ける。
			if p.PNLEnabled != (p.Action == "pnl-counts") {
				return true, c.Edit(ctx, i, "公開項目が変更されました。/race-admin pnl から再確認してください。", nil)
			}
			settings, ok := a.store.(interface {
				SetRacingPNLEnabled(context.Context, bool, usecase.RacingAdminActor) error
			})
			if !ok {
				err = errors.New("pnl settings unavailable")
			} else {
				err = settings.SetRacingPNLEnabled(ctx, p.PNLEnabled, admin)
			}
		case "result-dm":
			settings, ok := a.store.(interface {
				SetRacingDMEnabled(context.Context, bool, usecase.RacingAdminActor) error
			})
			if !ok {
				err = errors.New("dm settings unavailable")
			} else {
				err = settings.SetRacingDMEnabled(ctx, p.PNLEnabled, admin)
			}
		case "tips":
			tips, ok := a.store.(racingTipsAdmin)
			if !ok || !usecase.ValidTipMode(p.TipsMode) || settings.GuildID != admin.GuildID {
				err = usecase.ErrFinanceState
			} else {
				err = tips.SetRacingTips(ctx, p.TipsMode, admin)
				if err == nil {
					return true, c.Edit(ctx, i, racingTipsChange(p.TipsMode, true), nil)
				}
			}
		case "dm-retry":
			delivery, ok := a.delivery.(interface {
				RetryDMAs(context.Context, string, string, string, bool, usecase.RacingAdminActor) error
			})
			if !ok {
				err = errors.New("dm retry unavailable")
			} else {
				err = delivery.RetryDMAs(ctx, p.RaceID, p.DMUser, p.DeliveryMessage, p.DeliveryAbsent, admin)
			}
		default:
			err = errors.New("unknown confirmation")
		}
		if err == nil {
			msg = "設定を確定しました。"
		} else {
			msg = "確定できませんでした。設定や開始対象を確認し、もう一度お試しください。"
		}
		return true, c.Edit(ctx, i, msg, nil)
	}
	if sub == nil || sub.Type != discordgo.ApplicationCommandOptionSubCommand {
		return true, c.Edit(ctx, i, msg, nil)
	}
	opts := map[string]*discordgo.ApplicationCommandInteractionDataOption{}
	for _, o := range sub.Options {
		if o != nil {
			opts[o.Name] = o
		}
	}
	if sub.Name == "status" && settings.GuildID == "" {
		return true, c.Edit(ctx, i, "未設定です。/race-admin setup から導入先を確認してください。", nil)
	}
	if sub.Name != "setup" && settings.GuildID != actor.Guild {
		return true, c.Edit(ctx, i, "先に /race-admin setup を実行してください。", nil)
	}
	switch sub.Name {
	case "standard":
		service, ok := a.store.(standardAdminStore)
		option := opts["action"]
		if !ok || option == nil {
			break
		}
		action, ok := option.Value.(string)
		if !ok {
			break
		}
		var plan usecase.StandardAdminPlan
		plan, err = service.PreviewStandardAdmin(ctx, actor.Guild, action)
		if errors.Is(err, usecase.ErrNoApprovedStandardProfile) {
			return true, c.Edit(ctx, i, "正式採用済みの標準profileがありません。発売設定は変更されません。", nil)
		}
		if err != nil {
			break
		}
		msg = standardAdminText(plan)
		if action != "status" {
			buttons, err = a.prompt(ctx, actor, racingAdminPrompt{Action: "standard", Standard: plan})
		}
	case "dm-retry":
		race, user := opts["race-id"], opts["user"]
		if race == nil || user == nil {
			break
		}
		raceID, raceOK := race.Value.(string)
		userID, userOK := user.Value.(string)
		if !raceOK || !userOK || !validRacingPublicRace(raceID) || !validRacingDiscordID(userID) {
			break
		}
		message, absent := "", false
		if opt := opts["message-id"]; opt != nil {
			message, _ = opt.Value.(string)
		}
		if opt := opts["confirmed-absent"]; opt != nil {
			absent, _ = opt.Value.(bool)
		}
		if message != "" && !validRacingDiscordID(message) || message != "" && absent {
			break
		}
		msg = "本人DMの送信状態を照合済みとして再試行します。"
		buttons, err = a.prompt(ctx, actor, racingAdminPrompt{Action: "dm-retry", RaceID: raceID, DMUser: userID, DeliveryMessage: message, DeliveryAbsent: absent})
	case "result-dm":
		option := opts["enabled"]
		if option == nil {
			break
		}
		enabled, ok := option.Value.(bool)
		if !ok {
			break
		}
		msg = fmt.Sprintf("本人DMの全体設定を %t に変更します。", enabled)
		buttons, err = a.prompt(ctx, actor, racingAdminPrompt{Action: "result-dm", PNLEnabled: enabled})
	case "pnl":
		option := opts["enabled"]
		if option == nil {
			break
		}
		enabled, ok := option.Value.(bool)
		if !ok {
			break
		}
		action := "pnl"
		msg = "競走別収支の公開を停止します。"
		if enabled {
			action = "pnl-counts"
			msg = "競走別収支を公開します。表示名・純収支・購入者数・総購入枚数に加え、複数券対応の競走では各購入者の確定購入枚数も掲載します。事前告知を済ませてから確定してください。追加項目は初回確認後に発売した競走から適用します。"
		}
		buttons, err = a.prompt(ctx, actor, racingAdminPrompt{Action: action, PNLEnabled: enabled})
	case "setup":
		ch, role, n, s := opts["channel"], opts["role"], opts["notifications"], opts["role-sync"]
		if ch == nil || role == nil || n == nil || s == nil {
			break
		}
		channel, cok := ch.Value.(string)
		rid, rok := role.Value.(string)
		notifications, nok := n.Value.(bool)
		syncRole, sok := s.Value.(bool)
		if !cok || !rok || !nok || !sok || !validRacingDiscordID(channel) || !validRacingDiscordID(rid) || rid == actor.Guild {
			break
		}
		next := settings
		next.GuildID = actor.Guild
		next.ChannelID = channel
		next.RoleID = rid
		next.Notifications = notifications
		next.RoleSync = syncRole
		if a.validate == nil || a.validate(ctx, next) != nil {
			msg = "通知先またはロールの権限を確認できません。"
			break
		}
		msg = fmt.Sprintf("このサーバーに設定します。通知先 <#%s>、ロール <@&%s>、通知 %t、ロール同期 %t。", channel, rid, notifications, syncRole)
		if settings.GuildID == "" {
			msg += "\n既存の開催データを採用する場合、受付停止状態で引き継ぎます。状態を確認してから再開してください。"
		}
		buttons, err = a.prompt(ctx, actor, racingAdminPrompt{Action: "setup", Settings: next})
	case "status":
		status, e := a.operations.Status(ctx)
		if e != nil {
			err = e
			break
		}
		msg = fmt.Sprintf("状態: %s、開始週: %s、初回枠: %02d、次競走: %s。通知: %t、ロール同期: %t。", status.Mode, status.FirstWeek, status.FirstSlot, status.NextRaceID, settings.Notifications, settings.RoleSync)
		if status.FaultReason != "" {
			msg += "\n停止理由: " + status.FaultReason
		}
		if tips, ok := a.store.(racingTipsAdmin); ok {
			if current, tipsErr := tips.RacingTipsStatus(ctx, actor.Guild); tipsErr == nil {
				msg += fmt.Sprintf("\nTips: %s（本日 %s）", current.Mode, current.Today)
			}
		}
		if a.jobReader != nil {
			jobs, e := a.jobReader.RecentAdminJobs(ctx, actor.Guild)
			if e != nil {
				err = e
				break
			}
			for _, j := range jobs {
				msg += fmt.Sprintf("\n%s %s %s: %s", j.Kind, j.Subject, j.Status, j.Result)
			}
		}
	case "tips":
		tips, ok := a.store.(racingTipsAdmin)
		if !ok {
			break
		}
		if len(sub.Options) == 0 {
			var status usecase.RacingTipStatus
			status, err = tips.RacingTipsStatus(ctx, actor.Guild)
			if err == nil {
				msg = racingTipsStatusText(status)
			}
			break
		}
		option := opts["mode"]
		if len(sub.Options) != 1 || option == nil || option.Type != discordgo.ApplicationCommandOptionString {
			break
		}
		mode, ok := option.Value.(string)
		if !ok || !usecase.ValidTipMode(mode) {
			break
		}
		msg = racingTipsChange(mode, false)
		buttons, err = a.prompt(ctx, actor, racingAdminPrompt{Action: "tips", TipsMode: mode})
	case "init", "schedule", "audit", "reconcile", "report":
		subject := ""
		if sub.Name == "schedule" || sub.Name == "report" {
			if o := opts["week"]; o != nil {
				subject, _ = o.Value.(string)
			}
		}
		if sub.Name == "schedule" && subject == "" {
			preview, previewErr := a.store.PreviewRacingActivation(ctx)
			if previewErr != nil && !errors.Is(previewErr, usecase.ErrFinanceMissing) {
				err = previewErr
				break
			}
			subject = preview.Week
		}
		if a.jobs == nil {
			err = errors.New("job worker unavailable")
			break
		}
		job := usecase.RacingAdminJob{InteractionID: i.ID, GuildID: actor.Guild, ActorID: actor.User, Kind: sub.Name, Subject: subject}
		if option := opts["seed"]; sub.Name == "init" && option != nil {
			raw, ok := option.Value.(string)
			seed, parseErr := strconv.ParseInt(raw, 10, 64)
			if !ok || parseErr != nil {
				msg = "シードを指定する場合は整数を入力してください。"
				break
			}
			job.Seed, job.SeedProvided = seed, true
		}
		err = a.jobs.Enqueue(ctx, job)
		msg = "ジョブを受け付けました。/race-admin status で確認できます。"
	case "activate":
		if lookup, ok := a.jobReader.(interface {
			AdminJob(context.Context, string) (usecase.RacingAdminJob, bool, error)
		}); ok {
			previous, found, lookupErr := lookup.AdminJob(ctx, i.ID)
			if lookupErr != nil {
				err = lookupErr
				break
			}
			if found {
				if previous.GuildID != actor.Guild || previous.ActorID != actor.User || previous.Kind != "schedule" {
					err = errors.New("administrative interaction conflict")
					break
				}
				msg = fmt.Sprintf("開始候補週 %s の番組準備: %s。/race-admin status を確認し、/race-admin activate を再実行してください。", previous.Subject, previous.Status)
				break
			}
		}
		var preview usecase.RacingActivation
		preview, err = a.store.PreviewRacingActivation(ctx)
		if errors.Is(err, usecase.ErrFinanceMissing) && preview.Week != "" {
			if a.jobs == nil {
				err = errors.New("job worker unavailable")
				break
			}
			err = a.jobs.Enqueue(ctx, usecase.RacingAdminJob{InteractionID: i.ID, GuildID: actor.Guild, ActorID: actor.User, Kind: "schedule", Subject: preview.Week})
			if err != nil {
				if lookup, ok := a.jobReader.(interface {
					AdminJob(context.Context, string) (usecase.RacingAdminJob, bool, error)
				}); ok {
					previous, found, lookupErr := lookup.AdminJob(ctx, i.ID)
					if lookupErr == nil && found && previous.GuildID == actor.Guild && previous.ActorID == actor.User && previous.Kind == "schedule" {
						preview.Week, err = previous.Subject, nil
					}
				}
			}
			if err == nil {
				msg = fmt.Sprintf("開始候補週 %s の番組準備を受け付けました。/race-admin status で完了を確認し、/race-admin activate を再実行してください。開始対象は再計算されます。", preview.Week)
			}
			break
		}
		if err != nil {
			break
		}
		msg = fmt.Sprintf("開始週 %s、初回枠 %02d、開始前未開催 %d、実開催予定 %d。", preview.Week, preview.Slot, preview.Skipped, preview.Races)
		buttons, err = a.prompt(ctx, actor, racingAdminPrompt{Action: "activate", Activation: preview})
	case "suspend", "resume":
		err = a.store.SetRacingSuspended(ctx, sub.Name == "suspend", admin)
		msg = "運用状態を変更しました。"
	case "delivery":
		if a.delivery == nil {
			err = errors.New("delivery diagnostics unavailable")
		} else {
			msg, err = a.delivery.AdminDeliverySummary(ctx)
		}
	case "delivery-retry":
		job := opts["job"]
		if job == nil || a.delivery == nil {
			break
		}
		key, ok := job.Value.(string)
		if !ok || key == "" || len(key) > 128 {
			break
		}
		message := ""
		if o := opts["message-id"]; o != nil {
			message, ok = o.Value.(string)
			if !ok || !validRacingDiscordID(message) {
				break
			}
		}
		absent := false
		if o := opts["confirmed-absent"]; o != nil {
			absent, ok = o.Value.(bool)
			if !ok {
				break
			}
		}
		if message != "" && absent {
			break
		}
		msg = fmt.Sprintf("配送 %s の再試行を確認します。確認済みメッセージID: %s、送信なし確認: %t。", key, message, absent)
		buttons, err = a.prompt(ctx, actor, racingAdminPrompt{Action: "delivery-retry", DeliveryKey: key, DeliveryMessage: message, DeliveryAbsent: absent})
	case "correct":
		u, av, debt, reason := opts["user"], opts["available"], opts["debt"], opts["reason"]
		if u == nil || av == nil || debt == nil || reason == nil || a.finance == nil {
			break
		}
		user, uok := u.Value.(string)
		why, rok := reason.Value.(string)
		available, aok := adminInteger(av)
		debtDelta, dok := adminInteger(debt)
		if !uok || !validRacingDiscordID(user) || !rok || strings.TrimSpace(why) == "" || len(why) > 512 || !aok || !dok || available == 0 && debtDelta == 0 {
			break
		}
		correction := usecase.FinanceCorrection{User: user, Reason: why, Available: available, Debt: debtDelta}
		msg = fmt.Sprintf("金融訂正を確認してください。対象 %s、残高増減 %d F$、債務増減 %d F$。理由: %s", user, available, debtDelta, why)
		buttons, err = a.prompt(ctx, actor, racingAdminPrompt{Action: "correct", Correction: correction})
	case "cancel-race":
		id, reason := opts["race-id"], opts["reason"]
		if id == nil || reason == nil || a.finance == nil {
			break
		}
		race, iok := id.Value.(string)
		why, rok := reason.Value.(string)
		if !iok || !rok || len(race) != 13 || strings.TrimSpace(why) == "" || len(why) > 512 {
			break
		}
		msg = fmt.Sprintf("競走 %s を中止します。理由: %s", race, why)
		buttons, err = a.prompt(ctx, actor, racingAdminPrompt{Action: "cancel-race", RaceID: race, Reason: why})
	}
	if err != nil {
		msg = "操作できませんでした。入力と運用状態を確認してください。"
		buttons = nil
	}
	return true, c.Edit(ctx, i, limitRacingText(msg), buttons)
}

func adminInteger(option *discordgo.ApplicationCommandInteractionDataOption) (int64, bool) {
	if option.Type != discordgo.ApplicationCommandOptionInteger {
		return 0, false
	}
	n, ok := option.Value.(float64)
	if !ok || n < -9007199254740991 || n > 9007199254740991 || float64(int64(n)) != n {
		return 0, false
	}
	return int64(n), true
}

type standardAdminStore interface {
	PreviewStandardAdmin(context.Context, string, string) (usecase.StandardAdminPlan, error)
	ApplyStandardAdmin(context.Context, usecase.StandardAdminPlan, usecase.RacingAdminActor) (usecase.StandardAdminPlan, error)
}

func standardAdminText(p usecase.StandardAdminPlan) string {
	if p.Action == "disable" {
		return "次回の新規発売から新馬券基盤を停止します。発売済み競走の契約・価格・精算は維持します。"
	}
	s := p.After
	limit, profile := 300, "形式1（旧単勝）"
	if s.Profile != "" {
		limit, profile = 1000, string(s.Profile)
	}
	text := fmt.Sprintf("次回新規発売の設定\nProfile %s｜全券種購入上限 %d F$\n複数単勝 %t｜複勝 %t｜馬連 %t｜馬単 %t", profile, limit, s.MultiWin, s.Place, s.Quinella, s.Exacta)
	if p.Release.Profile == "" {
		return text + "\n正式採用済みのデフォルトprofileがありません。"
	}
	if p.Action == "enable" {
		if !p.Release.Place {
			text += "\n複勝は採用範囲外です。"
		}
		switch {
		case !p.Release.Quinella && !p.Release.Exacta:
			text += "\n馬連・馬単は採用範囲外です。"
		case !p.Release.Quinella:
			text += "\n馬連は採用範囲外です。"
		case !p.Release.Exacta:
			text += "\n馬単は採用範囲外です。"
		}
	}
	return text
}
