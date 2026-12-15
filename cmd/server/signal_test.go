//go:build !windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/gorilla/websocket"
)

// 別プロセスで本物の run と DiscordGo を通す。接続先はループバックの
// 模擬サーバーだけ。DB も同じポートで握手の応答を返さず、取消可能性を検証する。
func TestServerSIGTERM(t *testing.T) {
	if addr := os.Getenv("SFS_TEST_LOCAL_GATEWAY"); addr != "" {
		host, _, err := net.SplitHostPort(addr)
		if err != nil || host != "127.0.0.1" {
			t.Fatal("loopback fixture required")
		}
		base := "http://" + addr
		discordgo.EndpointAPI = base + "/"
		discordgo.EndpointGateway = base + "/gateway"
		discordgo.EndpointApplications = base + "/applications"
		discordgo.EndpointChannels = base + "/channels/"
		t.Setenv("DBHOST", addr)
		t.Setenv("DBUSER", "fixture")
		t.Setenv("DBPASSWORD", "secret-database")
		t.Setenv("DBPASSWORD_FILE", "")
		t.Setenv("DISCORD_TOKEN", "secret-token")
		t.Setenv("GUILD_IDS", "13")
		t.Setenv("NOTIFY_CHANNEL_ID", "")
		t.Setenv("APP_MODE", "production")
		t.Setenv("DISCORD_DELETE_COMMANDS_ON_SHUTDOWN", "true")
		if err := run(); err != nil {
			t.Fatal(err)
		}
		return
	}
	for _, phase := range []string{"discovery", "hello", "ready"} {
		t.Run(phase, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			signal := make(chan struct{})
			registered := make(chan struct{})
			denied := make(chan struct{})
			var once sync.Once
			local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/gateway":
					if phase == "discovery" {
						close(signal)
						<-r.Context().Done()
						return
					}
					fmt.Fprintf(w, `{"url":"ws://%s/socket"}`, r.Host)
				case "/socket/":
					c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
					if err != nil {
						t.Error(err)
						return
					}
					defer c.Close()
					_ = c.SetReadDeadline(time.Now().Add(6 * time.Second))
					if phase == "hello" {
						close(signal)
					} else {
						_ = c.WriteMessage(websocket.TextMessage, []byte(`{"op":10,"d":{"heartbeat_interval":45000}}`))
						if _, _, err = c.ReadMessage(); err != nil {
							t.Error(err)
							return
						}
						_ = c.WriteMessage(websocket.TextMessage, []byte(`{"op":0,"s":1,"t":"READY","d":{"session_id":"fixture","user":{"id":"11"},"application":{"id":"11"},"guilds":[]}}`))
						select {
						case <-registered:
						case <-ctx.Done():
							return
						}
						_ = c.WriteMessage(websocket.TextMessage, []byte(`{"op":0,"s":2,"t":"INTERACTION_CREATE","d":{"type":2,"id":"67","application_id":"11","guild_id":"13","channel_id":"17","token":"secret-interaction","member":{"user":{"id":"99"},"permissions":"0"},"data":{"name":"create-system-user","type":1}}}`))
						select {
						case <-denied:
						case <-ctx.Done():
							return
						}
						_ = c.WriteMessage(websocket.TextMessage, []byte(`{"op":0,"s":3,"t":"MESSAGE_CREATE","d":{"channel_id":"17","id":"41","content":"ping","author":{"id":"99"}}}`))
					}
					for {
						if _, _, err = c.ReadMessage(); err != nil {
							return
						}
					}
				case "/applications/11/guilds/13/commands":
					if r.Method != http.MethodPost {
						t.Errorf("unexpected method: %s", r.Method)
					}
					var command discordgo.ApplicationCommand
					_ = json.NewDecoder(r.Body).Decode(&command)
					if command.Name == "dice" {
						// 通常コマンド登録失敗でも用意済みハンドラーは動く。
						w.WriteHeader(http.StatusForbidden)
						fmt.Fprint(w, `{"message":"secret-body","code":50013}`)
						once.Do(func() { close(registered) })
					} else {
						fmt.Fprint(w, `{}`)
					}
				case "/interactions/67/secret-interaction/callback":
					var reply discordgo.InteractionResponse
					if err := json.NewDecoder(r.Body).Decode(&reply); err != nil || reply.Data == nil || reply.Data.Flags&discordgo.MessageFlagsEphemeral == 0 || !strings.Contains(reply.Data.Content, "管理者") {
						t.Error("expected private permission denial")
					}
					w.WriteHeader(http.StatusNoContent)
					close(denied)
				case "/channels/17/messages":
					var message discordgo.Message
					if err := json.NewDecoder(r.Body).Decode(&message); err != nil || message.Content != "Pong!" {
						t.Error("missing ping response")
					}
					close(signal)
					<-r.Context().Done()
				default:
					t.Errorf("unexpected fixture request: %s", r.Method)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer local.Close()
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(ctx, exe, "-test.run=^TestServerSIGTERM$", "-test.v")
			cmd.Env = []string{"SFS_TEST_LOCAL_GATEWAY=" + local.Listener.Addr().String(), "GORACE=atexit_sleep_ms=0", "GOMAXPROCS=2"}
			var output bytes.Buffer
			cmd.Stdout, cmd.Stderr = &output, &output
			if err = cmd.Start(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-signal:
				if err = cmd.Process.Signal(syscall.SIGTERM); err != nil {
					t.Error(err)
				}
			case <-ctx.Done():
				t.Error("server did not reach expected phase")
			}
			err = cmd.Wait()
			got := output.String()
			if err != nil || strings.Contains(got, "secret-") || (phase == "ready" && !strings.Contains(got, "command=dice failure=forbidden")) {
				t.Fatalf("shutdown error: %v, log: %s", err, got)
			}
		})
	}
}
