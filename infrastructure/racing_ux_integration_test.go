package infrastructure

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

const (
	uxPrevious = "2026-01-05/02"
	uxCurrent  = "2026-01-05/03"
	uxTip      = "tips:2026-01-06"
	uxReminder = "reminder:" + uxCurrent
	uxPlayer   = "877770000001"
	uxSeed     = 876543210987
	uxBot      = "901"
	uxApp      = "902"
)

// 同じ通知先で複数の配送が並行して保留になる状況を再現する。
// SDK の再送も検出するため、外部通信だけを HTTP 境界で差し替える。
type uxDiscord struct {
	t            *testing.T
	now          time.Time
	messages     map[string]*discordgo.Message
	posts, edits []string
}

func (d *uxDiscord) RoundTrip(req *http.Request) (*http.Response, error) {
	const channel = `{"id":"123","guild_id":"999","type":0}`
	reply := func(body []byte) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Request: req, Body: io.NopCloser(bytes.NewReader(body))}, nil
	}
	// discordgo.Message は標準の JSON 出力から Components を除外するので、応答には明示する。
	message := func(m *discordgo.Message) (*http.Response, error) {
		b, err := json.Marshal(struct {
			*discordgo.Message
			Components []discordgo.MessageComponent `json:"components"`
		}{m, m.Components})
		mustFinance(d.t, err)
		return reply(b)
	}
	path := req.URL.Path
	if req.Method == http.MethodGet {
		switch {
		case strings.HasSuffix(path, "/guilds/999"):
			const allow = discordgo.PermissionViewChannel | discordgo.PermissionSendMessages | discordgo.PermissionEmbedLinks | discordgo.PermissionReadMessageHistory
			return reply([]byte(`{"id":"999","roles":[{"id":"999","permissions":"` + strconv.FormatInt(allow, 10) + `"}]}`))
		case strings.HasSuffix(path, "/guilds/999/members/"+uxBot):
			return reply([]byte(`{"user":{"id":"` + uxBot + `","bot":true}}`))
		case strings.HasSuffix(path, "/guilds/999/channels"):
			return reply([]byte("[" + channel + "]"))
		case strings.HasSuffix(path, "/channels/123"):
			return reply([]byte(channel))
		}
		for id, m := range d.messages {
			if strings.HasSuffix(path, "/channels/123/messages/"+id) {
				return message(m)
			}
		}
	}

	post := req.Method == http.MethodPost && strings.HasSuffix(path, "/channels/123/messages")
	edit := req.Method == http.MethodPatch && strings.HasSuffix(path, "/channels/123/messages/554")
	if !post && !edit {
		d.t.Fatalf("unexpected Discord route: %s %s", req.Method, path)
	}
	data, err := io.ReadAll(req.Body)
	mustFinance(d.t, err)
	var m discordgo.Message
	var meta struct {
		Mentions *discordgo.MessageAllowedMentions `json:"allowed_mentions"`
	}
	mustFinance(d.t, json.Unmarshal(data, &m))
	mustFinance(d.t, json.Unmarshal(data, &meta))
	a := meta.Mentions
	if a == nil || a.Parse == nil || len(a.Parse)+len(a.Users)+len(a.Roles) != 0 || a.RepliedUser || m.Content != "" || len(m.Embeds) == 0 ||
		bytes.Contains(data, []byte(uxPlayer)) || bytes.Contains(data, []byte(strconv.FormatInt(uxSeed, 10))) {
		d.t.Fatal("unsafe public payload")
	}
	m.ChannelID, m.GuildID, m.Timestamp = "123", "999", d.now
	m.Author = &discordgo.User{ID: uxBot, Bot: true}
	if post {
		m.ID = strconv.Itoa(551 + len(d.posts))
		d.posts = append(d.posts, m.ID)
	} else {
		m.ID = "554"
		if d.messages[m.ID] == nil || m.Embeds[0].Description != d.messages[m.ID].Embeds[0].Description {
			d.t.Fatal("retry changed the reminder")
		}
		d.edits = append(d.edits, m.ID)
		m.Timestamp = d.messages[m.ID].Timestamp
	}
	d.messages[m.ID] = &m
	// Discord 側には残るが、Tips と予告の POST 応答だけが失われる。
	if post && (m.Embeds[0].Author != nil || strings.Contains(m.Embeds[0].Description, "締切30分前")) {
		return nil, io.ErrUnexpectedEOF
	}
	return message(&m)
}

