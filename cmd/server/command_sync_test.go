package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/config"
	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

// DiscordGo の実際の JSON 変換・HTTP 呼出し・再試行設定を通す。外部接続しない。
type commandWire struct {
	t      *testing.T
	guild  string
	dbErr  error
	remote map[string][]*discordgo.ApplicationCommand
	calls  []string
	seq    int
	header http.Header
	hook   func(*http.Request, string, []*discordgo.ApplicationCommand) (int, string, error)
}

func (w *commandWire) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		defer req.Body.Close()
	}
	if _, bounded := req.Context().Deadline(); !bounded || req.Context().Err() != nil {
		w.t.Error("unbounded or canceled command request")
	}
	_, tail, ok := strings.Cut(req.URL.Path, "/applications/22/guilds/")
	guild, path, match := strings.Cut(tail, "/commands")
	if !ok || !match || guild != "100" && guild != "200" {
		w.t.Fatalf("unexpected command endpoint: %s", req.URL.Path)
	}
	var payload []*discordgo.ApplicationCommand
	switch req.Method {
	case http.MethodGet:
		w.calls = append(w.calls, "list:"+guild)
	case http.MethodPut:
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil || len(payload) != 4 && len(payload) != 6 {
			w.t.Fatalf("incomplete PUT: %v", err)
		}
		var names []string
		for _, c := range payload {
			if c == nil || c.ID+c.ApplicationID+c.GuildID+c.Version != "" || c.Type != discordgo.ChatApplicationCommand {
				w.t.Fatal("incorrect DTO")
			}
			names = append(names, c.Name)
			if c.Name == "race-admin" || c.Name == "create-system-user" {
				if c.DMPermission == nil || *c.DMPermission || c.DefaultMemberPermissions == nil || *c.DefaultMemberPermissions != discordgo.PermissionAdministrator {
					w.t.Fatal("lost command permissions")
				}
			}
			if c.Name == "race" && !slices.ContainsFunc(c.Options, func(o *discordgo.ApplicationCommandOption) bool {
				return o.Name == "bet" && len(o.Options) >= 3 && len(o.Options[0].Choices) != 0
			}) {
				w.t.Fatal("lost nested racing options")
			}
			w.seq++
			c.ApplicationID, c.GuildID, c.ID = "22", guild, strconv.Itoa(1000+w.seq)
		}
		expect := "create-system-user,dice,generate-character,race-admin"
		if len(payload) == 6 {
			expect = "create-system-user,dice,fgb,generate-character,race,race-admin"
		}
		if strings.Join(names, ",") != expect {
			w.t.Fatalf("command order or names: %v", names)
		}
		w.calls = append(w.calls, fmt.Sprintf("put:%s:%d", guild, len(payload)))
		slices.Reverse(payload)
	case http.MethodDelete:
		id := strings.TrimPrefix(path, "/")
		if !config.ValidDiscordID(id) {
			w.t.Fatal("invalid delete")
		}
		w.calls = append(w.calls, "delete:"+guild+":"+id)
	default:
		w.t.Fatalf("unexpected method %s", req.Method)
	}
	status, body := 0, ""
	if w.hook != nil {
		var err error
		status, body, err = w.hook(req, guild, payload)
		if err != nil {
			return nil, err
		}
	}
	if status == 0 {
		status = http.StatusOK
		if req.Method == http.MethodPut {
			w.remote[guild] = payload
		}
		body = wireJSON(w.remote[guild])
		if req.Method == http.MethodDelete {
			status, body = 204, ""
		}
	}
	return &http.Response{StatusCode: status, Status: fmt.Sprintf("%d secret-status", status),
		Header: w.header, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
}

func wireJSON(v any) string {
	body, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(body)
}

func (w *commandWire) expect(t *testing.T, calls string) {
	t.Helper()
	if got := strings.Join(w.calls, " "); got != calls {
		t.Fatalf("calls=%q want %q", got, calls)
	}
	w.calls = nil
}

