package interfaces

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

const (
	// 旧版の同意画面や本人表示のボタンを、新しい参加・公開の確認として扱わない。
	fgbJoinAction  = "join:v" + usecase.FGBConsentVersion
	fgbRankingPage = "fgb-ranking-public"
)

func retiredFGBPrompt(action string) bool {
	return action == "ranking" || action == "join" || action == "page:fgb-ranking"
}

type fgbRankingPublication struct {
	guild    string
	from     time.Time
	settings func(context.Context) (usecase.RacingSettings, error)
}

// SetFGBRanking は運用者の告知先と開始日時を指定する。通常のコマンド登録だけでは公開しない。
func (s *RacingDiscord) SetFGBRanking(guild string, from time.Time, settings func(context.Context) (usecase.RacingSettings, error)) {
	s.ranking = fgbRankingPublication{guild: guild, from: from, settings: settings}
}

func (s *RacingDiscord) rankingScope(ctx context.Context, actor racingActor) (int64, bool) {
	gate := s.ranking
	if !validRacingDiscordID(actor.Guild) || !validRacingDiscordID(actor.Channel) ||
		actor.Guild != s.guild || actor.Guild != gate.guild || gate.from.IsZero() ||
		s.now().Before(gate.from) || s.mode == nil || gate.settings == nil || ctx.Err() != nil {
		return 0, false
	}
	current, err := gate.settings(ctx)
	return current.Revision, err == nil && current.Revision > 0 && current.GuildID == actor.Guild && ctx.Err() == nil
}

func validFGBRankingCall(call racingInvocation, raw []*discordgo.ApplicationCommandInteractionDataOption) bool {
	if action := call.text("action"); action != "net" && action != "roi" {
		return false
	}
	// 同期前の alias、重複・欠落オプション、範囲外の値を公開要求に読み替えない。
	if len(raw) != len(call.options) {
		return false
	}
	for _, o := range raw {
		if o == nil || len(o.Options) != 0 {
			return false
		}
		switch o.Name {
		case "action":
		case "page":
			if page := call.integer("page"); page < 1 || page > 100 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// コマンドの汎用応答から、参加条件・個人情報を含むメッセージを公開経路へ渡さない。
type fgbRankingClient interface {
	Member(context.Context, string, string) (*discordgo.Member, error)
	publishFGBRanking(context.Context, *discordgo.Interaction, string) error
}

func (s RacingDiscordSession) publishFGBRanking(ctx context.Context, i *discordgo.Interaction, text string) error {
	message, err := s.Session.FollowupMessageCreate(i, true, &discordgo.WebhookParams{
		Embeds: racingInteractionEmbeds(text), Components: []discordgo.MessageComponent{}, AllowedMentions: racingMentions(),
	}, discordgo.WithContext(ctx), discordgo.WithRetryOnRatelimit(false), discordgo.WithRestRetries(0))
	if err != nil {
		return err
	}
	if message == nil || !validRacingDiscordID(message.ID) || message.ChannelID != i.ChannelID || message.Flags&discordgo.MessageFlagsEphemeral != 0 {
		return usecase.ErrFinanceState
	}
	return nil
}

var fgbSnowflakeInName = regexp.MustCompile(`[0-9]{15,}`)

func fgbRankingName(ctx context.Context, client fgbRankingClient, guild, user string) string {
	const unknown = "識別不能"
	if ctx.Err() != nil || !validRacingDiscordID(user) {
		return unknown
	}
	lookup, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	m, err := client.Member(lookup, guild, user)
	if err != nil || lookup.Err() != nil || m == nil || m.GuildID != guild || m.User == nil || m.User.ID != user || m.User.Bot {
		return unknown
	}
	name := racingSafeDisplayName(m.DisplayName())
	// 表示名そのものに ID やメンション文字列が含まれる場合も生の値を流さない。
	if name == "" || strings.Contains(name, user) || fgbSnowflakeInName.MatchString(name) || strings.ContainsAny(name, "@<>\u2028\u2029") {
		return unknown
	}
	return name
}

// respondFGBRanking は非公開の初回応答後にだけ呼ぶ。本人・Guild・チャンネルに束縛した
// 操作ボタンとエラーは非公開のまま、成功したランキング本文だけを同じ場所に公開する。
func (s *RacingDiscord) respondFGBRanking(ctx context.Context, client RacingInteractionClient, i *discordgo.Interaction, actor racingActor, action string, page int) error {
	const unavailable = "このサーバーでは現在、FGBランキングを公開できません。"
	publisher, ok := client.(fgbRankingClient)
	if !ok || (action != "net" && action != "roi") || page < 1 || page > 100 ||
		i.GuildID != actor.Guild || i.ChannelID != actor.Channel || i.Member == nil || i.Member.User == nil ||
		i.Member.User.ID != actor.User || i.Member.GuildID != "" && i.Member.GuildID != actor.Guild {
		return client.Edit(ctx, i, unavailable, nil)
	}
	revision, authorized := s.rankingScope(ctx, actor)
	if !authorized {
		return client.Edit(ctx, i, unavailable, nil)
	}
	roi := action == "roi"
	ranks, err := s.reader.FGRanking(ctx, roi)
	if err != nil {
		return client.Edit(ctx, i, racingError(err, racingInvocation{}), nil)
	}
	items, heading := racingPages(ranks, page)
	buttons, err := s.racingPageButtons(actor, fgbRankingPage, action, page, len(ranks))
	if err != nil {
		return client.Edit(ctx, i, racingError(err, racingInvocation{}), nil)
	}
	title := "現在の純資産"
	if roi {
		title = fmt.Sprintf("通算回収率（成立馬券%d枚以上）", usecase.RacingROIMinTickets)
	}
	header := "**FGBランキング｜" + title + "** " + heading
	// Discord では defer 直後の follow-up は元の応答を編集し、非公開フラグを引き継ぐ。
	// 先に本人向けの操作案内を確定し、完了を確認できなければ公開しない。
	if err := client.Edit(ctx, i, header+"\nボタンを押すと、選択したページをこのチャンネルに公開します。", buttons); err != nil || len(items) == 0 {
		return err
	}
	lines := []string{header}
	// DB 読取完了後、表示する最大8人分だけ Guild 内の名前を解決する。
	for _, row := range items {
		name := fgbRankingName(ctx, publisher, actor.Guild, row.User)
		value := fmt.Sprintf("%d F$", row.NetWorth)
		if roi {
			value = fmt.Sprintf("%s（%d枚）", racingRate(row.ROI), row.Tickets)
		}
		lines = append(lines, fmt.Sprintf("%d位　%s｜%s", row.Rank, name, value))
	}
	if current, ok := s.rankingScope(ctx, actor); !ok || current != revision {
		return client.Edit(ctx, i, unavailable, nil)
	}
	if err := publisher.publishFGBRanking(ctx, i, strings.Join(lines, "\n")); err != nil {
		// 送信結果が不明でも再送せず、公開先へ例外や識別子を表示しない。
		return client.Edit(ctx, i, "FGBランキングの公開を確認できませんでした。再操作の前にチャンネルを確認してください。", nil)
	}
	return nil
}
