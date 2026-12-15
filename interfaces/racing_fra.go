package interfaces

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

const fraPrefix = racingPromptPrefix + "fra:"
const fraPageSize = 6

type fraChoice struct{ key, label string }
type fraChoices []fraChoice

var fraPeriods = fraChoices{{"all", "通算"}, {"this-week", "今週"}, {"last-week", "先週"}, {"last-4-weeks", "直近4週（今週を含む）"}, {"month", "今月"}, {"year", "今年"}}
var fraCategories = fraChoices{{"all", "全事業（現在は馬券のみ）"}, {"betting", "馬券事業"}}
var fraScopes = fraChoices{{"public", "一般集計"}, {"admin", "管理集計（Administrator限定）"}}
var fraViews = fraChoices{{"summary", "概要"}, {"weeks", "週間推移"}, {"markets", "券種別"}, {"divisions", "DIV別"}}

func (choices fraChoices) label(key string) string {
	for _, c := range choices {
		if c.key == key {
			return c.label
		}
	}
	return ""
}

func (choices fraChoices) option(key, description string) *discordgo.ApplicationCommandOption {
	opt := racingTextOption(key, description, false)
	for _, c := range choices {
		opt.Choices = append(opt.Choices, &discordgo.ApplicationCommandOptionChoice{Name: c.label, Value: c.key})
	}
	return opt
}

func fraCommand() *discordgo.ApplicationCommandOption {
	return racingSlash("fra-report", "FRA（FEATO競馬会）の収支を本人だけに表示",
		fraPeriods.option("period", "対象期間（既定は通算）"),
		fraCategories.option("category", "事業（既定は全事業）"),
		fraScopes.option("scope", "集計範囲（既定は一般集計）"))
}

type fraView struct {
	scope, period, category, view string
	page                          int
}

func (v fraView) allowed() bool {
	return fraScopes.label(v.scope) != "" && fraPeriods.label(v.period) != "" && fraCategories.label(v.category) != "" &&
		fraViews.label(v.view) != "" && v.page >= 1 && v.page <= 1000000 &&
		(v.scope == "admin" || v.view == "summary" || v.view == "weeks")
}

func fraInvocation(i *discordgo.Interaction, now time.Time) (fraView, bool) {
	v := fraView{"public", "all", "all", "summary", 1}
	switch d := i.Data.(type) {
	case discordgo.ApplicationCommandInteractionData:
		if len(d.Options) != 1 || d.Options[0] == nil || d.Options[0].Name != "fra-report" || d.Name != "race" {
			return v, false
		}
		seen := map[string]bool{}
		for _, o := range d.Options[0].Options {
			if o == nil || seen[o.Name] || o.Type != discordgo.ApplicationCommandOptionString || len(o.Options) > 0 {
				return v, false
			}
			seen[o.Name] = true
			val, _ := o.Value.(string)
			switch o.Name {
			case "period":
				v.period = val
			case "category":
				v.category = val
			case "scope":
				v.scope = val
			default:
				return v, false
			}
		}
	case discordgo.MessageComponentInteractionData:
		// DBへのトークン書込を避ける。操作IDは表示条件だけ。Discordの元投稿の
		// 本人・非公開・操作期限を照合し、管理権限はクリックのたびに再検査する。
		m := i.Message
		if m == nil || m.Flags&discordgo.MessageFlagsEphemeral == 0 || m.ChannelID != i.ChannelID ||
			(m.GuildID != "" && m.GuildID != i.GuildID) || m.Author == nil || !m.Author.Bot ||
			m.InteractionMetadata == nil || m.InteractionMetadata.User == nil || m.InteractionMetadata.User.ID != i.Member.User.ID ||
			m.InteractionMetadata.Type != discordgo.InteractionApplicationCommand || m.Timestamp.After(now.Add(30*time.Second)) || !now.Before(m.Timestamp.Add(2*time.Minute)) ||
			len(d.CustomID) > 100 || !strings.HasPrefix(d.CustomID, fraPrefix) {
			return v, false
		}
		parts := strings.Split(strings.TrimPrefix(d.CustomID, fraPrefix), ":")
		if len(parts) != 6 {
			return v, false
		}
		page, err := strconv.Atoi(parts[4])
		v = fraView{parts[0], parts[1], parts[2], parts[3], page}
		if err != nil || strconv.Itoa(page) != parts[4] || !v.allowed() {
			return v, false
		}
		if parts[5] == "open" {
			return v, d.ComponentType == discordgo.ButtonComponent && len(d.Values) == 0
		}
		if d.ComponentType != discordgo.SelectMenuComponent || len(d.Values) != 1 {
			return v, false
		}
		v.page = 1
		switch parts[5] {
		case "period":
			v.period = d.Values[0]
		case "category":
			v.category = d.Values[0]
		default:
			return v, false
		}
	default:
		return v, false
	}
	return v, v.allowed()
}

