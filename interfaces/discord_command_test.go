package interfaces

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"testing"

	"github.com/FEATO-org/support-feato-system/domain/model"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
	"github.com/go-sql-driver/mysql"
)

const commandSecret = "FIXTURE_PRIVATE_DO_NOT_LOG"

type fakeSystemUserCreator struct {
	calls                    int
	user, guild, sheet, name string
	err                      error
}

func (f *fakeSystemUserCreator) CreateSystemUser(_ context.Context, user, guild, sheet, name string) (*model.SystemUser, error) {
	f.calls++
	f.user, f.guild, f.sheet, f.name = user, guild, sheet, name
	return &model.SystemUser{}, f.err
}

type fakeCommandGenerator struct{ err error }

func (f fakeCommandGenerator) Generate(c *model.Character) (*model.Character, error) {
	if f.err != nil {
		return nil, f.err
	}
	return model.NewCharacter(c.GetGender(), "山", "やま", "川", "かわ")
}

// 実際の discordgo のシリアライズを通し、外部通信は RoundTripper で置き換える。
type commandTransport struct {
	initial    []discordgo.InteractionResponse
	edits      []discordgo.WebhookEdit
	failMethod string
}

func (f *commandTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	switch {
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/callback"):
		var v discordgo.InteractionResponse
		err = json.Unmarshal(body, &v)
		f.initial = append(f.initial, v)
	case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/messages/@original"):
		var v discordgo.WebhookEdit
		err = json.Unmarshal(body, &v)
		f.edits = append(f.edits, v)
	default:
		panic("unexpected request or followup")
	}
	if err != nil || bytes.Contains(body, []byte(commandSecret)) {
		panic("malformed response or private fixture exposed")
	}
	status, result := http.StatusOK, "{}"
	if r.Method == f.failMethod {
		status, result = http.StatusBadGateway, commandSecret
	}
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Header: make(http.Header), Body: io.NopCloser(strings.NewReader(result))}, nil
}

func commandSession(t *testing.T) (*discordgo.Session, *commandTransport, *bytes.Buffer) {
	t.Helper()
	s, err := discordgo.New("Bot " + commandSecret)
	if err != nil {
		t.Fatal(err)
	}
	wire := &commandTransport{}
	s.Client = &http.Client{Transport: wire}
	if err := s.State.GuildAdd(&discordgo.Guild{ID: "100", Name: commandSecret}); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() {
		log.SetOutput(previous)
		for _, value := range []string{commandSecret, "91478001122334455", "91478001122334456", "SELECT", "mysql://"} {
			if strings.Contains(logs.String(), value) {
				t.Error("sensitive data in interaction log")
			}
		}
	})
	return s, wire, &logs
}

func commandEvent(name string, options ...*discordgo.ApplicationCommandInteractionDataOption) *discordgo.InteractionCreate {
	return &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{
		ID: "91478001122334455", AppID: "999", Token: commandSecret,
		Type: discordgo.InteractionApplicationCommand, GuildID: "100", ChannelID: "200",
		Member: &discordgo.Member{Permissions: discordgo.PermissionAdministrator, User: &discordgo.User{ID: "91478001122334456"}},
		Data:   discordgo.ApplicationCommandInteractionData{Name: name, CommandType: discordgo.ChatApplicationCommand, Options: options},
	}}
}

func (f *commandTransport) checkInitial(t *testing.T, private, deferred bool) string {
	t.Helper()
	if len(f.initial) != 1 {
		t.Fatalf("initial calls: %d", len(f.initial))
	}
	got := f.initial[0]
	kind := discordgo.InteractionResponseChannelMessageWithSource
	if deferred {
		kind = discordgo.InteractionResponseDeferredChannelMessageWithSource
	}
	if got.Type != kind || got.Data == nil || (got.Data.Flags&discordgo.MessageFlagsEphemeral != 0) != private ||
		got.Data.AllowedMentions == nil || len(got.Data.AllowedMentions.Parse) != 0 {
		t.Fatalf("unexpected initial response: %+v", got)
	}
	if !deferred && len(f.edits) != 0 {
		t.Fatal("unexpected edit")
	}
	return got.Data.Content
}

func commandHandlers(ctx context.Context, di DiscordCommandInterfaces) map[string]func(*discordgo.Session, *discordgo.InteractionCreate) {
	handlers := make(map[string]func(*discordgo.Session, *discordgo.InteractionCreate))
	for _, c := range di.Commands() {
		handlers[c.Definition.Name] = func(s *discordgo.Session, i *discordgo.InteractionCreate) { c.Handle(ctx, s, i) }
	}
	return handlers
}

func TestOrdinaryCommandPermissions(t *testing.T) {
	di := NewDiscordCommandInterfaces(nil, nil, nil)
	handlers := commandHandlers(t.Context(), di)
	commands := di.Commands()
	if len(commands) != 3 || len(handlers) != len(commands) {
		t.Fatal("unexpected command count")
	}
	for _, entry := range commands {
		c := entry.Definition
		if c == nil || entry.Handle == nil || handlers[c.Name] == nil {
			t.Fatal("missing command handler")
		}
		if c.Name == "create-system-user" {
			if c.DefaultMemberPermissions == nil || *c.DefaultMemberPermissions != discordgo.PermissionAdministrator || c.DMPermission == nil || *c.DMPermission {
				t.Fatal("create-system-user metadata does not require guild administrator")
			}
		} else if c.DefaultMemberPermissions != nil {
			t.Fatal("public command restricted")
		}
	}
}