func (w *commandWire) settings(context.Context) (usecase.RacingSettings, error) {
	return usecase.RacingSettings{GuildID: w.guild}, w.dbErr
}

func testRoutes(s *commandSync) racingCommands {
	return racingCommands{client: s.client, allowed: s.allowed, settings: s.settings,
		admin:      interfaces.NewRacingAdminDiscord(nil, nil, nil, nil, s.allowed, nil),
		newAdapter: func(guild string) *interfaces.RacingDiscord { return interfaces.NewRacingDiscord(nil, nil, guild) },
	}
}

func testEntries(r racingCommands) []interfaces.DiscordCommand {
	return r.entries(ordinaryCommands(nil, r.allowed))
}

func newSyncFixture(t *testing.T) (*commandSync, *commandWire) {
	t.Helper()
	session, err := discordgo.New("Bot secret-token")
	if err != nil {
		t.Fatal(err)
	}
	wire := &commandWire{t: t, guild: "100", remote: map[string][]*discordgo.ApplicationCommand{"100": {}, "200": {}}}
	session.State.User = &discordgo.User{ID: "11"}
	session.Client = &http.Client{Transport: wire}
	s := &commandSync{
		allowed: []string{"200", "100"}, settings: wire.settings, applied: map[string][]commandReceipt{},
		client: interfaces.RacingDiscordSession{Session: session, ApplicationID: "22"},
	}
	s.registry, err = buildRegistry(testEntries(testRoutes(s)))
	if err != nil {
		t.Fatal(err)
	}
	return s, wire
}

