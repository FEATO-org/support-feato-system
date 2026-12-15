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
	"github.com/bwmarrin/discordgo"
)

func developmentFixture(t *testing.T, override map[string]string) config.DiscordSettings {
	t.Helper()
	values := map[string]string{
		"DISCORD_TOKEN": "fixture", "GUILD_IDS": " 200, 100,200 ",
		"APP_MODE": "development", "DISCORD_DELETE_COMMANDS_ON_SHUTDOWN": "true",
		"DISCORD_DEVELOPMENT_APPLICATION_ID": "22", "DISCORD_SINGLE_PROCESS": "true",
	}
	cfg, err := config.LoadDiscordSettings(func(k string) string {
		if v, ok := override[k]; ok {
			return v
		}
		return values[k]
	})
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestCommandShutdownPolicyNeverControlsStartup(t *testing.T) {
	for _, tc := range []struct {
		key    string
		values []string
	}{
		{"APP_MODE", []string{"", "production", "main", "develop", "dev", "Development", "development ", "fixture-dev"}},
		{"DISCORD_DELETE_COMMANDS_ON_SHUTDOWN", []string{"", "false", "1", "TRUE", " true"}},
		{"DISCORD_DEVELOPMENT_APPLICATION_ID", []string{"", "0", "022", "-1", " 22", "11", "99"}},
		{"DISCORD_SINGLE_PROCESS", []string{"", "false", "1", "TRUE", " true"}},
	} {
		for _, value := range tc.values {
			t.Run(tc.key+"="+value, func(t *testing.T) {
				s, w := newSyncFixture(t)
				cfg := developmentFixture(t, map[string]string{tc.key: value})
				timer := interfaces.RacingTimer{Timeout: time.Second, Poll: time.Second, Wait: func(context.Context, time.Duration) error { return context.Canceled }}
				owner := newCommandOwner(cfg, ordinaryCommands(nil, cfg.GuildIDs), testRoutes(s), nil, timer)
				owner.run(t.Context())
				if owner.cleanup != nil {
					t.Fatal("unsafe cleanup enabled")
				}
				w.expect(t, "list:100 list:200 put:100:6 put:200:4")
			})
		}
	}
}

func TestCommandInvalidScopeDoesNotRegister(t *testing.T) {
	for _, guilds := range [][]string{nil, {""}, {"100", "not-an-id"}, {"00012"}, {"200", "0"}} {
		s, w := newSyncFixture(t)
		cfg := developmentFixture(t, nil)
		cfg.GuildIDs = guilds
		routes := testRoutes(s)
		routes.allowed = guilds
		owner := newCommandOwner(cfg, ordinaryCommands(nil, guilds), routes, nil, interfaces.RacingTimer{})
		owner.run(t.Context())
		if owner.cleanup != nil {
			t.Fatal("cleanup without valid scope")
		}
		w.expect(t, "")
	}
}

func TestCommandCleanupUsesLastConfirmedIDs(t *testing.T) {
	s, w := newSyncFixture(t)
	ctx := syncContext(t)
	if err := s.reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	w.guild = "200"
	if err := s.reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	w.calls = nil
	// 既に削除済みの Application Command だけを成功扱いする。
	w.hook = func(r *http.Request, _ string, _ []*discordgo.ApplicationCommand) (int, string, error) {
		if strings.HasSuffix(r.URL.Path, "/1011") {
			return 404, `{"code":10063,"message":"secret"}`, nil
		}
		return 0, "", nil
	}
	cleanup := s.cleanupPolicy(developmentFixture(t, nil))
	if cleanup == nil || cleanup.run(ctx) != nil {
		t.Fatal("cleanup failed")
	}
	var expected []string
	for _, guild := range s.allowed {
		for _, cmd := range w.remote[guild] {
			expected = append(expected, "delete:"+guild+":"+cmd.ID)
		}
	}
	if len(expected) != 10 || !slices.Equal(w.calls, expected) {
		t.Fatalf("wrong deletion set %v", w.calls)
	}
}

func TestCommandCleanupSkipsUnownedIDs(t *testing.T) {
	s, w := newSyncFixture(t)
	ctx := syncContext(t)
	if err := s.reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	w.calls = nil
	v := s.applied["100"][0]
	for _, g := range []string{"999", ""} {
		v.guild = g
		s.applied[g] = []commandReceipt{v}
	}
	s.applied["100"] = []commandReceipt{
		{v.key, "11", "100", "1"}, {v.key, "22", "", "2"}, {v.key, "22", "999", "3"},
		{v.key, "22", "100", "0"}, {commandKey{2, "race"}, "22", "100", "4"},
		{commandKey{1, "foreign"}, "22", "100", "5"},
	}
	delete(s.applied, "200")
	if s.cleanup(ctx) == nil {
		t.Fatal("corrupt receipts not detected")
	}
	w.expect(t, "")
}

func TestCommandCleanupFailsWithinBudget(t *testing.T) {
	for _, status := range []int{403, 404, 429, 500, 0} {
		s, w := newSyncFixture(t)
		if err := s.reconcile(syncContext(t)); err != nil {
			t.Fatal(err)
		}
		w.calls = nil
		w.hook = func(r *http.Request, _ string, _ []*discordgo.ApplicationCommand) (int, string, error) {
			if status == 0 {
				<-r.Context().Done()
				return 0, "", r.Context().Err()
			}
			return status, `{"code":10004,"message":"secret","retry_after":200}`, nil
		}
		ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
		if s.cleanup(ctx) == nil {
			t.Fatal("unexpected cleanup success")
		}
		cancel()
		if len(w.calls) == 0 || (status == 0 || status == 429) && len(w.calls) != 1 {
			t.Fatalf("calls=%v", w.calls)
		}
		w.calls = nil
		if !errors.Is(s.cleanup(ctx), context.Canceled) && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Fatal("canceled cleanup continued")
		}
		w.expect(t, "")
	}
}

