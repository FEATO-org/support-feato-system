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
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/gorilla/websocket"
)

// DB が応答しない場合、登録 API には到達しない。受付開始ログで模擬 Gateway を進める。
type gatewayOutput struct {
	buf   bytes.Buffer
	once  sync.Once
	ready chan struct{}
}

func (o *gatewayOutput) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("discord job=gateway status=ready")) {
		o.once.Do(func() { close(o.ready) })
	}
	return o.buf.Write(p)
}

// 別プロセスで本物の run と DiscordGo を通す。接続先はループバックの
// 模擬サーバーだけ。DB は握手を中断するか、明示されたローカル使い捨て DB を使う。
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
		if host := os.Getenv("SFS_DB_SECRET_TEST_HOST"); os.Getenv("SFS_COMMAND_TEST_MARIADB") == "true" && host != "" {
			ip, _, err := net.SplitHostPort(host)
			if err != nil || ip != "127.0.0.1" || os.Getenv("SFS_DB_SECRET_TEST_USER") != "fixture" {
				t.Fatal("local disposable database required")
			}
			t.Setenv("DBHOST", host)
			t.Setenv("DBPASSWORD_FILE", os.Getenv("SFS_DB_SECRET_TEST_FILE"))
			// 子プロセスにはパスのみを渡す。起動後にも平文へ展開されていないことを確認する。
			t.Cleanup(func() {
				if _, set := os.LookupEnv("DBPASSWORD"); set {
					t.Error("DBPASSWORD was exported in file mode")
				}
			})
		} else {
			t.Setenv("DBPASSWORD", "secret-database")
			t.Setenv("DBPASSWORD_FILE", "")
		}
		t.Setenv("DISCORD_TOKEN", "secret-token")
		t.Setenv("GUILD_IDS", "13")
		t.Setenv("NOTIFY_CHANNEL_ID", "")
		if os.Getenv("APP_MODE") == "" {
			t.Setenv("APP_MODE", "production")
		}
		t.Setenv("DISCORD_DELETE_COMMANDS_ON_SHUTDOWN", "true")
		t.Setenv("DISCORD_SINGLE_PROCESS", "true")
		t.Setenv("DISCORD_DEVELOPMENT_APPLICATION_ID", "22")
		if err := run(); err != nil {
			t.Fatal(err)
		}
		return
	}
	for _, phase := range []string{"discovery", "hello", "ready", "bulk", "keep", "cleanup"} {
		t.Run(phase, func(t *testing.T) {
			withDB := phase == "bulk" || phase == "keep" || phase == "cleanup"
			if withDB && (os.Getenv("SFS_COMMAND_TEST_MARIADB") != "true" || os.Getenv("SFS_DB_SECRET_TEST_HOST") == "") {
				t.Skip("optional loopback MariaDB fixture not configured")
			}
			if withDB && os.Getenv("SFS_DB_SECRET_TEST_FILE") == "" {
				t.Fatal("missing disposable DB password file setting")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			signal := make(chan struct{})
			output := &gatewayOutput{ready: make(chan struct{})}
			registered := make(chan struct{})
			denied := make(chan struct{})
			var once sync.Once
			var deleted atomic.Int32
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
						_ = c.WriteMessage(websocket.TextMessage, []byte(`{"op":0,"s":1,"t":"READY","d":{"session_id":"fixture","user":{"id":"11"},"application":{"id":"22"},"guilds":[]}}`))
						ready := output.ready
						if withDB {
							ready = registered
						}
						select {
						case <-ready:
						case <-ctx.Done():
							return
						}
						_ = c.WriteMessage(websocket.TextMessage, []byte(`{"op":0,"s":2,"t":"INTERACTION_CREATE","d":{"type":2,"id":"67","application_id":"22","guild_id":"13","channel_id":"17","token":"secret-interaction","member":{"user":{"id":"99"},"permissions":"0"},"data":{"name":"create-system-user","type":1}}}`))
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
				case "/applications/22/guilds/13/commands":
					if !withDB {
						t.Error("REST before a successful settings read")
					}
					if r.Method == http.MethodGet {
						fmt.Fprint(w, "[]")
						return
					}
					var commands []*discordgo.ApplicationCommand
					if r.Method != http.MethodPut || json.NewDecoder(r.Body).Decode(&commands) != nil || len(commands) != 4 {
						t.Error("expected ordinary and admin definitions")
					}
					if phase == "bulk" {
						// 登録が拒否されても用意済みハンドラーは動く。
						w.WriteHeader(http.StatusForbidden)
						fmt.Fprint(w, `{"message":"secret-body","code":50013}`)
					} else {
						for i, c := range commands {
							c.ID, c.GuildID, c.ApplicationID = fmt.Sprint(300+i), "13", "22"
						}
						_ = json.NewEncoder(w).Encode(commands)
					}
					once.Do(func() { close(registered) })
				case "/applications/22/guilds/13/commands/300", "/applications/22/guilds/13/commands/301", "/applications/22/guilds/13/commands/302", "/applications/22/guilds/13/commands/303":
					if r.Method != http.MethodDelete || phase != "cleanup" {
						t.Error("unexpected cleanup")
					}
					deleted.Add(1)
					w.WriteHeader(http.StatusNoContent)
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
			if phase == "cleanup" {
				cmd.Env = append(cmd.Env, "APP_MODE=development")
			}
			if withDB {
				for _, key := range []string{"SFS_COMMAND_TEST_MARIADB", "SFS_DB_SECRET_TEST_HOST", "SFS_DB_SECRET_TEST_USER", "SFS_DB_SECRET_TEST_FILE"} {
					cmd.Env = append(cmd.Env, key+"="+os.Getenv(key))
				}
			}
			cmd.Stdout, cmd.Stderr = output, output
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
			got := output.buf.String()
			// ログ漏えいを検出した場合も、元のログを CI 出力へ転載しない。
			if strings.Contains(got, "secret-") || (withDB && strings.Contains(got, os.Getenv("SFS_DB_SECRET_TEST_FILE"))) {
				t.Fatal("subprocess exposed a fixture secret or its path")
			}
			if phase == "cleanup" && deleted.Load() != 4 {
				t.Errorf("unexpected number of deletes: %d", deleted.Load())
			}
			if (phase == "keep" || phase == "cleanup") && !strings.Contains(got, "job=command_sync status=ok") {
				t.Error("missing startup synchronization")
			}
			if err != nil {
				t.Fatalf("shutdown error: %v", err)
			}
			if phase == "bulk" && !strings.Contains(got, "operation=overwrite command=core failure=forbidden") {
				t.Fatal("missing registration failure classification")
			}
		})
	}
}
