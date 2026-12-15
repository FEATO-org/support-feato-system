package interfaces

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

var errRacingWeeklyTooLong = errors.New("weekly report exceeds one message; pagination required")

type racingDeliveryReader interface {
	Card(context.Context, string) (usecase.PublicRacingCard, error)
	WeeklyFor(context.Context, string) (usecase.RacingWeekly, error)
	Account(context.Context, string) (usecase.FinanceAccount, error)
}

type RacingDeliveryWorker struct {
	Store                 usecase.RacingDeliveryStore
	Reader                racingDeliveryReader
	Client                RacingNarrationClient
	Roles                 *RacingRoleSync
	Channel, Guild        string
	Messages, RoleEnabled bool
	Timeout               time.Duration
	ValidateMessage       func(context.Context, string, string) error
}

func (w *RacingDeliveryWorker) RunOnce(ctx context.Context) error {
	role := ""
	if w.Roles != nil {
		role = w.Roles.RoleID
	}
	// Tips の照合は既存ジョブと別トランザクション。失敗しても他の配送を先に進める。
	tipsErr := w.Store.Reconcile(ctx, w.Channel, w.Guild, role, w.Messages, w.RoleEnabled)
	if tipsErr != nil && !errors.Is(tipsErr, usecase.ErrRacingTips) {
		return tipsErr
	}
	// 通知停止中でも、管理者が指定した既送信 Tips の読取照合だけは行う。
	if _, ok := w.Store.(racingTipStore); !ok && !w.Messages && !w.RoleEnabled {
		return tipsErr
	}
	// A single worker loop bounds concurrent calls. Multiple replicas can claim
	// different jobs, but the DB lease and send-intent protect each message.
	for count := 0; count < 32; count++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		var messageChannel, roleGuild string
		if w.Messages {
			messageChannel = w.Channel
		}
		if w.RoleEnabled {
			roleGuild = w.Guild
		}
		j, ok, err := w.Store.Claim(ctx, 2*time.Minute, messageChannel, roleGuild, role)
		if err != nil {
			return err
		}
		if !ok {
			return tipsErr
		}
		timeout := w.Timeout
		if timeout <= 0 || timeout > time.Minute {
			timeout = time.Minute
		}
		workCtx, cancel := context.WithTimeout(ctx, timeout)
		err = w.deliver(workCtx, j)
		cancel()
		kind := ""
		if err != nil {
			kind = deliveryFailure(err, j.Attempts)
		}
		delay := deliveryBackoff(j.Attempts)
		if err = w.Store.Finish(ctx, j, kind, delay); err != nil {
			return err
		}
	}
	return tipsErr
}

