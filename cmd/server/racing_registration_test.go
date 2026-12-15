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
	"path"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/config"
	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

// DiscordGo の変換・内部再試行まで通す。ネットワークには接続しない。
type registrationREST func(*http.Request) (int, string, error)

func (f registrationREST) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		defer req.Body.Close()
	}
	status, body, err := f(req)
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: status, Status: fmt.Sprintf("%d secret-status", status),
		Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
}

func registrationClient(t *testing.T, transport registrationREST) (interfaces.RacingDiscordSession, *bytes.Buffer) {
	t.Helper()
	s, err := discordgo.New("Bot secret-token")
	if err != nil {
		t.Fatal(err)
	}
	s.State.User = &discordgo.User{ID: "secret-app"}
	s.Client = &http.Client{Transport: transport}
	var logs bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(prev) })
	return interfaces.RacingDiscordSession{Session: s, ApplicationID: s.State.User.ID}, &logs
}

func TestRacingRegistrationSDKResults(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		err    error
		want   string
	}{
		{"deadline", 0, context.DeadlineExceeded, "failure=timeout"},
		{"canceled", 0, context.Canceled, "failure=canceled"},
		{"network", 0, &net.DNSError{Name: "secret-host"}, "failure=network"},
		{"exposed rate limit", 429, nil, "failure=rate_limit"},
		{"internal retry", 429, nil, "status=ok"},
		{"exhausted retries", 502, nil, "failure=unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client, logs := registrationClient(t, func(*http.Request) (int, string, error) {
				calls++
				if tc.status == 429 && calls > 1 {
					return 201, "{}", nil
				}
				return tc.status, `{"code":50035,"retry_after":0,"message":"secret-body"}`, tc.err
			})
			wantCalls := 1
			switch tc.name {
			case "exposed rate limit":
				client.Session.ShouldRetryOnRateLimit = false
			case "internal retry":
				wantCalls = 2
			case "exhausted retries":
				wantCalls += client.Session.MaxRestRetries
			}
			registrar := loggedRacingRegistrar{client: client, job: "discord_registration"}
			err := registrar.RegisterRacingCommand(t.Context(), "secret-guild", interfaces.RacingDiscordCommands()[0])
			got := logs.String()
			if calls != wantCalls || (err == nil) != (tc.want == "status=ok") || tc.err != nil && !errors.Is(err, tc.err) ||
				!strings.Contains(got, "job=discord_registration operation=create command=race "+tc.want+" elapsed=") ||
				strings.Contains(got, "http_status=") || strings.Contains(got, "discord_code=") ||
				strings.Count(got, "\n") != 1 || strings.Contains(got, "secret") {
				t.Fatalf("calls=%d log=%q", calls, got)
			}
		})
	}
}

