package main

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/FEATO-org/support-feato-system/config"
	"github.com/bwmarrin/discordgo"
	"github.com/gorilla/websocket"
)

type botIdentity struct {
	user, application string
}

type gateway struct {
	session      *discordgo.Session
	open         func(context.Context) error
	close        func() error
	ready        <-chan botIdentity
	disconnected <-chan struct{}
}

func newDiscordGateway(ctx context.Context, token string) (*gateway, error) {
	dg, err := discordgo.New("Bot " + token)
	if err != nil {
		return nil, err
	}
	// SDK 内の再接続待ちは取消できない。初回と切断後を同じループで扱う。
	dg.ShouldReconnectOnError = false
	dg.LogLevel = -1 // SDK のエラー本文や接続先を直接出さない。
	dg.Client = &http.Client{Transport: discordTransport{ctx, http.DefaultTransport}}
	ready := make(chan botIdentity, 1)
	disconnected := make(chan struct{}, 1)
	dg.AddHandler(func(_ *discordgo.Session, r *discordgo.Ready) {
		var id botIdentity
		if r != nil && r.Application != nil && r.User != nil {
			id = botIdentity{user: r.User.ID, application: r.Application.ID}
		}
		select {
		case ready <- id:
		default:
		}
	})
	dg.AddHandler(func(_ *discordgo.Session, _ *discordgo.Disconnect) {
		select {
		case disconnected <- struct{}{}:
		default:
		}
	})
	return &gateway{session: dg, ready: ready, disconnected: disconnected,
		open: func(ctx context.Context) error { return openDiscord(ctx, dg) }, close: dg.Close}, nil
}

// Open は Session のロックを保持したまま Hello と Ready を読むため、
// Close では中断できない。接続の確立中に限りソケットを期限・取消と連動させる。
func openDiscord(ctx context.Context, dg *discordgo.Session) error {
	attempt, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var interrupt func() bool
	dialer := *dg.Dialer
	dialer.NetDialContext = func(_ context.Context, network, address string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(attempt, network, address)
		if err == nil {
			interrupt = context.AfterFunc(attempt, func() { _ = conn.Close() })
		}
		return conn, err
	}
	dg.Dialer = &dialer
	err := dg.Open()
	if interrupt != nil {
		interrupt()
	}
	if err != nil && attempt.Err() != nil {
		return attempt.Err()
	}
	return err
}

// Gateway 検出など WithContext のない SDK 呼出しにも取消と既定の20秒上限を
// 適用する。独立した終了処理や各 worker の短い期限は上書きしない。
type discordTransport struct {
	root context.Context
	next http.RoundTripper
}

func (t discordTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	parent := req.Context()
	if parent.Done() == nil {
		parent = t.root
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	response, err := t.next.RoundTrip(req.WithContext(ctx))
	if err != nil {
		cancel()
		return nil, err
	}
	response.Body = cancelOnClose{ReadCloser: response.Body, cancel: cancel}
	return response, nil
}

type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b cancelOnClose) Close() error {
	defer b.cancel()
	return b.ReadCloser.Close()
}

// Discord の再接続不可コード。本文や URL は診断に使わない。
func gatewayFailure(err error) (string, bool) {
	var ws *websocket.CloseError
	if errors.As(err, &ws) && ws != nil {
		switch ws.Code {
		case 4004:
			return "authentication", true
		case 4010, 4011, 4012, 4013, 4014:
			return "configuration", true
		}
	}
	var rest *discordgo.RESTError
	if errors.As(err, &rest) && rest != nil && rest.Response != nil {
		switch rest.Response.StatusCode {
		case http.StatusUnauthorized:
			return "authentication", true
		case http.StatusForbidden:
			return "forbidden", true
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout", false
	}
	return "unavailable", false
}

func (g *gateway) run(ctx context.Context, retry time.Duration, start func(botIdentity)) {
	started := false
	for ctx.Err() == nil {
		err := g.open(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			failure, permanent := gatewayFailure(err)
			log.Printf("discord job=gateway failure=%s retry=%t", failure, !permanent)
			if permanent {
				return
			}
		} else {
			// Open の成功だけで State.User の存在を仮定しない。再接続時に
			// READY が複数回届いても登録・配送・EEW は最初の一度だけ開始する。
		connected:
			for {
				select {
				case <-ctx.Done():
					return
				case id := <-g.ready:
					if !config.ValidDiscordID(id.user) || !config.ValidDiscordID(id.application) {
						log.Print("discord job=gateway failure=invalid_ready")
						continue
					}
					if !started && ctx.Err() == nil {
						started = true
						start(id)
					}
				case <-g.disconnected:
					if ctx.Err() == nil {
						log.Print("discord job=gateway failure=disconnected retry=true")
					}
					break connected
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry):
		}
	}
}
