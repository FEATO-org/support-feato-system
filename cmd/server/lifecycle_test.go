package main

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/config"
	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
	"github.com/gorilla/websocket"
)

type lifecycleDB struct {
	ping  func(context.Context) error
	close func() error
}

func (d lifecycleDB) PingContext(ctx context.Context) error { return d.ping(ctx) }
func (d lifecycleDB) Close() error                          { return d.close() }

func await[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(4 * time.Second):
		t.Fatal("timed out")
		var zero T
		return zero
	}
}

// 開発モード名はテスト専用。実環境の APP_MODE を推測して許可しない。
func TestServerLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name, mode, app      string
		enabled, wantCleanup bool
	}{
		{"development", "fixture-dev", "22", true, true},
		{"disabled", "fixture-dev", "22", false, false},
		{"production", "production", "22", true, false},
		{"unset", "", "22", true, false},
		{"unknown", "fixture-dev ", "22", true, false},
		{"wrong app", "fixture-dev", "99", true, false},
		{"missing app", "fixture-dev", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var events []string
			var mu sync.Mutex
			record := func(v string) { mu.Lock(); events = append(events, v); mu.Unlock() }
			var attempts, started atomic.Int32
			ready := make(chan botIdentity)
			disconnect := make(chan struct{})
			opened := make(chan struct{}, 2)
			syncStarted := make(chan interfaces.BeginDiscordRequest, 1)
			financeActive := make(chan struct{})
			id := botIdentity{user: "11", application: "22"}
			g := &gateway{ready: ready, disconnected: disconnect, open: func(ctx context.Context) error {
				if attempts.Add(1) == 1 {
					<-financeActive
					return errors.New("gateway offline")
				}
				opened <- struct{}{}
				return nil
			}, close: func() error { record("discord"); return nil }}
			s := &server{
				mode: tc.mode, cleanupEnabled: tc.enabled, retryDelay: time.Millisecond, shutdownLimit: time.Second,
				db: lifecycleDB{ping: func(ctx context.Context) error {
					if _, ok := ctx.Deadline(); !ok {
						t.Error("unbounded ping")
					}
					return errors.New("DB offline")
				}, close: func() error { record("database"); return nil }},
				newGateway: func(context.Context) (*gateway, error) { return g, nil },
				startFinance: func(ctx context.Context, w *sync.WaitGroup) {
					w.Go(func() { close(financeActive); <-ctx.Done(); record("finance") })
				},
				startDiscord: func(ctx context.Context, w *sync.WaitGroup, _ *discordgo.Session, got botIdentity, begin interfaces.BeginDiscordRequest) commandOwner {
					if got != id || started.Add(1) != 1 || ctx.Err() != nil {
						t.Error("incorrect ready transition")
					}
					if _, _, ok := begin(); ok {
						t.Error("accepted during setup")
					}
					w.Go(func() { <-ctx.Done(); record("delivery") })
					return commandOwner{run: func(ctx context.Context) {
						syncStarted <- begin
						<-ctx.Done()
						record("sync")
					}, cleanup: &commandCleanup{developmentMode: "fixture-dev", applicationID: tc.app, run: func(cleanup context.Context) error {
						if _, ok := cleanup.Deadline(); !ok || cleanup.Err() != nil || ctx.Err() == nil {
							t.Error("invalid cleanup context")
						}
						record("cleanup")
						return errors.New("not logged verbatim")
					}}}
				},
			}
			done := make(chan error, 1)
			go func() { done <- s.serve(ctx) }()
			await(t, opened)
			ready <- botIdentity{}
			ready <- id
			begin := await(t, syncStarted)
			r, finish, ok := begin()
			if _, bounded := r.Deadline(); !ok || !bounded {
				t.Fatal("no bounded request")
			}
			ready <- id
			disconnect <- struct{}{}
			await(t, opened)
			ready <- id
			cancel()
			await(t, r.Done())
			if _, _, ok := begin(); ok {
				t.Fatal("late request accepted")
			}
			record("request")
			finish()
			if err := await(t, done); err != nil {
				t.Fatal(err)
			}
			if started.Load() != 1 || attempts.Load() != 3 {
				t.Fatalf("workers=%d opens=%d", started.Load(), attempts.Load())
			}
			want := []string{"discord", "database"}
			if tc.wantCleanup {
				want = []string{"cleanup", "discord", "database"}
			}
			if len(events) != 4+len(want) || !slices.Equal(events[4:], want) {
				t.Fatalf("release order %v", events)
			}
			slices.Sort(events[:4])
			if !slices.Equal(events[:4], []string{"delivery", "finance", "request", "sync"}) {
				t.Fatal(events)
			}
		})
	}
}