func (s *RacingDiscord) handleFRA(ctx context.Context, client RacingInteractionClient, i *discordgo.Interaction, scopeOK bool) error {
	reject := func(message string) error {
		if err := client.Acknowledge(ctx, i, true); err != nil {
			return err
		}
		return client.Edit(ctx, i, message, nil)
	}
	if !scopeOK || i.Member.User.System || i.Member.Permissions < 0 || (i.Member.GuildID != "" && i.Member.GuildID != i.GuildID) ||
		!validRacingDiscordID(i.ChannelID) || !validRacingDiscordID(i.ID) {
		return reject("このサーバーでは利用できません。")
	}
	v, ok := fraInvocation(i, s.now())
	if !ok {
		return reject("表示条件が無効か操作の期限が切れました。/race fra-report から開き直してください。")
	}
	admin := v.scope == "admin"
	if admin && i.Member.Permissions&discordgo.PermissionAdministrator == 0 {
		return reject("管理集計には導入先サーバーの Administrator 権限が必要です。")
	}
	if i.Type == discordgo.InteractionMessageComponent {
		updater, ok := client.(racingUpdateClient)
		if !ok {
			return reject("表示を更新できません。/race fra-report から開き直してください。")
		}
		if err := updater.AcknowledgeUpdate(ctx, i); err != nil {
			return err
		}
	} else if err := client.Acknowledge(ctx, i, true); err != nil {
		return err
	}
	reader, ok := s.reader.(interface {
		FRAReport(context.Context, usecase.FRARequest) (usecase.FRAReport, error)
	})
	// 長期照会が遅いときも、通常の20秒の操作期限内に本人へエラーを返す時間を残す。
	readCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if !ok || s.ready(readCtx) != nil {
		return client.Edit(ctx, i, "FRAの収支を照会できません。競馬の準備状況をご確認ください。", nil)
	}
	report, err := reader.FRAReport(readCtx, usecase.FRARequest{GuildID: i.GuildID, Period: v.period, Category: v.category, Admin: admin})
	if readCtx.Err() == context.DeadlineExceeded || err == context.DeadlineExceeded {
		return client.Edit(ctx, i, "集計に時間がかかっています。期間を短くして照会し直してください。", nil)
	}
	if err != nil {
		return client.Edit(ctx, i, "FRAの収支を確認できません。時間をおいて照会し直してください。", nil)
	}
	message, components, err := v.render(report)
	if err != nil {
		return client.Edit(ctx, i, "このページは表示できません。/race fra-report から開き直してください。", nil)
	}
	return client.Edit(ctx, i, message, components)
}