type uxDelivery struct {
	t           *testing.T
	db          *sql.DB
	rest        *uxDiscord
	client      interfaces.RacingDiscordSession
	read        *usecase.RacingRead
	game        *usecase.RacingFinance
	operations  *usecase.RacingOperations
	interaction int
}

// 1接続のセッション時計だけを進め、DB の UTC_TIMESTAMP(6) と投稿日時を揃える。
func (x *uxDelivery) at(day, hour, minute, second int) time.Time {
	x.t.Helper()
	at := time.Date(2026, 1, day, hour, minute, second, 0, usecase.RacingJST())
	_, err := x.db.ExecContext(x.t.Context(), "SET SESSION timestamp = ?", at.Unix())
	mustFinance(x.t, err)
	now, err := racingDatabaseTime(x.t.Context(), x.db)
	if err != nil || !now.Equal(at) {
		x.t.Fatalf("session clock %v, want %v: %v", now, at, err)
	}
	x.rest.now = at
	return at
}

func (x *uxDelivery) run() {
	x.t.Helper()
	// 毎回、新しいワーカーが前のワーカーの DB 記録だけを引き継ぐ。
	w := interfaces.RacingDeliveryWorker{Store: NewRacingDeliveryRepository(x.db), Reader: x.read, Client: x.client,
		Guild: "999", Channel: "123", Messages: true, ValidateMessage: interfaces.NewRacingMessageValidator(x.client, uxBot)}
	mustFinance(x.t, w.RunOnce(x.t.Context()))
}

func (x *uxDelivery) command(name string, options ...string) string {
	x.t.Helper()
	admin := interfaces.NewRacingAdminDiscord(NewRacingFinanceRepository(x.db), nil, NewRacingAdminJobRepository(x.db), nil, []string{"999"}, nil)
	admin.SetDeliveryDiagnostics(NewRacingDeliveryRepository(x.db))
	handle, root, user := admin.Handle, "race-admin", "991"
	if name == "next" {
		handle, root, user = interfaces.NewRacingDiscord(x.read, x.game, "999").Handle, "race", uxPlayer
	}
	sub := &discordgo.ApplicationCommandInteractionDataOption{Name: name, Type: discordgo.ApplicationCommandOptionSubCommand}
	for i := 0; i < len(options); i += 2 {
		sub.Options = append(sub.Options, &discordgo.ApplicationCommandInteractionDataOption{Name: options[i], Type: discordgo.ApplicationCommandOptionString, Value: options[i+1]})
	}
	event := &discordgo.Interaction{GuildID: "999", ChannelID: "456", Type: discordgo.InteractionApplicationCommand,
		Data:   discordgo.ApplicationCommandInteractionData{Name: root, Options: []*discordgo.ApplicationCommandInteractionDataOption{sub}},
		Member: &discordgo.Member{User: &discordgo.User{ID: user}}}
	if root == "race-admin" {
		event.Member.Permissions = discordgo.PermissionAdministrator
	}
	send := func() *horseProfileClient {
		x.t.Helper()
		x.interaction++
		event.ID = strconv.Itoa(x.interaction)
		out := new(horseProfileClient)
		ok, err := handle(x.t.Context(), out, &discordgo.InteractionCreate{Interaction: event})
		if !ok || err != nil || !out.private || out.text == "" {
			x.t.Fatalf("%s %s: private response missing: %v", root, name, err)
		}
		return out
	}
	out := send()
	if len(options) == 0 {
		return out.text
	}
	if len(out.buttons) != 1 {
		x.t.Fatalf("%s: expected confirmation: %s", name, out.text)
	}
	button := out.buttons[0].(discordgo.ActionsRow).Components[0].(discordgo.Button)
	event.Type = discordgo.InteractionMessageComponent
	event.Data = discordgo.MessageComponentInteractionData{ComponentType: discordgo.ButtonComponent, CustomID: button.CustomID}
	return send().text
}