func TestSystemUserCommandDeniesBeforeWrite(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*discordgo.Interaction)
	}{
		{"ordinary member", func(i *discordgo.Interaction) {
			i.Member.Permissions = discordgo.PermissionManageGuild
			i.AppPermissions = discordgo.PermissionAdministrator
		}},
		{"DM", func(i *discordgo.Interaction) { i.User = i.Member.User; i.Member = nil; i.GuildID = "" }},
		{"DM context", func(i *discordgo.Interaction) { i.Context = discordgo.InteractionContextBotDM }},
		{"no guild", func(i *discordgo.Interaction) { i.GuildID = "" }},
		{"other guild", func(i *discordgo.Interaction) { i.GuildID = "101" }},
		{"mismatched member", func(i *discordgo.Interaction) { i.Member.GuildID = "101" }},
		{"nil member", func(i *discordgo.Interaction) { i.Member = nil }},
		{"nil user", func(i *discordgo.Interaction) { i.Member.User = nil }},
		{"empty user", func(i *discordgo.Interaction) { i.Member.User.ID = "" }},
		{"invalid user", func(i *discordgo.Interaction) { i.Member.User.ID = "0" }},
		{"bot", func(i *discordgo.Interaction) { i.Member.User.Bot = true }},
		{"empty allowlist", func(*discordgo.Interaction) {}},
		{"missing guild cache", func(*discordgo.Interaction) {}},
		{"unexpected option", func(i *discordgo.Interaction) { i.Data = commandEvent("create-system-user", nil).Data }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, wire, logs := commandSession(t)
			allowed := []string{"100"}
			if tc.name == "empty allowlist" {
				allowed = []string{"", "  ", "invalid"}
			}
			if tc.name == "missing guild cache" {
				s.State = nil
			}
			if tc.name == "other guild" {
				if err := s.State.GuildAdd(&discordgo.Guild{ID: "101", Name: "other"}); err != nil {
					t.Fatal(err)
				}
			}
			users := &fakeSystemUserCreator{}
			h := commandHandlers(t.Context(), NewDiscordCommandInterfaces(nil, nil, users, allowed...))["create-system-user"]
			e := commandEvent("create-system-user")
			tc.change(e.Interaction)
			h(s, e)
			if users.calls != 0 || wire.checkInitial(t, true, false) == "" || !strings.Contains(logs.String(), "failure=") {
				t.Fatal("missing private refusal or unexpected write")
			}
		})
	}
}

func TestSystemUserCommandIgnoresUnrelatedInteractions(t *testing.T) {
	s, wire, _ := commandSession(t)
	users := &fakeSystemUserCreator{}
	h := commandHandlers(t.Context(), NewDiscordCommandInterfaces(nil, nil, users, "100"))["create-system-user"]
	h(s, nil)
	h(s, &discordgo.InteractionCreate{})
	h(s, commandEvent("race"))
	h(s, commandEvent("fgb"))
	h(s, commandEvent(commandSecret))
	for _, change := range []func(*discordgo.Interaction){
		func(i *discordgo.Interaction) { i.Type = discordgo.InteractionPing },
		func(i *discordgo.Interaction) {
			i.Type = discordgo.InteractionMessageComponent
			i.Data = discordgo.MessageComponentInteractionData{}
		},
		func(i *discordgo.Interaction) { i.Data = discordgo.MessageComponentInteractionData{} },
		func(i *discordgo.Interaction) {
			i.Data = discordgo.ApplicationCommandInteractionData{Name: "create-system-user", CommandType: discordgo.UserApplicationCommand}
		},
		func(i *discordgo.Interaction) { i.ID = "" },
		func(i *discordgo.Interaction) { i.AppID = "" },
		func(i *discordgo.Interaction) { i.Token = "" },
	} {
		e := commandEvent("create-system-user")
		change(e.Interaction)
		h(s, e)
	}
	if users.calls != 0 || len(wire.initial)+len(wire.edits) != 0 {
		t.Fatal("handled unrelated or malformed interaction")
	}
}

func TestSystemUserCommandPrivateLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		err                     error
		failMethod, class, text string
	}{
		{"success", nil, "", "", "登録完了"},
		{"duplicate", fmt.Errorf("insert %s: %w", commandSecret, &mysql.MySQLError{Number: 1062, Message: commandSecret}), "", "duplicate", "すでに登録されています。"},
		{"database", &mysql.MySQLError{Number: 1045, Message: "SELECT mysql://" + commandSecret}, "", "registration", commandUnavailable},
		{"other", errors.New("1062 " + commandSecret), "", "registration", commandUnavailable},
		{"acknowledgement failed", nil, http.MethodPost, "response_initial", ""},
		{"edit failed", nil, http.MethodPatch, "response_edit", "登録完了"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, wire, logs := commandSession(t)
			wire.failMethod = tc.failMethod
			users := &fakeSystemUserCreator{err: tc.err}
			handlers := commandHandlers(t.Context(), NewDiscordCommandInterfaces(nil, nil, users, " 100 ", "100"))
			const payload = `{"id":"91478001122334455","application_id":"999","type":2,"guild_id":"100","channel_id":"200","token":"FIXTURE_PRIVATE_DO_NOT_LOG",
				"member":{"permissions":"8","user":{"id":"91478001122334456"}},"data":{"name":"create-system-user","type":1}}`
			var event discordgo.InteractionCreate
			if err := json.Unmarshal([]byte(payload), &event); err != nil {
				t.Fatal(err)
			}
			data, ok := slashCommandData(&event)
			if !ok || handlers[data.Name] == nil {
				t.Fatal("slash command not routed")
			}
			handlers[data.Name](s, &event)
			if wire.checkInitial(t, true, true) != "" {
				t.Fatal("unexpected deferred content")
			}
			if tc.class != "" && !strings.Contains(logs.String(), "failure="+tc.class+" ref=") {
				t.Fatalf("missing %s log", tc.class)
			}
			if tc.failMethod == http.MethodPost {
				if users.calls != 0 || len(wire.edits) != 0 {
					t.Fatal("continued after failed acknowledgement")
				}
				return
			}
			if users.calls != 1 || users.user != "91478001122334456" || users.guild != "100" || users.sheet != "" || users.name != commandSecret {
				t.Fatal("wrong registration target or count")
			}
			if len(wire.edits) != 1 || wire.edits[0].Content == nil || *wire.edits[0].Content != tc.text || wire.edits[0].AllowedMentions == nil {
				t.Fatal("unexpected original-message edit")
			}
		})
	}
}

func TestOrdinaryCommandReplies(t *testing.T) {
	option := func(name string, v any) *discordgo.ApplicationCommandInteractionDataOption {
		return &discordgo.ApplicationCommandInteractionDataOption{Name: name, Type: discordgo.ApplicationCommandOptionString, Value: v}
	}
	for _, tc := range []struct {
		name        string
		e           *discordgo.InteractionCreate
		want, class string
	}{
		{"dice", commandEvent("dice", option("dice-option", "１Ｄ１+２")), "3 (1d1+2)", ""},
		{"character", commandEvent("generate-character", option("gender", "female")), "名前：山川\nふりがな：やまかわ\n性別：female", ""},
		{"optional gender", commandEvent("generate-character"), "名前：山川\nふりがな：やまかわ\n性別：", ""},
		{"missing dice", commandEvent("dice"), "ダイス", "input"},
		{"malformed dice", commandEvent("dice", option("dice-option", commandSecret)), "ダイス", "input"},
		{"nil option", commandEvent("dice", nil), "ダイス", "input"},
		{"wrong type", commandEvent("dice", option("dice-option", 12)), "ダイス", "input"},
		{"gender", commandEvent("generate-character", option("gender", commandSecret)), "性別", "input"},
		{"generator", commandEvent("generate-character"), commandUnavailable, "generator"},
		{"failed public response", commandEvent("dice", option("dice-option", "1d1")), "1 (1d1)", "response_initial"},
		{"failed private response", commandEvent("dice"), "ダイス", "response_initial"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, wire, logs := commandSession(t)
			var gen fakeCommandGenerator
			if tc.class == "generator" {
				gen.err = errors.New(commandSecret)
			}
			if tc.class == "response_initial" {
				wire.failMethod = http.MethodPost
			}
			tc.e.Member.Permissions = 0
			di := NewDiscordCommandInterfaces(usecase.NewDice(), usecase.NewCharacter(gen), nil, "100")
			data, _ := slashCommandData(tc.e)
			commandHandlers(t.Context(), di)[data.Name](s, tc.e)
			private := tc.class == "input" || tc.class == "generator" || tc.name == "failed private response"
			got := wire.checkInitial(t, private, false)
			if !strings.Contains(got, tc.want) || tc.class != "" && !strings.Contains(logs.String(), "failure="+tc.class+" ref=") {
				t.Fatalf("wrong content or classification: %q", got)
			}
		})
	}
}

func TestOrdinaryCommandReplyIsTerminal(t *testing.T) {
	s, wire, logs := commandSession(t)
	event := commandEvent("create-system-user")
	data, _ := slashCommandData(event)
	r := commandRequest{session: s, interaction: event.Interaction, data: data, ctx: t.Context()}
	if !r.deferPrivate() || r.deferPrivate() {
		t.Fatal("invalid acknowledgement state")
	}
	r.reply("登録完了", true)
	r.reply("二度目の応答", false)
	wire.checkInitial(t, true, true)
	if len(wire.edits) != 1 || strings.Count(logs.String(), "failure=response_state") != 2 {
		t.Fatal("a second initial response or followup was not suppressed")
	}
}
