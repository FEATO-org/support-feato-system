package interfaces

import (
	"database/sql"
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

func TestRacingPromptMariaDB(t *testing.T) {
	dsn := os.Getenv("SFS_RACING_PROMPT_TEST_DSN")
	if dsn == "" {
		t.Skip("set SFS_RACING_PROMPT_TEST_DSN to a pre-migrated local test schema")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil || cfg.Net != "tcp" || !strings.HasPrefix(cfg.DBName, "sfs_racing_p5_") {
		t.Fatal("prompt DB must be a disposable local racing schema")
	}
	host, _, err := net.SplitHostPort(cfg.Addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("prompt DB must use a loopback address")
	}
	first, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	ctx := t.Context()
	now := time.Now()
	writer, peer := &racingDBPromptStore{db: first}, &racingDBPromptStore{db: second}
	actor := racingActor{"101", "102", "103"}
	// 旧同意・旧参加ボタンが残っていても、再起動後に新版の操作として消費しない。
	for _, action := range []string{"join", "ranking", "page:fgb-ranking"} {
		id, err := writer.addContext(ctx, racingPrompt{actor: actor, action: action}, now)
		if err != nil {
			t.Fatal(err)
		}
		defer first.Exec("DELETE FROM racing_discord_prompts WHERE id=?", id)
		if _, err = peer.claimContext(ctx, id, actor, "2000", now); !errors.Is(err, errRacingPrompt) {
			t.Fatalf("legacy prompt %q: %v", action, err)
		}
		var claimed sql.NullString
		if err := first.QueryRowContext(ctx, "SELECT interaction_id FROM racing_discord_prompts WHERE id=?", id).Scan(&claimed); err != nil || claimed.Valid {
			t.Fatalf("legacy claim persisted %q: %v", action, err)
		}
		if _, err := first.ExecContext(ctx, "UPDATE racing_discord_prompts SET interaction_id='2000' WHERE id=?", id); err != nil {
			t.Fatal(err)
		}
		if _, err = peer.claimContext(ctx, id, actor, "2000", now); !errors.Is(err, errRacingPrompt) {
			t.Fatalf("replayed obsolete prompt %q: %v", action, err)
		}
	}
	want := racingPrompt{actor: actor, action: "change", race: "2026-12-07/01", horse: 2, odds: 29, amount: 50, ticket: 7}
	id, err := writer.addContext(ctx, want, now)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Exec("DELETE FROM racing_discord_prompts WHERE id=?", id)
	if _, err := peer.claimContext(ctx, id, racingActor{"101", "102", "104"}, "2001", now); !errors.Is(err, errRacingPrompt) {
		t.Fatalf("another user claimed: %v", err)
	}
	type claim struct {
		request string
		err     error
	}
	results := make(chan claim, 2)
	var wg sync.WaitGroup
	for i, store := range []*racingDBPromptStore{writer, peer} {
		wg.Go(func() {
			request := []string{"2002", "2003"}[i]
			_, err := store.claimContext(ctx, id, actor, request, now)
			results <- claim{request, err}
		})
	}
	wg.Wait()
	close(results)
	var winner string
	for r := range results {
		if r.err == nil {
			if winner != "" {
				t.Fatal("two interactions claimed the same confirmation")
			}
			winner = r.request
		} else if !errors.Is(r.err, errRacingPrompt) {
			t.Fatal(r.err)
		}
	}
	if winner == "" {
		t.Fatal("no confirmation claim succeeded")
	}
	got, err := peer.claimContext(ctx, id, actor, winner, now)
	if err != nil || got.race != want.race || got.odds != want.odds || got.ticket != want.ticket || got.amount != want.amount {
		t.Fatalf("replayed payload: %+v, %v", got, err)
	}
	if _, err := first.ExecContext(ctx, "UPDATE racing_discord_prompts SET expires_us=1 WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	if _, err := peer.claimContext(ctx, id, actor, winner, now); !errors.Is(err, errRacingPrompt) {
		t.Fatalf("expired confirmation accepted: %v", err)
	}
}

// The editor's modal lookup must be read-only, and all controls from a
// generation must compete for the same durable claim across replicas.
func TestStandardEditorPromptMariaDB(t *testing.T) {
	dsn := os.Getenv("SFS_RACING_PROMPT_TEST_DSN")
	if dsn == "" {
		t.Skip("set SFS_RACING_PROMPT_TEST_DSN to a pre-migrated local test schema")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil || cfg.Net != "tcp" || !strings.HasPrefix(cfg.DBName, "sfs_racing_p5_") {
		t.Fatal("prompt DB must be a disposable local racing schema")
	}
	host, _, err := net.SplitHostPort(cfg.Addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("prompt DB must use a loopback address")
	}
	first, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	ctx := t.Context()
	now := time.Now()
	actor := racingActor{"101", "102", "103"}
	writer, peer := &racingDBPromptStore{db: first}, &racingDBPromptStore{db: second}
	adapter := &RacingDiscord{tokens: peer, now: func() time.Time { return now }}
	want := racingPrompt{actor: actor, action: standardEditorAction, race: "2026-12-07/01",
		kind: "exacta", alias: "buy", selection: []int{25, 12}, amount: 70}
	id, err := writer.addContext(ctx, want, now)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Exec("DELETE FROM racing_discord_prompts WHERE id=?", id)
	if err := adapter.standardEditorModalReady(ctx, id, racingActor{"101", "102", "104"}); !errors.Is(err, errRacingPrompt) {
		t.Fatalf("foreign modal: %v", err)
	}
	for range 2 {
		if err := adapter.standardEditorModalReady(ctx, id, actor); err != nil {
			t.Fatalf("modal opening consumed token: %v", err)
		}
	}
	got, err := peer.claimContext(ctx, id, actor, "3001", now)
	if err != nil || got.kind != want.kind || got.amount != want.amount || len(got.selection) != 2 ||
		got.selection[0] != 25 || got.selection[1] != 12 {
		t.Fatalf("editor selection not persisted: %+v, %v", got, err)
	}
	if err := adapter.standardEditorModalReady(ctx, id, actor); !errors.Is(err, errRacingPrompt) {
		t.Fatalf("stale modal allowed: %v", err)
	}
	if _, err := writer.claimContext(ctx, id, actor, "3002", now); !errors.Is(err, errRacingPrompt) {
		t.Fatalf("stale generation claimed: %v", err)
	}
}
