package interfaces

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/config"
	"github.com/FEATO-org/support-feato-system/infrastructure"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
	"nhooyr.io/websocket"
)

type eewTransport func(*http.Request) (*http.Response, error)

func (f eewTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// 模擬 P2P 配信から DiscordGo の HTTP 要求まで通す。新規送信・編集・
// 429 待ちのどこで停止しても同じ通知を再送せず受信ループも終了する。
func TestEEWNotificationCancellation(t *testing.T) {
	for _, phase := range []string{"send", "edit", "rate-limit"} {
		t.Run(phase, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				c, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer c.CloseNow()
				stamp := time.Now().In(time.FixedZone("JST", 9*60*60)).Format("2006/01/02 15:04:05")
				for i := 1; i <= 2; i++ {
					event := fmt.Sprintf(`{"id":"msg%d","code":556,"time":%q,"issue":{"time":%q,"serial":"%d","eventId":"fixture"}}`, i, stamp, stamp, i)
					if err := c.Write(ctx, websocket.MessageText, []byte(event)); err != nil {
						return
					}
				}
				_, _, _ = c.Read(ctx)
			}))
			defer source.Close()
			dg, err := discordgo.New("Bot fixture")
			if err != nil {
				t.Fatal(err)
			}
			entered := make(chan struct{})
			calls := 0
			dg.Client = &http.Client{Transport: eewTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				defer req.Body.Close()
				if _, ok := req.Context().Deadline(); !ok {
					t.Error("missing notification deadline")
				}
				if phase == "edit" && calls == 1 {
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"73"}`)), Header: make(http.Header)}, nil
				}
				if (req.Method == http.MethodPatch) != (phase == "edit") {
					t.Errorf("unexpected method: %s", req.Method)
				}
				close(entered)
				if phase == "rate-limit" {
					return &http.Response{StatusCode: 429, Body: io.NopCloser(strings.NewReader(`{"retry_after":60}`)), Header: make(http.Header)}, nil
				}
				<-req.Context().Done()
				return nil, req.Context().Err()
			})}
			p := NewP2PEarthquakeInterfaces(config.P2PEarthquake{WebSocketURL: "ws" + strings.TrimPrefix(source.URL, "http")}, ctx, usecase.NewEEW(infrastructure.NewEEWDiscordNotifier(dg, "31")))
			done := make(chan error, 1)
			go func() { done <- p.ReceiveEEW() }()
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("REST not reached")
			}
			cancel()
			select {
			case err := <-done:
				if err != nil || calls != map[string]int{"send": 1, "edit": 2, "rate-limit": 1}[phase] {
					t.Fatalf("calls=%d err=%v", calls, err)
				}
			case <-time.After(time.Second):
				t.Fatal("notification did not stop")
			}
		})
	}
}
