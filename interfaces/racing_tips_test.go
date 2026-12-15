package interfaces

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type racingTestTipsStore struct {
	adminTestStore
	changes     []string
	statusReads int
}

func (s *racingTestTipsStore) SetRacingTips(_ context.Context, mode string, actor usecase.RacingAdminActor) error {
	if actor.GuildID != "100" || actor.UserID != "300" || actor.InteractionID != "905" {
		return errors.New("wrong actor")
	}
	s.changes = append(s.changes, mode)
	return nil
}

func (s *racingTestTipsStore) RacingTipsStatus(_ context.Context, guild string) (usecase.RacingTipStatus, error) {
	s.statusReads++
	slot := time.Date(2027, 1, 4, 9, 0, 0, 0, usecase.RacingJST())
	return usecase.RacingTipStatus{
		Mode: usecase.TipsOff, Today: "No.001 done", Cycle: 2, Registered: 52, Active: 49, Posted: 12,
		Last: 1, LastAt: slot.UTC(), Next: slot.AddDate(0, 0, 1), Held: 1,
	}, nil
}

func TestRacingTipsAdmin(t *testing.T) {
	def := RacingAdminCommand()
	i := slices.IndexFunc(def.Options, func(o *discordgo.ApplicationCommandOption) bool { return o.Name == "tips" })
	if i < 0 || len(def.Options) > 25 || *def.DMPermission || *def.DefaultMemberPermissions != discordgo.PermissionAdministrator {
		t.Fatal("tips command definition or scope")
	}
	args := def.Options[i].Options
	if len(args) != 1 || args[0].Name != "mode" || args[0].Required || len(args[0].Choices) != 3 {
		t.Fatal("mode should be a single optional choice")
	}
	for i, mode := range []string{"sequential", "random", "off"} {
		if args[0].Choices[i].Value != mode {
			t.Fatal("unexpected option", i)
		}
	}
	store := &racingTestTipsStore{}
	store.settings.GuildID = "100"
	prompts := new(adminTestConfirm)
	makeAdmin := func() *RacingAdminDiscord {
		return NewRacingAdminDiscord(store, nil, prompts, nil, []string{"100", "101"}, nil)
	}
	c := new(racingFakeDiscord)
	handle := func(event *discordgo.InteractionCreate) {
		t.Helper()
		if handled, err := makeAdmin().Handle(t.Context(), c, event); !handled || err != nil || !c.private {
			t.Fatalf("admin response: %v %v %+v", handled, err, c)
		}
	}
	mode := func(value string) *discordgo.ApplicationCommandInteractionDataOption {
		return &discordgo.ApplicationCommandInteractionDataOption{Name: "mode", Type: discordgo.ApplicationCommandOptionString, Value: value}
	}
	for _, guild := range []string{"", "101", "102", "100"} {
		cmd := racingCommand("300", "race-admin", "tips", mode("sequential"))
		cmd.GuildID = guild
		if guild != "100" {
			cmd.Member.Permissions = discordgo.PermissionAdministrator
		}
		handle(cmd)
		if len(c.buttons) > 0 {
			t.Fatal("unauthorized preview")
		}
	}
	for _, opts := range [][]*discordgo.ApplicationCommandInteractionDataOption{{mode("manual")}, {mode("off"), mode("random")}, {nil}} {
		cmd := racingCommand("300", "race-admin", "tips", opts...)
		cmd.Member.Permissions = discordgo.PermissionAdministrator
		handle(cmd)
		if len(c.buttons) > 0 {
			t.Fatal("invalid option accepted")
		}
	}
	status := racingCommand("300", "race-admin", "tips")
	status.Member.Permissions = discordgo.PermissionAdministrator
	store.settings.GuildID = ""
	handle(status)
	if store.statusReads != 0 {
		t.Fatal("unconfigured status exposed")
	}
	store.settings.GuildID = "100"
	handle(status)
	for _, want := range []string{"off", "次回定時：2027-01-05 09:00", "登録 52件", "投稿可能 49件", "第2巡", "12/49件", "照合保留 1件", "No.001（2027-01-04 09:00 JST）", "本日：No.001 done"} {
		if !strings.Contains(c.text, want) {
			t.Fatalf("missing %q: %s", want, c.text)
		}
	}
	cmd := racingCommand("300", "race-admin", "tips", mode("random"))
	cmd.Member.Permissions = discordgo.PermissionAdministrator
	handle(cmd)
	token := racingButton(t, c)
	if !strings.Contains(c.text, "ランダム") || !strings.Contains(c.text, "次の09:00") {
		t.Fatal(c.text)
	}
	other := racingClick("301", "904", token)
	other.Member.Permissions = discordgo.PermissionAdministrator
	handle(other)
	click := racingClick("300", "905", token)
	handle(click)
	if len(store.changes) != 0 {
		t.Fatal("preview or foreign confirmation wrote settings")
	}
	click.Member.Permissions = discordgo.PermissionAdministrator
	handle(click)
	click.ID = "906"
	handle(click)
	if !slices.Equal(store.changes, []string{"random"}) || store.saves != 0 {
		t.Fatalf("writes %+v", store)
	}
}