func (x *uxDelivery) retry(key, id string) {
	x.t.Helper()
	if got := x.command("delivery-retry", "job", key, "message-id", id); !strings.Contains(got, "設定を確定しました") {
		x.t.Fatal(key, got)
	}
}

func (x *uxDelivery) job(key, status, failure, id string, published int64, uncertain bool) {
	x.t.Helper()
	var gotStatus, gotFailure, gotID string
	var gotPublished int64
	var gotUncertain bool
	err := x.db.QueryRowContext(x.t.Context(), `SELECT status,last_error,message_id,published_us,send_uncertain
		FROM racing_delivery_jobs WHERE job_key=? AND destination='123' AND lease_token='' AND lease_until_us=0`, key).
		Scan(&gotStatus, &gotFailure, &gotID, &gotPublished, &gotUncertain)
	mustFinance(x.t, err)
	if gotStatus != status || gotFailure != failure || gotID != id || gotPublished != published || gotUncertain != uncertain {
		x.t.Fatalf("%s: %s/%s id=%s published=%d uncertain=%t", key, gotStatus, gotFailure, gotID, gotPublished, gotUncertain)
	}
}

func newUXDelivery(t *testing.T, variable string) *uxDelivery {
	t.Helper()
	ctx := t.Context()
	db := p5Database(t, variable)
	db.SetMaxOpenConns(1)
	rest := &uxDiscord{t: t, messages: map[string]*discordgo.Message{}}
	session, err := discordgo.New("Bot isolated-ux")
	mustFinance(t, err)
	session.Client = &http.Client{Transport: rest}
	store := NewRacingFinanceRepository(db)
	game := usecase.NewRacingFinanceWithSeedSource(store, true, func() (int64, error) { return uxSeed, nil })
	x := &uxDelivery{t: t, db: db, rest: rest, client: interfaces.RacingDiscordSession{Session: session, ApplicationID: uxApp, BotUserID: uxBot},
		read: usecase.NewRacingRead(NewRacingReadRepository(db)), game: game, operations: usecase.NewRacingOperations(store, game), interaction: 1000}
	week := racing.WeekStart(x.at(5, 20, 0, 0))
	master, err := racing.GenerateMasterVersion(7301, racing.V9MasterVersion)
	mustFinance(t, err)
	repo := NewRacingRepository(db)
	mustFinance(t, repo.Initialize(ctx, master))
	schedule, err := racing.GenerateScheduleVersion(ctx, master, week, 100, nil, racing.SlotScheduleVersion, nil)
	mustFinance(t, err)
	mustFinance(t, repo.Confirm(ctx, schedule, time.Time{}))
	actor := func(id string) usecase.RacingAdminActor {
		return usecase.RacingAdminActor{GuildID: "999", UserID: "991", InteractionID: id}
	}
	mustFinance(t, store.SaveRacingSettings(ctx, usecase.RacingSettings{GuildID: "999", ChannelID: "123", Notifications: true}, actor("101")))
	preview, err := store.PreviewRacingActivation(ctx)
	mustFinance(t, err)
	mustFinance(t, store.ConfirmRacingActivation(ctx, preview, actor("102")))
	// 隔離 DB でのみ現行の承認済みプロファイルを使用する。
	plan, err := store.PreviewStandardAdmin(ctx, "999", "enable")
	mustFinance(t, err)
	_, err = store.ApplyStandardAdmin(ctx, plan, actor("103"))
	mustFinance(t, err)
	_, err = x.operations.Reconcile(ctx, true)
	mustFinance(t, err)
	x.at(5, 21, 0, 0)
	status, err := x.operations.Reconcile(ctx, true)
	mustFinance(t, err)
	if status.LatestRace.ID != uxCurrent || status.LatestRace.State != usecase.BettingOpen {
		t.Fatal("next race did not open before Discord delivery")
	}
	x.run()
	if len(rest.posts) != 1 {
		t.Fatal("expected only the result before the five-minute gate")
	}
	opened := x.at(5, 21, 5, 0)
	x.run()
	if len(rest.posts) != 2 || !strings.Contains(rest.messages["551"].Embeds[0].Description, uxPrevious) ||
		!rest.messages["552"].Timestamp.Equal(opened) ||
		!strings.Contains(rest.messages["552"].Embeds[0].Description, uxCurrent) {
		t.Fatal("expected previous result then one opening card", x.command("delivery"))
	}
	// 実際に送信した本文・ID は残し、公開時刻の列がなかった旧版の行を再現する。
	res, err := db.ExecContext(ctx, `UPDATE racing_delivery_jobs SET published_us=0
		WHERE kind IN ('result','open') AND status='done' AND published_us>0`)
	mustFinance(t, err)
	n, err := res.RowsAffected()
	if err != nil || n != 2 {
		t.Fatal("missing initial publication checkpoints", n, err)
	}

	x.at(6, 8, 59, 59)
	if !strings.Contains(x.command("tips"), "予想Tips：off") || !strings.Contains(x.command("tips", "mode", "sequential"), "順繰り") {
		t.Fatal("tips activation")
	}
	x.at(6, 9, 10, 0)
	x.run()
	x.run()
	x.job(uxTip, "failed", "uncertain", "", 0, true)
	if len(rest.posts) != 3 || rest.messages["553"].Embeds[0].Author == nil || rest.messages["553"].Embeds[0].Author.Name != "🏇 SFS Racing Tips No.001" {
		t.Fatal("missing or duplicated tip")
	}
	x.at(6, 11, 55, 0)
	x.run()
	x.job(uxReminder, "pending", "dependency_wait", "", 0, false)
	summary := x.command("delivery")
	for _, want := range []string{"前競走 " + uxPrevious, "previous_result_unproven", "message_verification_needed", "失敗: " + uxTip} {
		if !strings.Contains(summary, want) {
			t.Fatal("missing mixed diagnosis", want, summary)
		}
	}
	if next := x.command("next"); !strings.Contains(next, uxCurrent) || !strings.Contains(next, "発売中") {
		t.Fatal("manual card delayed by delivery", next)
	}
	// 両方の照合が未解決でも、別々の単勝を通常の取引経路で購入できる。
	mustFinance(t, game.Join(ctx, uxPlayer, "104", usecase.FGBConsentVersion))
	card := status.LatestRace
	if card.Standard == nil || !card.Standard.Multi || len(card.Standard.Rules) == 0 || len(card.Entries) < 2 || card.PurchaseLimit() != 1000 {
		t.Fatal("multi-win fixture unavailable")
	}
	rule := card.Standard.Rules[0]
	if rule.Kind != racing.TicketWin {
		t.Fatal("expected win quotes")
	}
	for i, e := range card.Entries[:2] {
		_, err = game.PurchaseStandard(ctx, usecase.FinanceBet{RaceID: uxCurrent, User: uxPlayer, Interaction: strconv.Itoa(105 + i),
			Kind: rule.Kind, Selection: []int{e.HorseID}, Stake: 10, ExpectedOddsTenths: e.OddsTenths,
			ExpectedRuleVersion: rule.Version, ExpectedOddsVersion: rule.ModelVersion})
		mustFinance(t, err)
	}
	return x
}