func TestServerPartialInitializationAndGatewayCancellation(t *testing.T) {
	for _, tc := range []string{"constructor", "open", "retry", "auth", "stalled-worker"} {
		t.Run(tc, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var closed, opens atomic.Int32
			dbClosed := make(chan struct{})
			opening := make(chan struct{})
			release := make(chan struct{})
			active := make(chan struct{})
			g := &gateway{
				open: func(ctx context.Context) error {
					if opens.Add(1) > 1 {
						t.Error("unexpected retry")
						return context.Canceled
					}
					close(opening)
					switch tc {
					case "auth":
						return &websocket.CloseError{Code: 4004, Text: "secret"}
					case "retry":
						return errors.New("sensitive error")
					default:
						<-ctx.Done()
						return ctx.Err()
					}
				},
				close: func() error { closed.Add(1); return nil },
			}
			s := &server{shutdownLimit: time.Second, retryDelay: time.Hour,
				db: lifecycleDB{ping: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }, close: func() error {
					if closed.Load() != 1 {
						t.Error("session not closed once")
					}
					close(dbClosed)
					return nil
				}},
				newGateway: func(context.Context) (*gateway, error) {
					if tc == "constructor" {
						return g, errors.New("secret")
					}
					return g, nil
				},
				startFinance: func(ctx context.Context, w *sync.WaitGroup) {
					w.Go(func() {
						if tc == "constructor" {
							<-ctx.Done()
							return
						}
						<-opening
						close(active)
						<-ctx.Done()
						if tc == "stalled-worker" {
							<-release
						}
					})
				},
				startDiscord: func(context.Context, *sync.WaitGroup, *discordgo.Session, botIdentity, interfaces.BeginDiscordRequest) commandOwner {
					t.Error("started without READY")
					return commandOwner{}
				},
			}
			if tc == "stalled-worker" {
				s.shutdownLimit = 30 * time.Millisecond
			}
			done := make(chan error, 1)
			go func() { done <- s.serve(ctx) }()
			if tc != "constructor" {
				await(t, active)
				cancel()
			}
			err := await(t, done)
			if tc == "stalled-worker" {
				if err == nil || !strings.Contains(err.Error(), "deadline") || closed.Load() != 0 {
					t.Fatal("stalled worker was not bounded safely")
				}
				close(release)
			} else if (err != nil) != (tc == "constructor") || err != nil && strings.Contains(err.Error(), "secret") {
				t.Fatalf("wrong startup result %v", err)
			}
			await(t, dbClosed)
		})
	}
}

func TestCleanupCannotExhaustShutdown(t *testing.T) {
	s := &server{mode: "fixture-dev", cleanupEnabled: true}
	stop, cancel := context.WithTimeout(t.Context(), 400*time.Millisecond)
	defer cancel()
	exit := make(chan struct{})
	defer close(exit)
	finished := make(chan struct{})
	go func() {
		s.cleanupCommands(stop, "42", &commandCleanup{developmentMode: "fixture-dev", applicationID: "42", run: func(context.Context) error {
			<-exit
			return nil
		}})
		close(finished)
	}()
	await(t, finished)
	if stop.Err() != nil {
		t.Fatal("deadline not reserved for session and DB")
	}
}

func TestGatewayFailureClassification(t *testing.T) {
	for _, tc := range []struct {
		err       error
		failure   string
		permanent bool
	}{
		{&websocket.CloseError{Code: 4004, Text: "secret"}, "authentication", true},
		{&websocket.CloseError{Code: 4014}, "configuration", true},
		{&websocket.CloseError{Code: 4009}, "unavailable", false},
		{&discordgo.RESTError{Response: &http.Response{StatusCode: 401}}, "authentication", true},
		{&discordgo.RESTError{Response: &http.Response{StatusCode: 403}}, "forbidden", true},
		{&discordgo.RESTError{Response: &http.Response{StatusCode: 503}}, "unavailable", false},
		{context.DeadlineExceeded, "timeout", false},
	} {
		got, permanent := gatewayFailure(tc.err)
		if got != tc.failure || permanent != tc.permanent {
			t.Fatalf("%s %t", got, permanent)
		}
	}
}

func TestServerConfigurationFailsWithoutSecrets(t *testing.T) {
	for _, key := range []string{"DISCORD_TOKEN", "DBUSER", "DBHOST", "DBPASSWORD", "DBPASSWORD_FILE", "GUILD_IDS", "NOTIFY_CHANNEL_ID"} {
		t.Run(key, func(t *testing.T) {
			env := map[string]string{"DISCORD_TOKEN": "secret-token", "DBUSER": "secret-user", "DBHOST": "secret-host", "DBPASSWORD": "secret-password"}
			if key == "GUILD_IDS" || key == "NOTIFY_CHANNEL_ID" || key == "DBPASSWORD_FILE" {
				env[key] = "secret-invalid"
			} else {
				env[key] = ""
			}
			err := runServer(t.Context(), func(k string) string { return env[k] })
			if err == nil || strings.Contains(err.Error(), "secret") {
				t.Fatalf("unsafe or missing error: %v", err)
			}
		})
	}
}

type observingOperations struct {
	usecase.RacingOperationsStore
	passes chan struct{}
}

func (o observingOperations) OperationsStatus(ctx context.Context) (usecase.RacingOperationsStatus, error) {
	select {
	case o.passes <- struct{}{}:
	case <-ctx.Done():
	}
	return usecase.RacingOperationsStatus{}, nil
}

func TestReconcileContinuesAfterGatewayAuthenticationFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	failed := make(chan struct{})
	passes := make(chan struct{})
	ops := usecase.NewRacingOperations(observingOperations{passes: passes}, nil)
	cfg := config.DefaultRacingOperationsConfig()
	cfg.Poll = time.Millisecond
	s := server{shutdownLimit: time.Second, db: lifecycleDB{ping: func(context.Context) error { return nil }, close: func() error { return nil }},
		newGateway: func(context.Context) (*gateway, error) {
			return &gateway{open: func(context.Context) error {
				close(failed)
				return &websocket.CloseError{Code: 4004}
			}, close: func() error { return nil }}, nil
		},
		startFinance: func(ctx context.Context, w *sync.WaitGroup) { startRacingFinance(ctx, w, ops, cfg) },
	}
	done := make(chan error, 1)
	go func() { done <- s.serve(ctx) }()
	await(t, failed)
	for range 3 {
		await(t, passes)
	}
	cancel()
	if err := await(t, done); err != nil {
		t.Fatal(err)
	}
}