func syncContext(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestCommandRegistryRejectsIncompleteDefinitions(t *testing.T) {
	s, _ := newSyncFixture(t)
	for _, mutate := range []func([]interfaces.DiscordCommand) []interfaces.DiscordCommand{
		func(es []interfaces.DiscordCommand) []interfaces.DiscordCommand { return nil },
		func(es []interfaces.DiscordCommand) []interfaces.DiscordCommand { return es[1:] },
		func(es []interfaces.DiscordCommand) []interfaces.DiscordCommand { return es[:len(es)-1] },
		func(es []interfaces.DiscordCommand) []interfaces.DiscordCommand { return append(es, es[0]) },
		func(es []interfaces.DiscordCommand) []interfaces.DiscordCommand { es[0].Definition = nil; return es },
		func(es []interfaces.DiscordCommand) []interfaces.DiscordCommand { es[0].Handle = nil; return es },
		func(es []interfaces.DiscordCommand) []interfaces.DiscordCommand {
			es[0].Definition.Name = " "
			return es
		},
		func(es []interfaces.DiscordCommand) []interfaces.DiscordCommand {
			es[0].Definition.Type = discordgo.UserApplicationCommand
			return es
		},
		func(es []interfaces.DiscordCommand) []interfaces.DiscordCommand {
			es[0].Definition.Options[0] = nil
			return es
		},
	} {
		if _, err := buildRegistry(mutate(testEntries(testRoutes(s)))); !errors.Is(err, errRegistry) {
			t.Fatal("accepted an incomplete or ambiguous registry")
		}
	}
	items := testEntries(testRoutes(s))
	d := items[0].Definition
	d.ID, d.ApplicationID, d.GuildID, d.Version = "1", "2", "3", "4"
	slices.Reverse(items)
	reg, err := buildRegistry(items)
	if err != nil || d.ID != "1" || wireJSON(reg.all) != wireJSON(s.registry.all) || wireJSON(reg.core) != wireJSON(s.registry.core) {
		t.Fatal("unstable registry or server-managed fields retained")
	}
}

func TestCommandSyncScopesPartialFailuresAndRestart(t *testing.T) {
	s, w := newSyncFixture(t)
	ctx := syncContext(t)
	pass := func(wantErr bool, calls string) {
		t.Helper()
		if err := s.reconcile(ctx); (err != nil) != wantErr {
			t.Fatalf("reconcile error=%t", err != nil)
		}
		w.expect(t, calls)
	}
	w.dbErr = errors.New("secret SQL")
	pass(true, "")
	w.dbErr = nil
	// 前プロセスが残した旧公開コマンドは通常＋管理の PUT で整理する。
	w.remote["200"] = []*discordgo.ApplicationCommand{{ID: "77", ApplicationID: "22", GuildID: "200", Name: "race", Type: 1}}
	pass(false, "list:100 list:200 put:100:6 put:200:4")
	pass(false, "")
	w.guild = "200"
	w.dbErr = errors.New("secret DSN")
	pass(true, "")
	w.dbErr = nil
	w.hook = func(r *http.Request, g string, _ []*discordgo.ApplicationCommand) (int, string, error) {
		if r.Method == "PUT" && g == "200" {
			return 503, `{"message":"secret-response"}`, nil
		}
		return 0, "", nil
	}
	pass(true, "list:200 list:100 put:200:6")
	if len(w.remote["100"]) != 6 || len(s.applied["100"]) != 6 || len(s.applied["200"]) != 0 {
		t.Fatal("removed old target or claimed a failed write")
	}
	w.hook = func(r *http.Request, g string, _ []*discordgo.ApplicationCommand) (int, string, error) {
		if r.Method == "PUT" && g == "100" {
			return 503, "{}", nil
		}
		return 0, "", nil
	}
	pass(true, "list:200 list:100 put:200:6 put:100:4")
	w.hook = nil
	pass(false, "list:100 put:100:4")
	pass(false, "")
	w.guild = ""
	pass(false, "list:200 put:200:4")
	w.guild = "999"
	pass(false, "")
	w.guild = "100"
	pass(false, "list:100 put:100:6")
	w.guild = "999"
	pass(false, "list:100 put:100:4")
	w.guild = "invalid"
	pass(true, "")
	w.guild = "200"
	// 情報を引き継がない新しい同期責任者は全許可 Guild を再同期する。
	fresh, _ := newSyncFixture(t)
	fresh.client, fresh.settings = s.client, s.settings
	s = fresh
	pass(false, "list:200 list:100 put:200:6 put:100:4")
}

func TestCommandScopeChangesDuringSync(t *testing.T) {
	for _, dbError := range []bool{true, false} {
		s, w := newSyncFixture(t)
		ctx := syncContext(t)
		if err := s.reconcile(ctx); err != nil {
			t.Fatal(err)
		}
		w.calls = nil
		w.guild = "200"
		w.hook = func(r *http.Request, g string, _ []*discordgo.ApplicationCommand) (int, string, error) {
			if r.Method == "PUT" && g == "200" {
				if dbError {
					w.dbErr = errors.New("database unavailable")
				} else {
					w.guild = "100"
				}
			}
			return 0, "", nil
		}
		if s.reconcile(ctx) == nil {
			t.Fatal("stale write")
		}
		w.expect(t, "list:200 list:100 put:200:6")
		w.hook = nil
		w.dbErr = nil
		if err := s.reconcile(ctx); err != nil {
			t.Fatal(err)
		}
		if dbError {
			w.expect(t, "list:100 put:100:4")
		} else {
			w.expect(t, "list:200 put:200:4")
		}
	}
}

func TestCommandSyncRefusesUnmanagedCommands(t *testing.T) {
	for _, d := range []*discordgo.ApplicationCommand{
		{ID: "55", ApplicationID: "22", GuildID: "200", Type: 1, Name: "secret-other"},
		{ID: "55", ApplicationID: "22", GuildID: "200", Type: 2, Name: "race"},
		{ID: "55", ApplicationID: "22", GuildID: "200", Type: 3, Name: "dice"},
	} {
		s, w := newSyncFixture(t)
		w.remote["200"] = []*discordgo.ApplicationCommand{d}
		if !errors.Is(s.reconcile(syncContext(t)), errUnmanaged) || !s.halted {
			t.Fatal("ownership not checked")
		}
		_ = s.reconcile(syncContext(t))
		w.expect(t, "list:100 list:200")
	}
}

func TestCommandSyncUnverifiedResultsNeverOwned(t *testing.T) {
	for _, bad := range []func([]*discordgo.ApplicationCommand) []*discordgo.ApplicationCommand{
		func(d []*discordgo.ApplicationCommand) []*discordgo.ApplicationCommand { return nil },
		func(d []*discordgo.ApplicationCommand) []*discordgo.ApplicationCommand { return d[1:] },
		func(d []*discordgo.ApplicationCommand) []*discordgo.ApplicationCommand { d[0] = nil; return d },
		func(d []*discordgo.ApplicationCommand) []*discordgo.ApplicationCommand {
			d[0].ApplicationID = "11"
			return d
		},
		func(d []*discordgo.ApplicationCommand) []*discordgo.ApplicationCommand { d[0].GuildID = ""; return d },
		func(d []*discordgo.ApplicationCommand) []*discordgo.ApplicationCommand {
			d[0].GuildID = "999"
			return d
		},
		func(d []*discordgo.ApplicationCommand) []*discordgo.ApplicationCommand { d[0].ID = "0"; return d },
		func(d []*discordgo.ApplicationCommand) []*discordgo.ApplicationCommand { d[0].ID = d[1].ID; return d },
		func(d []*discordgo.ApplicationCommand) []*discordgo.ApplicationCommand {
			d[0].Name = d[1].Name
			return d
		},
		func(d []*discordgo.ApplicationCommand) []*discordgo.ApplicationCommand {
			d[0].Name = "foreign"
			return d
		},
		func(d []*discordgo.ApplicationCommand) []*discordgo.ApplicationCommand { d[0].Type = 2; return d },
	} {
		s, w := newSyncFixture(t)
		w.hook = func(r *http.Request, _ string, d []*discordgo.ApplicationCommand) (int, string, error) {
			if r.Method == "PUT" {
				return 200, wireJSON(bad(d)), nil
			}
			return 0, "", nil
		}
		if s.reconcile(syncContext(t)) == nil || len(s.applied) != 0 {
			t.Fatal("unexpected Discord response accepted")
		}
		if err := s.cleanup(syncContext(t)); err != nil && !errors.Is(err, errUnmanaged) {
			t.Fatal(err)
		}
		w.expect(t, "list:100 list:200 put:100:6")
	}
}

func TestCommandSyncRetryDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		err       error
		want      string
		permanent bool
	}{
		{"deadline", 0, context.DeadlineExceeded, "failure=timeout", false},
		{"cancel", 0, context.Canceled, "failure=canceled", false},
		{"network", 0, &net.DNSError{Name: "secret-host"}, "failure=network", false},
		{"rate", 429, nil, "failure=rate_limit", false},
		{"bad gateway", 502, nil, "failure=unknown", false},
		{"server", 503, nil, "failure=server http_status=503 discord_code=50035", false},
		{"bad request", 400, nil, "failure=bad_request http_status=400 discord_code=50035", true},
		{"unauthorized", 401, nil, "failure=unauthorized http_status=401 discord_code=50035", true},
		{"forbidden", 403, nil, "failure=forbidden http_status=403 discord_code=50035", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, w := newSyncFixture(t)
			var logs bytes.Buffer
			prev := log.Writer()
			log.SetOutput(&logs)
			defer log.SetOutput(prev)
			w.hook = func(*http.Request, string, []*discordgo.ApplicationCommand) (int, string, error) {
				return tc.status, `{"code":50035,"retry_after":180.25,"message":"secret-error"}`, tc.err
			}
			ctx := syncContext(t)
			if err := s.reconcile(ctx); err == nil || tc.err != nil && !errors.Is(err, tc.err) {
				t.Fatal("unexpected error")
			}
			w.expect(t, "list:100")
			got := logs.String()
			if strings.Contains(got, "secret") || !strings.Contains(got, "guild_ref="+guildRef("100")+" operation=list command=all "+tc.want+" elapsed=") || strings.Count(got, "\n") != 1 || strings.Contains(got, "retry=false") != tc.permanent {
				t.Fatalf("wrong diagnostics %q", got)
			}
			w.hook = nil
			if tc.status == 429 {
				if time.Until(s.notBefore) < 180*time.Second {
					t.Fatal("shortened Retry-After")
				}
				_ = s.reconcile(ctx)
				w.expect(t, "")
				s.notBefore = time.Time{}
			}
			if err := s.reconcile(ctx); err != nil {
				t.Fatal(err)
			}
			if tc.permanent {
				w.expect(t, "")
			} else {
				w.expect(t, "list:100 list:200 put:100:6 put:200:4")
			}
		})
	}
}

