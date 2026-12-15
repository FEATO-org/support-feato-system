package infrastructure

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/bwmarrin/discordgo"
)

type publicProofTransport struct {
	t                       *testing.T
	reads, edits, reminders int
}

func (p *publicProofTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	const target = "/channels/123/messages/555"
	const identity = `{"id":"555","channel_id":"123","author":{"id":"901","bot":true},`
	body := identity + `"embeds":[{"description":"2026-12-07/01 実況途中"}]}`
	switch {
	case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/guilds/999/channels"):
		body = `[{"id":"123","guild_id":"999"}]`
	case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, target):
		p.reads++
	case req.Method == http.MethodPatch && strings.HasSuffix(req.URL.Path, target):
		p.edits++
		data, err := io.ReadAll(req.Body)
		if err != nil || !strings.Contains(string(data), "中止・返還済み") {
			p.t.Fatal("missing final result", err)
		}
		// 初回は HTTP 200 でも編集前の途中経過。管理者が復旧したときだけ最終本文を返す。
		if p.edits == 2 {
			body = identity + strings.TrimPrefix(string(data), "{")
		}
	case req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/channels/123/messages"):
		data, err := io.ReadAll(req.Body)
		if err != nil || !strings.Contains(string(data), "締切30分前") || !strings.Contains(string(data), "2026-12-07/02") {
			p.t.Fatal("unexpected new message", err)
		}
		p.reminders++
		body = `{"id":"557","channel_id":"123","author":{"id":"901","bot":true}}`
	default:
		p.t.Fatal("unexpected Discord request")
	}
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
}

func TestRacingPublicProofRecoveryMariaDB(t *testing.T) {
	db, repo, now := legacyFixture(t, "SFS_RACING_PUBLIC_PROOF_TEST_DSN")
	ctx := t.Context()
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := db.ExecContext(ctx, query, args...)
		mustFinance(t, err)
	}
	exec(`UPDATE racing_delivery_jobs SET status='pending' WHERE kind='result'`)
	session, err := discordgo.New("Bot isolated")
	mustFinance(t, err)
	httpFake := &publicProofTransport{t: t}
	session.Client = &http.Client{Transport: httpFake}
	client := interfaces.RacingDiscordSession{Session: session, ApplicationID: "902", BotUserID: "901"}
	run := func() {
		t.Helper()
		w := interfaces.RacingDeliveryWorker{Store: NewRacingDeliveryRepository(db), Reader: legacyDeliveryReader{now: time.UnixMicro(now)},
			Client: client, Guild: "999", Channel: "123", Messages: true}
		mustFinance(t, w.RunOnce(ctx))
	}
	admin := interfaces.NewRacingAdminDiscord(NewRacingFinanceRepository(db), nil, NewRacingAdminJobRepository(db), nil, []string{"999"}, nil)
	admin.SetDeliveryDiagnostics(repo)
	command := func(id, name, button string) *horseProfileClient {
		t.Helper()
		event := &discordgo.Interaction{ID: id, GuildID: "999", ChannelID: "123",
			Member: &discordgo.Member{Permissions: discordgo.PermissionAdministrator, User: &discordgo.User{ID: "991"}}}
		if button == "" {
			sub := &discordgo.ApplicationCommandInteractionDataOption{Name: name, Type: discordgo.ApplicationCommandOptionSubCommand}
			if name == "delivery-retry" {
				sub.Options = []*discordgo.ApplicationCommandInteractionDataOption{
					{Name: "job", Type: discordgo.ApplicationCommandOptionString, Value: "result:2026-12-07/01:123"},
					{Name: "message-id", Type: discordgo.ApplicationCommandOptionString, Value: "555"},
				}
			}
			event.Type = discordgo.InteractionApplicationCommand
			event.Data = discordgo.ApplicationCommandInteractionData{Name: "race-admin", Options: []*discordgo.ApplicationCommandInteractionDataOption{sub}}
		} else {
			event.Type = discordgo.InteractionMessageComponent
			event.Data = discordgo.MessageComponentInteractionData{CustomID: button}
		}
		response := new(horseProfileClient)
		ok, err := admin.Handle(ctx, response, &discordgo.InteractionCreate{Interaction: event})
		if !ok || err != nil || !response.private || strings.Contains(response.text, "実況途中") {
			t.Fatal("admin response", ok, err)
		}
		return response
	}
	run()
	run()
	summary := command("1001", "delivery", "").text
	if !strings.Contains(summary, "previous_result_uncertain") || !strings.Contains(summary, "前競走 2026-12-07/01") ||
		httpFake.edits != 1 || httpFake.reminders != 0 || p5Count(t, db, `SELECT COUNT(*) FROM racing_delivery_jobs WHERE published_us<>0`) != 0 {
		t.Fatal("unconfirmed PATCH allowed publication or automatic retry", summary)
	}
	retry := command("1002", "delivery-retry", "")
	if len(retry.buttons) != 1 {
		t.Fatal("missing confirmation", retry.text)
	}
	confirm := retry.buttons[0].(discordgo.ActionsRow).Components[0].(discordgo.Button).CustomID
	command("1003", "", confirm)
	exec(`INSERT INTO racing_pnl_settings(id,enabled,enabled_since_us) VALUES(1,1,?)`, now-110*racingMicrosPerMinute)
	run()
	var published int64
	mustFinance(t, db.QueryRowContext(ctx, `SELECT published_us FROM racing_delivery_jobs WHERE kind='result' AND status='done'`).Scan(&published))
	summary = command("1004", "delivery", "").text
	if published < now || !strings.Contains(summary, "pnl_wait") ||
		!strings.Contains(summary, "収支待機上限 "+racingDiagnosticTime(time.UnixMicro(published+racingMicrosPerMinute))) ||
		httpFake.reads != 1 || httpFake.edits != 2 || httpFake.reminders != 0 {
		t.Fatal("same-message retry did not start the fixed PnL window", summary)
	}
	exec(`UPDATE racing_pnl_settings SET enabled=0`)
	// 最終チェックポイントの直後に停止した場合を再現。別 worker が
	// 期限切れリースを回収し、再編集も再投稿もせず完了処理だけ行う。
	exec(`UPDATE racing_delivery_jobs SET status='working',lease_token='expired',lease_until_us=1 WHERE kind='result'`)
	run()
	exec(`UPDATE racing_delivery_jobs SET due_us=0 WHERE kind='reminder'`)
	run()
	run()
	if httpFake.edits != 2 || httpFake.reminders != 1 || p5Count(t, db, `SELECT COUNT(*) FROM racing_delivery_jobs WHERE kind='reminder' AND status='done' AND message_id='557'`) != 1 {
		t.Fatal("reminder not delivered exactly once")
	}
}