func deliveryBackoff(attempt int) time.Duration {
	if attempt > 8 {
		attempt = 8
	}
	if attempt < 1 {
		attempt = 1
	}
	delay := time.Second * time.Duration(1<<uint(attempt))
	var jitter [2]byte
	if _, err := rand.Read(jitter[:]); err == nil {
		delay += time.Duration(binary.BigEndian.Uint16(jitter[:])%1000) * time.Millisecond
	}
	return delay
}
func deliveryFailure(err error, attempt int) string {
	switch {
	case errors.Is(err, usecase.ErrDeliveryWaiting):
		return "dependency_wait"
	case errors.Is(err, usecase.ErrDeliveryDeadline):
		return "deadline"
	case errors.Is(err, usecase.ErrDeliveryOutOfScope):
		return "out_of_scope"
	}
	if errors.Is(err, errRacingWeeklyTooLong) || errors.Is(err, errRacingTipRejected) {
		return "permanent"
	}
	if errors.Is(err, ErrRacingNarrationUncertain) {
		return "uncertain"
	}
	if errors.Is(err, ErrRacingNarrationMissing) {
		return "message_missing"
	}
	if errors.Is(err, ErrRacingDeliveryPermission) || errors.Is(err, ErrRacingRolePermission) {
		return "permission"
	}
	if errors.Is(err, ErrRacingRoleUnsafe) {
		return "role_unsafe"
	}
	if errors.Is(err, ErrRacingDiscordMemberMissing) {
		return "member_missing"
	}
	if attempt >= 10 {
		return "permanent"
	}
	var limited *racingRateLimit
	if errors.As(err, &limited) || errors.Is(err, ErrRacingDiscordRateLimit) {
		return "rate_limit"
	}
	if errors.Is(err, ErrRacingDiscordServer) {
		return "server_error"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return "transient"
}

func (w *RacingDeliveryWorker) deliver(ctx context.Context, j usecase.RacingDeliveryJob) error {
	if j.Kind == "role" {
		if !w.RoleEnabled || w.Roles == nil || j.Destination != w.Guild {
			return ErrRacingRoleUnsafe
		}
		before, err := w.Reader.Account(ctx, j.Subject)
		if err != nil {
			return err
		}
		if err = w.Roles.Sync(ctx, w.Guild, j.Subject); err != nil {
			return err
		}
		after, err := w.Reader.Account(ctx, j.Subject)
		if err != nil {
			return err
		}
		if before.Joined != after.Joined || before.Role.Desired != after.Role.Desired {
			return w.Roles.Sync(ctx, w.Guild, j.Subject)
		}
		return nil
	}
	// A final checkpoint can survive a crash before Finish.
	if !j.PublishedAt.IsZero() {
		return nil
	}
	if j.Kind == "tips" {
		return w.deliverTip(ctx, j)
	}
	if !w.Messages || j.Destination != w.Channel {
		return usecase.ErrFinanceState
	}
	channelReader, ok := w.Client.(interface {
		Channels(context.Context, string) ([]*discordgo.Channel, error)
	})
	if !ok || !validRacingDiscordID(w.Guild) || !validRacingDiscordID(w.Channel) {
		return ErrRacingRoleUnsafe
	}
	channels, err := channelReader.Channels(ctx, w.Guild)
	if err != nil {
		return err
	}
	found := false
	for _, channel := range channels {
		if channel != nil && channel.ID == w.Channel && channel.GuildID == w.Guild {
			found = true
			break
		}
	}
	if !found {
		return ErrRacingRoleUnsafe
	}
	if w.ValidateMessage != nil {
		if err := w.ValidateMessage(ctx, w.Guild, w.Channel); err != nil {
			return err
		}
	}
	if j.SendUncertain && j.MessageID == "" {
		return ErrRacingNarrationUncertain
	}
	if err := w.beforeRacingNotice(ctx, j); err != nil {
		return err
	}
	if j.ManualRetry && j.MessageID != "" && (j.Kind == "result" || racingCheckpointedNotice(j.Kind) || j.Kind == "reminder") {
		validation, ok := w.Client.(interface {
			VerifyRacingNoticeMessage(context.Context, string, string, string) error
		})
		if !ok {
			return ErrRacingDeliveryPermission
		}
		if err := validation.VerifyRacingNoticeMessage(ctx, w.Channel, j.MessageID, j.Subject); err != nil {
			return err
		}
	}
	if j.Kind == "result" {
		card, err := w.Reader.Card(ctx, j.Subject)
		if err != nil {
			return err
		}
		if card.PreActivationSkip {
			return usecase.ErrDeliveryOutOfScope
		}

		narrator := RacingNarrator{Reader: w.Reader, Client: w.Client, Channel: w.Channel, Summary: j.ManualRetry || time.Since(card.Scheduled) > 2*time.Minute,
			BeforeSend: func(ctx context.Context) error {
				if w.ValidateMessage != nil {
					if err := w.ValidateMessage(ctx, w.Guild, w.Channel); err != nil {
						return err
					}
				}
				return w.beforeRacingNotice(ctx, j)
			},
			Checkpoint: func(ctx context.Context, p RacingNarrationProgress) error {
				j.MessageID = p.MessageID
				j.Stage = p.NextStage
				j.SendUncertain = p.SendUncertain
				_, structured := w.Client.(interface {
					SendRacingNarration(context.Context, string, string, []discordgo.MessageComponent) (string, error)
					EditRacingNarration(context.Context, string, string, string, []discordgo.MessageComponent) error
				})
				j.ResultPublished = p.Complete && structured
				return w.Store.Checkpoint(ctx, j)
			}}
		_, err = narrator.Narrate(ctx, j.Subject, RacingNarrationProgress{RaceID: j.Subject, Channel: w.Channel, MessageID: j.MessageID, NextStage: j.Stage, SendUncertain: j.SendUncertain})
		return err
	}
	var content string
	switch j.Kind {
	case "reminder", "open", "close":
		card, err := w.Reader.Card(ctx, j.Subject)
		if err != nil {
			return err
		}
		if j.Kind == "close" {
			if card.State != usecase.BettingClosed || card.Cancelled || card.PreActivationSkip {
				return usecase.ErrDeliveryOutOfScope
			}
			content = fmt.Sprintf("**投票締切**\n%s | %s\n締切 %s　発走予定 %s\n馬券の購入・変更・取消の受付は終了しました。",
				racingSafeDisplayName(card.Name), j.Subject, racingTime(card.Cutoff), racingTime(card.Scheduled))
		} else {
			if card.State != usecase.BettingOpen {
				return usecase.ErrDeliveryDeadline
			}
			content = racingCard(card)
			if j.Kind == "reminder" {
				content = "**締切30分前のご案内**\n" + content
			}
		}
	case "race_pnl", "race_pnl_page":
		content, err = w.racePNLContent(ctx, j)
		if err != nil {
			return err
		}
	case "weekly_page":
		pages, ok := w.Store.(interface {
			WeeklyPage(context.Context, string) (string, bool, error)
		})
		if !ok {
			return usecase.ErrFinanceState
		}
		var found bool
		content, found, err = pages.WeeklyPage(ctx, j.Key)
		if err != nil {
			return err
		}
		if !found {
			return usecase.ErrFinanceInvariant
		}
	case "weekly":
		pages, persistent := w.Store.(interface {
			WeeklyPage(context.Context, string) (string, bool, error)
			PrepareWeeklyPages(context.Context, usecase.RacingDeliveryJob, []string) (string, error)
		})
		if persistent {
			var found bool
			content, found, err = pages.WeeklyPage(ctx, j.Key)
			if err != nil {
				return err
			}
			if found {
				break
			}
		}
		report, err := w.Reader.WeeklyFor(ctx, j.Subject)
		if err != nil {
			return err
		}
		content = fmt.Sprintf("**週間報告（JST %s〜%s前）**\n成立・精算済み %d競走（DIV.1 %d / DIV.2 %d）｜中止 %d｜開始前未開催 %d｜精算待ち %d", report.Period.From.Format("2006/01/02"), report.Period.To.Format("2006/01/02"), report.Completed, report.DivisionCompleted[0], report.DivisionCompleted[1], report.Cancelled, report.PreActivationSkipped, report.AwaitingSettlement)
		if !report.ActivatedAt.IsZero() {
			content += "\n管理開始 " + report.ActivatedAt.In(report.Period.From.Location()).Format("2006/01/02 15:04:05") + " JST"
		}
		if len(report.Grades) == 0 {
			content += "\n重賞成立なし"
		} else {
			for _, g := range report.Grades {
				content += fmt.Sprintf("\n%s %s：%s", g.Grade, g.Name, g.Winner)
			}
		}
		for _, group := range []struct {
			label string
			rows  []usecase.RacingRank
		}{{"競走馬", report.HorseWins}, {"調教師", report.TrainerWins}} {
			content += "\n" + group.label + "週間勝利（同数同順位）："
			if len(group.rows) == 0 {
				content += "なし"
			}
			for _, row := range group.rows {
				content += fmt.Sprintf(" %d位 %s %d勝", row.Rank, row.Name, row.Wins)
			}
		}
		if !report.RoleHistoryAvailable {
			content += "\n負け犬の週間遷移：この週の記録はありません。"
		} else {
			current := 0
			names := map[string]string{}
			lookups := 0
			content += "\n負け犬の週間遷移："
			for _, transition := range report.RoleTransitions {
				if transition.After && transition.Kind != "leave" {
					current++
				}
				label := map[string]string{"new": "新規認定", "continued": "継続", "escaped": "脱却", "leave": "離脱による解除"}[transition.Kind]
				if label != "" {
					weeks := transition.AfterWeeks
					if !transition.After {
						weeks = transition.BeforeWeeks
					}
					name := "識別不能"
					if transition.User != "" {
						if cached, ok := names[transition.User]; ok {
							name = cached
						} else if resolver, ok := w.Client.(interface {
							Member(context.Context, string, string) (*discordgo.Member, error)
						}); ok && lookups < 40 {
							lookups++
							lookupCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
							member, resolveErr := resolver.Member(lookupCtx, w.Guild, transition.User)
							cancel()
							if resolveErr == nil && member != nil && member.User != nil && member.User.ID == transition.User {
								if safe := racingSafeDisplayName(member.DisplayName()); safe != "" && safe != transition.User {
									name = safe
								}
							}
							names[transition.User] = name
						}
					}
					content += fmt.Sprintf("\n%s：%s（%d週）", label, name, weeks)
				}
			}
			content += fmt.Sprintf("\n週次判定時の人数 %d人", current)
		}
		if next := report.NextSchedule; next == nil {
			content += "\n翌週番組未確定"
		} else {
			content += fmt.Sprintf("\n翌週予定 %d競走（DIV.1 %d / DIV.2 %d）", next.Count, next.Divisions[0], next.Divisions[1])
			for _, grade := range next.Grades {
				content += "｜" + grade
			}
			content += "\n全番組は /race schedule week:" + report.Period.To.Format("2006-01-02") + " で確認できます。"
		}
		if t := report.PublicFinance; t != nil {
			content += fmt.Sprintf("\n購入 %d件｜賭金 %d F$｜払戻 %d F$｜ROI %s", t.Bets, t.Stake, t.Payout, racingRate(t.ROI))
		} else {
			content += "\n公開できる購入集計はありません（購入者5人以上の場合に表示）。"
		}
		if persistent {
			content, err = pages.PrepareWeeklyPages(ctx, j, racingWeeklyPages(content))
			if err != nil {
				return err
			}
		}
	default:
		return usecase.ErrFinanceState
	}
	// Do not silently publish a truncated report as complete. Oversized reports
	// from a delivery store that does not support page persistence.
	if (j.Kind == "weekly" || j.Kind == "weekly_page") && len(utf16.Encode([]rune(content))) > 1990 {
		return errRacingWeeklyTooLong
	}
	components := []discordgo.MessageComponent{}
	if j.Kind == "open" || j.Kind == "reminder" {
		components = racingCardButtons(j.Subject)
	}
	notice, structured := w.Client.(interface {
		SendRacingNotice(context.Context, string, string, []discordgo.MessageComponent) (string, error)
		EditRacingNotice(context.Context, string, string, string, []discordgo.MessageComponent) error
	})
	if j.MessageID != "" {
		if err := w.beforeRacingNotice(ctx, j); err != nil {
			return err
		}
		if structured {
			err = notice.EditRacingNotice(ctx, w.Channel, j.MessageID, limitRacingText(content), components)
		} else {
			err = w.Client.EditRacingMessage(ctx, w.Channel, j.MessageID, limitRacingText(content))
		}
		if err != nil || !racingCheckpointedNotice(j.Kind) {
			return err
		}
		j.NoticePublished = true
		return w.Store.Checkpoint(ctx, j)
	}
	j.SendUncertain = true
	if err := w.Store.Checkpoint(ctx, j); err != nil {
		return err
	}
	if err := w.beforeRacingNotice(ctx, j); err != nil {
		j.SendUncertain = false
		if checkpointErr := w.Store.Checkpoint(ctx, j); checkpointErr != nil {
			return checkpointErr
		}
		return err
	}
	var id string
	if structured {
		id, err = notice.SendRacingNotice(ctx, w.Channel, limitRacingText(content), components)
	} else {
		id, err = w.Client.SendRacingMessage(ctx, w.Channel, limitRacingText(content))
	}
	if err != nil {
		if !errors.Is(err, ErrRacingNarrationUncertain) {
			j.SendUncertain = false
			if e := w.Store.Checkpoint(ctx, j); e != nil {
				return e
			}
		}
		return err
	}
	if id == "" {
		return ErrRacingNarrationUncertain
	}
	j.MessageID = id
	j.SendUncertain = false
	j.NoticePublished = racingCheckpointedNotice(j.Kind)
	return w.Store.Checkpoint(ctx, j)
}

// racingSafeDisplayName avoids Markdown, mentions, control characters and
// excessive output; the raw account ID is never used as a fallback.
func racingSafeDisplayName(name string) string {
	var b strings.Builder
	count := 0
	for _, r := range name {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		if count >= 64 {
			break
		}
		count++
		if strings.ContainsRune(`\`+"`*_{}[]()~|>", r) {
			b.WriteRune('\\')
		}
		if r == '@' {
			b.WriteString("@\u200b")
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// Split at rune boundaries using Discord's UTF-16 limit. Each message gets a
// stable page label and an independent send intent and message ID.
func racingWeeklyPages(content string) []string {
	const limit = 1800
	var chunks []string
	var b strings.Builder
	units := 0
	for _, r := range content {
		n := 1
		if r > 0xffff {
			n = 2
		}
		if units+n > limit {
			chunks = append(chunks, b.String())
			b.Reset()
			units = 0
		}
		b.WriteRune(r)
		units += n
	}
	if b.Len() > 0 || len(chunks) == 0 {
		chunks = append(chunks, b.String())
	}
	if len(chunks) > 1 {
		for i := range chunks {
			chunks[i] = fmt.Sprintf("**週間報告 %d/%d**\n%s", i+1, len(chunks), chunks[i])
		}
	}
	return chunks
}