func TestRacingUXWaitingMariaDB(t *testing.T) {
	x := newUXDelivery(t, "SFS_RACING_UX_TEST_DSN")
	// 同じ Bot、同じチャンネルでも前結果は Tips の送信証明にならない。
	x.retry(uxTip, "551")
	x.run()
	x.job(uxTip, "failed", "uncertain", "551", 0, true)
	x.at(6, 11, 55, 1)
	x.retry(uxTip, "553")
	x.run()
	x.job(uxTip, "done", "", "553", x.rest.messages["553"].Timestamp.UnixMicro(), false)
	x.job(uxReminder, "pending", "dependency_wait", "", 0, false)
	x.job("result:"+uxPrevious+":123", "done", "", "551", 0, false)
	if got := x.command("tips"); !strings.Contains(got, "No.001（2026-01-06 09:10 JST）") ||
		!strings.Contains(got, "投稿済み 1/") || !strings.Contains(got, "照合保留 0件") {
		t.Fatal("proof time or rotation", got)
	}
	x.finish("deadline", "")
	if len(x.rest.posts) != 5 || len(x.rest.edits) != 0 {
		t.Fatal("unexpected resend", x.rest.posts, x.rest.edits)
	}
}

func (x *uxDelivery) finish(reminderReason, reminderID string) {
	x.t.Helper()
	ctx := x.t.Context()
	before := len(x.rest.posts)
	x.at(6, 12, 25, 0)
	status, err := x.operations.Reconcile(ctx, true)
	mustFinance(x.t, err)
	if status.LatestRace.ID != uxCurrent || status.LatestRace.State != usecase.BettingClosed {
		x.t.Fatal("finance missed cutoff")
	}
	x.run()
	x.run()
	x.job(uxReminder, "done", reminderReason, reminderID, 0, false)
	if len(x.rest.posts) != before+1 {
		x.t.Fatal("cutoff count", x.rest.posts)
	}
	last := x.rest.messages[x.rest.posts[before]]
	if !strings.HasPrefix(last.Embeds[0].Description, "**投票締切**") || len(last.Components) != 0 {
		x.t.Fatal("missing buttonless cutoff notice")
	}
	// Discord を動かさないまま、競走確定・精算・次の発売が完了する。
	settled := x.at(6, 12, 30, 0)
	status, err = x.operations.Reconcile(ctx, true)
	mustFinance(x.t, err)
	audit, err := x.game.Audit(ctx)
	mustFinance(x.t, err)
	if status.LatestRace.ID != "2026-01-05/04" || status.LatestRace.State != usecase.BettingOpen ||
		audit.OpenTickets != 0 || p5Count(x.t, x.db, `SELECT COUNT(*) FROM racing_tickets WHERE race_id=? AND ticket_state IN ('won','lost')`, uxCurrent) != 2 {
		x.t.Fatal("settlement or next sale delayed", audit)
	}
	// 公開結果が確定した後も、購入者の同意や運用者の告知設定を配送から変更しない。
	x.run()
	x.run()
	if len(x.rest.posts) != before+2 {
		x.t.Fatal("unexpected posts after settlement", x.rest.posts)
	}
	x.job("result:"+uxCurrent+":123", "done", "", x.rest.posts[before+1], settled.UnixMicro(), false)
	mustFinance(x.t, NewRacingDeliveryRepository(x.db).ReconcileDM(ctx, "999"))
	store := NewRacingFinanceRepository(x.db)
	dm, err := store.RacingDMSetting(ctx, uxPlayer)
	mustFinance(x.t, err)
	pnl, err := store.RacingPNLEnabled(ctx)
	mustFinance(x.t, err)
	if dm || pnl || p5Count(x.t, x.db, "SELECT COUNT(*) FROM racing_dm_delivery_jobs") != 0 ||
		p5Count(x.t, x.db, `SELECT COUNT(*) FROM racing_delivery_jobs WHERE kind LIKE 'race_pnl%'`) != 0 {
		x.t.Fatal("delivery changed disclosure settings")
	}
}