func TestCommandTimerBoundedBackoff(t *testing.T) {
	s, w := newSyncFixture(t)
	w.hook = func(*http.Request, string, []*discordgo.ApplicationCommand) (int, string, error) {
		return 503, "{}", nil
	}
	delays := []int{1, 2, 4, 4, 1, 1}
	step := 0
	timer := interfaces.RacingTimer{Poll: time.Second, RetryMax: 4 * time.Second, Timeout: time.Second, Jitter: func(d time.Duration) time.Duration { return d },
		Wait: func(ctx context.Context, d time.Duration) error {
			if d != time.Duration(delays[step])*time.Second {
				t.Fatalf("delay %v at %d", d, step)
			}
			step++
			if step == 4 {
				w.hook = nil
			}
			if step == len(delays) {
				return context.Canceled
			}
			return nil
		}}
	timer.Run(t.Context(), s.reconcile)
	w.expect(t, "list:100 list:100 list:100 list:100 list:100 list:200 put:100:6 put:200:4")
}

func TestCommandRetryAfterHeaderAndSDKBucket(t *testing.T) {
	s, w := newSyncFixture(t)
	w.header = http.Header{"Retry-After": []string{"240"}}
	w.hook = func(*http.Request, string, []*discordgo.ApplicationCommand) (int, string, error) {
		return 429, `{"retry_after":1.5}`, nil
	}
	ctx := syncContext(t)
	if s.reconcile(ctx) == nil || time.Until(s.notBefore) < 239*time.Second {
		t.Fatal("header ignored")
	}
	w.expect(t, "list:100")
	s.notBefore = time.Time{}
	w.hook = nil
	w.header = nil
	// SDK の sleep(240s) に入らず、次回ポーリングへ譲る。
	limiter := s.client.Session.Ratelimiter
	b := limiter.GetBucket("GET " + discordgo.EndpointApplicationGuildCommands("22", "100"))
	b.Lock()
	if err := b.Release(http.Header{"X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset-After": {"240"}}); err != nil {
		t.Fatal(err)
	}
	if s.reconcile(ctx) == nil || time.Until(s.notBefore) < 239*time.Second {
		t.Fatal("SDK bucket ignored")
	}
	w.expect(t, "")
}

func TestCommandOwnerRetriesIncompleteRegistryBeforeREST(t *testing.T) {
	s, w := newSyncFixture(t)
	cfg := developmentFixture(t, nil)
	entries := ordinaryCommands(nil, cfg.GuildIDs)
	handle := entries[0].Handle
	entries[0].Handle = nil
	timer := interfaces.RacingTimer{Timeout: time.Second, Poll: time.Second, RetryMax: time.Minute, Wait: func(context.Context, time.Duration) error {
		if entries[0].Handle == nil {
			w.expect(t, "")
			entries[0].Handle = handle
			return nil
		}
		return context.Canceled
	}}
	owner := newCommandOwner(cfg, entries, testRoutes(s), nil, timer)
	owner.run(t.Context())
	w.expect(t, "list:100 list:200 put:100:6 put:200:4")
}