func (v fraView) controls(pages int) []discordgo.MessageComponent {
	id := func(view string, page int, action string) string {
		return fmt.Sprintf("%s%s:%s:%s:%s:%d:%s", fraPrefix, v.scope, v.period, v.category, view, page, action)
	}
	menu := func(choices fraChoices, kind, selected string) discordgo.ActionsRow {
		m := discordgo.SelectMenu{CustomID: id(v.view, 1, kind), Placeholder: choices.label(selected), MaxValues: 1}
		for _, c := range choices {
			m.Options = append(m.Options, discordgo.SelectMenuOption{Label: c.label, Value: c.key, Default: c.key == selected})
		}
		return discordgo.ActionsRow{Components: []discordgo.MessageComponent{m}}
	}
	var buttons []discordgo.MessageComponent
	add := func(label, view string, page int) {
		buttons = append(buttons, discordgo.Button{Label: label, CustomID: id(view, page, "open"), Style: discordgo.SecondaryButton})
	}
	for _, c := range fraViews {
		next := v
		next.view = c.key
		if next.allowed() && c.key != v.view {
			add(c.label, c.key, 1)
		}
	}
	if v.page > 1 {
		add("前へ", v.view, v.page-1)
	}
	if v.page < pages {
		add("次へ", v.view, v.page+1)
	}
	return []discordgo.MessageComponent{menu(fraPeriods, "period", v.period), menu(fraCategories, "category", v.category), discordgo.ActionsRow{Components: buttons}}
}

func (v fraView) render(r usecase.FRAReport) (string, []discordgo.MessageComponent, error) {
	rows := []usecase.FRARow{r.Total}
	switch v.view {
	case "markets":
		rows = r.Markets
	case "divisions":
		rows = r.Divisions
	case "weeks":
		rows = r.Weeks
	}
	pages := max(1, (len(rows)+fraPageSize-1)/fraPageSize)
	if !v.allowed() || v.page > pages {
		return "", nil, errRacingPrompt
	}
	period := "全期間"
	if !r.Period.To.IsZero() {
		from := "開始"
		if !r.Period.From.IsZero() {
			from = r.Period.From.Format(time.DateOnly)
		}
		period = from + "〜" + r.Period.To.AddDate(0, 0, -1).Format(time.DateOnly)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "**FRA（FEATO競馬会）｜%s｜%s %d/%d**\n%s・%s（%s）\nDB集計 %s JST｜予定発走日基準、WIN5は最終脚に1回\n",
		fraScopes.label(v.scope), fraViews.label(v.view), v.page, pages, fraCategories.label(v.category), fraPeriods.label(v.period), period, r.AsOf.In(usecase.RacingJST()).Format(time.DateTime))
	if len(rows) == 0 {
		b.WriteString("\n対象期間に該当する確定記録はありません。\n")
	}
	begin := (v.page - 1) * fraPageSize
	for _, row := range rows[begin:min(begin+fraPageSize, len(rows))] {
		label := row.Key
		switch v.view {
		case "summary":
			label = "合計"
		case "markets":
			// 過去実績の表示名。発売設定・券種別の利用権には使わない。
			switch row.Key {
			case "wide":
				label = "ワイド"
			case "trio":
				label = "三連複"
			case "trifecta":
				label = "三連単"
			case "win5":
				label = "WIN5"
			default:
				label = standardName(row.Key)
			}
		case "weeks":
			label += " 週（期間内）"
		}
		fmt.Fprintf(&b, "\n**%s**", label)
		if v.view != "markets" && row.Key != "WIN5" {
			fmt.Fprintf(&b, "｜精算済み %d競走", row.Completed)
		}
		a := row.Amounts
		if a == nil {
			b.WriteString("｜馬券集計は非開示\n")
			continue
		}
		pay, margin := a.Rates()
		fmt.Fprintf(&b, "｜成立 %d枚\n売上 %s・払戻 %s・純収支 %+d F$\n実払戻率 %s｜主催者収支率 %s", a.Tickets, &a.Sales, &a.Payout, a.Net(), pay, margin)
		if v.scope == "admin" && a.Refunds != nil {
			fmt.Fprintf(&b, "｜参考：返還 %s F$", a.Refunds)
		}
		b.WriteString("\n")
	}
	b.WriteString("\n純収支＝売上−払戻（元本込み）。返還・週間報奨金・未精算券は収支外。遅延精算で過去の実績が変わる場合があります。")
	if v.scope == "public" {
		b.WriteString("\n一般は先週末までに終了し、週内に精算完了した購入者5人以上の丸1週のみ。非開示週を含む合計、内訳・返還額は表示しません。非開示は0ではありません。")
	}
	if len(utf16.Encode([]rune(b.String()))) > 3900 {
		return "", nil, errRacingPrompt
	}
	return b.String(), v.controls(pages), nil
}
