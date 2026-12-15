package interfaces

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

// 公開集計と本人分に別の値を使い、参照先と表示範囲を別々に検証する。
type fgbPrivacyReader struct {
	racingDiscordReader
	calls int
	user  string
	err   error
	hide  bool
}

func (r *fgbPrivacyReader) Account(_ context.Context, user string) (usecase.FinanceAccount, error) {
	r.calls++
	r.user = user
	a := usecase.FinanceAccount{User: user}
	a.Balance.Available, a.Balance.Debt = 850, 47
	return a, r.err
}

func (r *fgbPrivacyReader) Ledger(_ context.Context, user string, _ int64) (usecase.RacingPage[usecase.RacingOwnLedger], error) {
	r.calls++
	r.user = user
	l := usecase.RacingOwnLedger{Kind: "loan", Reference: commandSecret}
	l.Delta.Available, l.Delta.Debt = 70, 70
	l.After.Available = 850
	return usecase.RacingPage[usecase.RacingOwnLedger]{Rows: []usecase.RacingOwnLedger{l}}, r.err
}

func (r *fgbPrivacyReader) Weekly(_ context.Context, user string) (usecase.RacingWeekly, error) {
	r.calls++
	r.user = user
	var w usecase.RacingWeekly
	if !r.hide {
		w.PublicFinance = &usecase.RacingTotals{Bets: 23, Stake: 3170, Payout: 1780}
	}
	if user != "" {
		w.OwnFinance = &usecase.RacingTotals{Bets: 2, Stake: 240, Payout: 350}
	}
	return w, r.err
}

// scope:public は集計の種類。Discord への公開投稿を指示する引数ではない。
// HTTP は既存の模擬 Transport に限定し、初回応答と元メッセージの編集まで確認する。
func TestFGBPrivateViews(t *testing.T) {
	for _, tc := range []struct {
		name, sub, scope string
		reader           fgbPrivacyReader
		want, exclude    string
	}{
		{"balance", "balance", "", fgbPrivacyReader{}, "債務 47 F$", "本人のFGB台帳"},
		{"history", "history", "", fgbPrivacyReader{}, "債務 +70", "850"},
		{"self", "report", "self", fgbPrivacyReader{}, "賭金 240 F$", "3170 F$"},
		{"public", "report", "public", fgbPrivacyReader{}, "賭金 3170 F$", "240 F$"},
		{"suppressed", "report", "public", fgbPrivacyReader{hide: true}, "公開できる購入集計はありません", "賭金"},
		{"read-error", "balance", "", fgbPrivacyReader{err: errors.New(commandSecret)}, "取得できません", "47 F$"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session, wire, _ := commandSession(t)
			sub := &discordgo.ApplicationCommandInteractionDataOption{Name: tc.sub, Type: discordgo.ApplicationCommandOptionSubCommand}
			if tc.scope != "" {
				sub.Options = []*discordgo.ApplicationCommandInteractionDataOption{{Name: "scope", Type: discordgo.ApplicationCommandOptionString, Value: tc.scope}}
			}
			event := commandEvent("fgb", sub)
			event.Member.Permissions = 0
			user := event.Member.User.ID
			if tc.scope == "public" {
				user = ""
			}
			adapter := NewRacingDiscord(&tc.reader, nil, event.GuildID)
			client := RacingDiscordSession{Session: session, ApplicationID: event.AppID}
			handled, err := adapter.Handle(t.Context(), client, event)
			if !handled || err != nil || tc.reader.calls != 1 || tc.reader.user != user {
				t.Fatal("本人と全体の参照範囲が一致しません")
			}
			if wire.checkInitial(t, true, true) != "" || len(wire.initial[0].Data.Embeds) != 0 {
				t.Fatal("初回応答では照会結果を送信しません")
			}
			if len(wire.edits) != 1 || wire.edits[0].Embeds == nil || len(*wire.edits[0].Embeds) != 1 {
				t.Fatal("元の本人用応答に結果を表示してください")
			}
			edit := wire.edits[0]
			for _, m := range []*discordgo.MessageAllowedMentions{wire.initial[0].Data.AllowedMentions, edit.AllowedMentions} {
				if m == nil || len(m.Parse)+len(m.Users)+len(m.Roles) != 0 || m.RepliedUser {
					t.Fatal("メンションを許可しないでください")
				}
			}
			body := (*edit.Embeds)[0].Description
			if !strings.Contains(body, tc.want) || strings.Contains(body, tc.exclude) || strings.Contains(body, event.Member.User.ID) {
				t.Fatal("本人・公開集計・読取失敗の表示内容が一致しません")
			}
		})
	}
}