type tipsHTTP func(*http.Request) (*http.Response, error)

func (f tipsHTTP) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestRacingTipsDiscordEmbedAndProof(t *testing.T) {
	session, err := discordgo.New("Bot fixture")
	if err != nil {
		t.Fatal(err)
	}
	client := RacingDiscordSession{Session: session, ApplicationID: "11", BotUserID: "44"}
	_, catalog, err := usecase.RacingTipCatalog(usecase.RacingTipRules{Master: "2", Schedule: "4", Engine: "1", Config: "2"})
	if err != nil || len(catalog) == 0 {
		t.Fatal(err)
	}
	slot := time.Date(2027, 1, 4, 9, 0, 0, 0, usecase.RacingJST())
	tip := usecase.RacingTipDelivery{Slot: slot, Message: catalog[0].Message()}
	posted := discordgo.Message{ID: "33", ChannelID: "22", Timestamp: slot.Add(time.Minute), Author: &discordgo.User{ID: "44", Bot: true}}
	posts, reads := 0, 0
	session.Client = &http.Client{Transport: tipsHTTP(func(req *http.Request) (*http.Response, error) {
		var body string
		switch {
		case req.Method == "POST" && strings.HasSuffix(req.URL.Path, "/channels/22/messages"):
			posts++
			var payload struct {
				Content  string
				Embeds   []*discordgo.MessageEmbed
				Mentions *discordgo.MessageAllowedMentions `json:"allowed_mentions"`
			}
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			if payload.Content != "" || payload.Mentions == nil || payload.Mentions.Parse == nil || len(payload.Mentions.Parse) > 0 ||
				len(payload.Mentions.Users) > 0 || len(payload.Mentions.Roles) > 0 || payload.Mentions.RepliedUser || len(payload.Embeds) != 1 {
				t.Fatal("mentions/content not suppressed")
			}
			e := payload.Embeds[0]
			if e.Author == nil || e.Author.Name != "🏇 SFS Racing Tips No.001" || e.Title != "競走馬を構成する5つの能力" ||
				e.Description != catalog[0].Body || e.Footer == nil || e.Footer.Text != "FEATO Racing Association ｜ 予想のヒント" {
				t.Fatalf("wrong embed: %+v", e)
			}
			posted.Embeds = payload.Embeds
			body = `{"id":"33","channel_id":"22"}`
		case req.Method == "GET" && strings.HasSuffix(req.URL.Path, "/channels/22"):
			body = `{"id":"22","guild_id":"55","type":0}`
		case req.Method == "GET" && strings.HasSuffix(req.URL.Path, "/channels/22/messages/33"):
			reads++
			data, err := json.Marshal(posted)
			if err != nil {
				t.Fatal(err)
			}
			body = string(data)
		default:
			t.Fatalf("unexpected request %s %s", req.Method, req.URL.Path)
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Request: req, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	if id, err := client.SendRacingTip(t.Context(), "22", tip.Message); id != "33" || err != nil {
		t.Fatalf("send %q %v", id, err)
	}
	verify := func(guild string, ok bool) {
		t.Helper()
		at, err := client.VerifyRacingTip(t.Context(), guild, "22", "33", tip)
		if (err == nil) != ok || ok && !at.Equal(posted.Timestamp) {
			t.Fatalf("verification %v %v", at, err)
		}
	}
	verify("55", true)
	verify("56", false)
	posted.Author.ID = "11"
	verify("55", false)
	posted.Author.ID = "44"
	posted.Timestamp = slot.AddDate(0, 0, -1)
	verify("55", false)
	posted.Timestamp = slot.Add(usecase.RacingTipWindow)
	verify("55", false)
	posted.Timestamp = slot
	posted.Embeds[0].Description += "!"
	verify("55", false)
	if posts != 1 || reads != 5 {
		t.Fatalf("proof must be read-only %d %d", posts, reads)
	}
}

func TestRacingTipSendNoImplicitRetry(t *testing.T) {
	for _, status := range []int{400, 401, 403, 500, 502, 504} {
		session, err := discordgo.New("Bot fixture")
		if err != nil {
			t.Fatal(err)
		}
		calls := 0
		session.Client = &http.Client{Transport: tipsHTTP(func(req *http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: status, Header: make(http.Header), Request: req, Body: io.NopCloser(strings.NewReader(`{"message":"fixture"}`))}, nil
		})}
		_, err = (RacingDiscordSession{Session: session}).SendRacingTip(t.Context(), "22", usecase.RacingTipMessage{Body: "テスト"})
		want := ErrRacingNarrationUncertain
		switch status {
		case 400:
			want = errRacingTipRejected
		case 401, 403:
			want = ErrRacingDeliveryPermission
		}
		if calls != 1 || !errors.Is(err, want) {
			t.Fatalf("status %d: %d calls %v", status, calls, err)
		}
	}
}
