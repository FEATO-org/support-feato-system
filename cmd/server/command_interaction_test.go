package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type interactionWire struct {
	*commandWire
	acks    int
	replies []string
}

func (w *interactionWire) RoundTrip(req *http.Request) (*http.Response, error) {
	if strings.Contains(req.URL.Path, "/applications/") {
		return w.commandWire.RoundTrip(req)
	}
	defer req.Body.Close()
	switch req.Method {
	case http.MethodPost:
		var reply discordgo.InteractionResponse
		if err := json.NewDecoder(req.Body).Decode(&reply); err != nil || reply.Data == nil || reply.Data.Flags&discordgo.MessageFlagsEphemeral == 0 {
			w.t.Fatal("expected private acknowledgement")
		}
		w.acks++
	case http.MethodPatch:
		var edit discordgo.WebhookEdit
		if err := json.NewDecoder(req.Body).Decode(&edit); err != nil || edit.Embeds == nil || len(*edit.Embeds) != 1 {
			w.t.Fatal("expected original response edit")
		}
		w.replies = append(w.replies, (*edit.Embeds)[0].Description)
	default:
		w.t.Fatal("unexpected interaction request")
	}
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("{}")), Request: req}, nil
}

func TestCommandInteractionDuringMove(t *testing.T) {
	s, w := newSyncFixture(t)
	wire := &interactionWire{commandWire: w}
	session := s.client.Session
	session.Client.Transport = wire
	var current atomic.Value
	current.Store("100")
	s.settings = func(context.Context) (usecase.RacingSettings, error) {
		guild := current.Load().(string)
		if guild == "error" {
			return usecase.RacingSettings{}, errors.New("offline")
		}
		return usecase.RacingSettings{GuildID: guild}, nil
	}
	routes := testRoutes(s)
	reg, err := buildRegistry(testEntries(routes))
	if err != nil {
		t.Fatal(err)
	}
	s.registry = reg
	ctx := syncContext(t)
	gate := &requests{ctx: ctx}
	gate.accept(true)
	handle := reg.dispatch(routes, gate.begin)
	entered, release := make(chan struct{}), make(chan struct{})
	w.hook = func(req *http.Request, g string, _ []*discordgo.ApplicationCommand) (int, string, error) {
		if g == "100" && req.Method == "PUT" {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return 0, "", ctx.Err()
			}
		}
		return 0, "", nil
	}
	done := make(chan error, 1)
	go func() { done <- s.reconcile(ctx) }()
	await(t, entered)
	data := discordgo.ApplicationCommandInteractionData{CommandType: 1, Name: "race", Options: []*discordgo.ApplicationCommandInteractionDataOption{{Name: "course", Type: 1}}}
	call := &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{
		ID: "8", AppID: "22", GuildID: "100", ChannelID: "9", Token: "secret", Type: discordgo.InteractionApplicationCommand,
		Member: &discordgo.Member{User: &discordgo.User{ID: "7"}}, Data: data,
	}}
	// 登録の完了を待たず、各操作時点の DB 設定で照合する。
	handle(session, call)
	current.Store("200")
	handle(session, call)
	call.GuildID = "200"
	handle(session, call)
	current.Store("error")
	handle(session, call)
	current.Store("200")
	data.CommandType = discordgo.UserApplicationCommand
	call.Data = data
	handle(session, call)
	call.Type, call.Data = discordgo.InteractionMessageComponent, discordgo.MessageComponentInteractionData{CustomID: "race"}
	handle(session, call)
	close(release)
	if err := await(t, done); !errors.Is(err, errScopeChanged) {
		t.Fatal("stale sync not stopped")
	}
	if wire.acks != 4 || len(wire.replies) != 4 {
		t.Fatalf("routing: ack=%d replies=%d", wire.acks, len(wire.replies))
	}
	for i, reply := range wire.replies {
		if strings.Contains(reply, "このサーバーでは利用できません") != (i == 1 || i == 3) {
			t.Fatalf("scope check %d: %q", i, reply)
		}
	}
}