func TestRacingRegistrationRetryAndCleanup(t *testing.T) {
	// 失敗時は各行の最後のAPIで停止。成功後の同一設定は通信もログもなし。
	steps := []struct {
		calls string
		fail  int
		delay time.Duration
		want  string
	}{
		{"race-admin", 403, 1, "job=admin_registration operation=create command=race-admin failure=forbidden http_status=403"},
		{"race-admin race-admin race", 400, 2, "job=discord_registration operation=create command=race failure=bad_request http_status=400"},
		{"race fgb", 503, 4, "job=discord_registration operation=create command=fgb failure=server http_status=503"},
		{"race fgb list", 404, 8, "job=discord_scope_cleanup operation=list command=race,fgb failure=not_found http_status=404"},
		{"race fgb list delete-race", 403, 8, "job=discord_scope_cleanup operation=delete command=race failure=forbidden http_status=403"},
		{"race fgb list delete-race delete-fgb", 0, 1, "job=discord_scope_cleanup operation=delete command=fgb status=ok"},
		{"", 0, 1, ""},
	}
	step := 0
	var calls []string
	client, logs := registrationClient(t, func(req *http.Request) (int, string, error) {
		body := "{}"
		if req.Method != "POST" && !strings.Contains(req.URL.Path, "/guilds/secret-old/") {
			t.Fatal("cleanup touched installed guild")
		}
		switch req.Method {
		case "POST":
			var cmd discordgo.ApplicationCommand
			if err := json.NewDecoder(req.Body).Decode(&cmd); err != nil {
				t.Fatal(err)
			}
			if cmd.Name != "race-admin" && !strings.Contains(req.URL.Path, "/guilds/secret-current/") {
				t.Fatal("incorrect public command scope")
			}
			calls = append(calls, cmd.Name)
		case "GET":
			calls = append(calls, "list")
			body = `[null,{"name":"secret-name","type":1},{"name":"race-admin","type":1},{"name":"race","type":2},
				{"name":"race","type":1,"id":"delete-race"},{"name":"fgb","type":1,"id":"delete-fgb"}]`
		case "DELETE":
			calls = append(calls, path.Base(req.URL.Path))
		default:
			t.Fatal("unexpected method")
		}
		if s := steps[step]; s.fail != 0 && s.calls == strings.Join(calls, " ") {
			return s.fail, `{"code":50035,"message":"secret-response","errors":{"secret-key":{"_errors":[{"message":"secret-value"}]}}}`, nil
		}
		return 200, body, nil
	})
	allowed := []string{"secret-current", "secret-old"}
	var ordinary atomic.Pointer[interfaces.RacingDiscord]
	fallback := interfaces.NewRacingDiscord(nil, nil, "")
	ordinary.Store(fallback)
	registration := racingRegistration{
		client: client, allowed: allowed, ordinary: &ordinary,
		admin: interfaces.NewRacingAdminDiscord(nil, nil, nil, nil, allowed, nil),
		settings: func(context.Context) (usecase.RacingSettings, error) {
			return usecase.RacingSettings{GuildID: allowed[0]}, nil
		},
		newAdapter: func(guild string) *interfaces.RacingDiscord {
			return interfaces.NewRacingDiscord(nil, nil, guild)
		},
	}
	timer := interfaces.RacingTimer{Poll: time.Second, RetryMax: 8 * time.Second, Timeout: time.Second,
		Jitter: func(d time.Duration) time.Duration { return d },
		Wait: func(_ context.Context, delay time.Duration) error {
			s, got := steps[step], logs.String()
			if strings.Join(calls, " ") != s.calls || delay != s.delay*time.Second || strings.Contains(got, "secret") ||
				!strings.Contains(got, s.want) || strings.Count(got, " elapsed=") != len(calls) ||
				(ordinary.Load() == fallback) != (step < 3) || (s.calls == "" && got != "") {
				t.Fatalf("step=%d calls=%v delay=%s logs=%s", step, calls, delay, got)
			}
			if s.fail != 0 && (!strings.Contains(got, s.want+" discord_code=50035 elapsed=") || strings.Count(got, "failure=") != 1) {
				t.Fatalf("incorrect failure: %s", got)
			}
			if strings.Contains(got, "job=admin_registration status=ok") != (step == 1) ||
				strings.Contains(got, "job=discord_registration status=ok") != (step == 5) ||
				strings.Contains(got, "job=discord_scope_cleanup status=ok") != (step == 5) ||
				(step == 2 && !strings.Contains(got, "command=race status=ok")) {
				t.Fatalf("incorrect completion: %s", got)
			}
			calls = nil
			logs.Reset()
			step++
			if step == len(steps) {
				return context.Canceled
			}
			return nil
		}}
	registration.run(t.Context(), timer)
	if step != len(steps) {
		t.Fatalf("only %d steps", step)
	}
}

func TestOrdinaryRegistrationLogsAndPanic(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint("failure=", fail), func(t *testing.T) {
			calls := 0
			client, logs := registrationClient(t, func(*http.Request) (int, string, error) {
				calls++
				if fail && calls == 2 {
					return 401, `{"message":"secret-response"}`, nil
				}
				return 201, "{}", nil
			})
			commands := interfaces.NewDiscordCommandInterfaces(t.Context(), nil, nil, nil)
			di := interfaces.NewDiscordInterfaces(commands, []string{"secret-guild"}, config.DiscordConfig{})
			wantCalls := len(commands.BuildCommands())
			if fail {
				wantCalls = 2
			}
			defer func() {
				p := recover()
				got := logs.String()
				if (p != nil) != fail || strings.Contains(fmt.Sprint(p)+got, "secret") || calls != wantCalls ||
					!strings.Contains(got, "command=dice status=ok elapsed=") ||
					strings.Contains(got, "discord job=command_registration status=ok") == fail ||
					(!fail && !strings.Contains(got, "command=create-system-user status=ok elapsed=")) ||
					(fail && !strings.Contains(got, "command=generate-character failure=unauthorized http_status=401 elapsed=")) {
					t.Fatalf("wrong outcome: panic=%v log=%s", p, got)
				}
			}()
			di.CreateApplicationCommand(client.Session)
		})
	}
}