func TestCommandOwnerStopsBeforeCleanupAndSessionClose(t *testing.T) {
	s, w := newSyncFixture(t)
	cfg := developmentFixture(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ready := make(chan botIdentity, 2)
	disconnect := make(chan struct{})
	opened := make(chan struct{}, 2)
	secondWrite := make(chan struct{})
	var sessionClosed, dbClosed, financeStopped, inFlight atomic.Bool
	var starts atomic.Int32
	g := &gateway{session: s.client.Session, ready: ready, disconnected: disconnect,
		open:  func(context.Context) error { opened <- struct{}{}; return nil },
		close: func() error { sessionClosed.Store(true); return nil },
	}
	w.hook = func(req *http.Request, guild string, _ []*discordgo.ApplicationCommand) (int, string, error) {
		if req.Method == "PUT" && guild == "200" {
			inFlight.Store(true)
			close(secondWrite)
			<-req.Context().Done()
			inFlight.Store(false)
			return 0, "", req.Context().Err()
		}
		if req.Method == "DELETE" && (inFlight.Load() || !financeStopped.Load() || ctx.Err() == nil || req.Context().Err() != nil || sessionClosed.Load() || guild != "100") {
			t.Error("cleanup crossed a worker, cancellation, scope or close boundary")
		}
		return 0, "", nil
	}
	testServer := &server{
		db: lifecycleDB{ping: func(context.Context) error { return nil }, close: func() error {
			if !sessionClosed.Load() {
				t.Error("DB closed first")
			}
			dbClosed.Store(true)
			return nil
		}},
		mode: cfg.AppMode, cleanupEnabled: cfg.DeleteCommandsOnShutdown, shutdownLimit: 2 * time.Second, retryDelay: time.Millisecond,
		newGateway: func(context.Context) (*gateway, error) { return g, nil },
		startFinance: func(ctx context.Context, w *sync.WaitGroup) {
			w.Go(func() { <-ctx.Done(); financeStopped.Store(true) })
		},
		startDiscord: func(_ context.Context, _ *sync.WaitGroup, _ *discordgo.Session, _ botIdentity, begin interfaces.BeginDiscordRequest) commandOwner {
			starts.Add(1)
			return newCommandOwner(cfg, ordinaryCommands(nil, cfg.GuildIDs), testRoutes(s), begin, interfaces.RacingTimer{Poll: time.Second, Timeout: 5 * time.Second, RetryMax: time.Minute})
		},
	}
	done := make(chan error, 1)
	go func() { done <- testServer.serve(ctx) }()
	await(t, opened)
	id := botIdentity{user: "11", application: "22"}
	ready <- id
	await(t, secondWrite)
	disconnect <- struct{}{}
	await(t, opened)
	ready <- id
	if financeStopped.Load() {
		t.Fatal("finance stopped during synchronization")
	}
	cancel()
	if err := await(t, done); err != nil {
		t.Fatal(err)
	}
	if starts.Load() != 1 || !dbClosed.Load() {
		t.Fatal("duplicate worker or missing shutdown")
	}
	w.expect(t, "list:100 list:200 put:100:6 put:200:4 delete:100:1006 delete:100:1005 delete:100:1004 delete:100:1003 delete:100:1002 delete:100:1001")
}
