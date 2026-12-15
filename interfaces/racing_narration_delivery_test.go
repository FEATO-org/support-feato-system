package interfaces

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

func TestNarrationDiscordDeliveryParity(t *testing.T) {
	for _, tc := range []struct {
		grade    string
		duration time.Duration
	}{{"none", 20 * time.Second}, {"G1", 40 * time.Second}} {
		t.Run(tc.grade, func(t *testing.T) {
			card := narrationStartCard(4)
			card.Grade, card.State = tc.grade, usecase.Settled
			card.Scheduled = time.Now().Add(-time.Hour)
			card.Result.Pace = "high"
			card.Result.Events = []racing.PublicEngineEvent{
				{Phase: "start", Type: "start_delay", HorseID: 41},
				{Phase: "start", Type: "start_delay", HorseID: 67},
				{Phase: "straight", Type: "fade", HorseID: 41},
			}
			session, err := discordgo.New("Bot test")
			if err != nil {
				t.Fatal(err)
			}
			var messages []string
			var sends, checks int
			session.Client = &http.Client{Transport: legacyEvidenceTransport(func(req *http.Request) (*http.Response, error) {
				body := `{"id":"500","channel_id":"123","author":{"id":"444","bot":true}}`
				switch {
				case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/guilds/999/channels"):
					body = `[{"id":"123","guild_id":"999"}]`
				case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/channels/123/messages/500"):
					checks++
					body = fmt.Sprintf(`{"id":"500","channel_id":"123","author":{"id":"444","bot":true},"embeds":[{"description":%q}]}`, card.ID)
				case req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/channels/123/messages"):
					sends++
				case req.Method == http.MethodPatch && strings.HasSuffix(req.URL.Path, "/channels/123/messages/500"):
				default:
					t.Fatalf("unexpected API call %s %s", req.Method, req.URL.Path)
				}
				if req.Method != http.MethodGet {
					data, err := io.ReadAll(req.Body)
					if err != nil {
						t.Fatal(err)
					}
					var payload struct {
						Embeds     []discordgo.MessageEmbed
						Components []struct{ Components []discordgo.Button }
						Mentions   *discordgo.MessageAllowedMentions `json:"allowed_mentions"`
					}
					if err := json.Unmarshal(data, &payload); err != nil {
						t.Fatal(err)
					}
					// Discord は作成・編集とも反映後の Message を返す。
					body = strings.TrimSuffix(body, "}") + "," + strings.TrimPrefix(string(data), "{")
					if payload.Mentions == nil || payload.Mentions.Parse == nil || len(payload.Mentions.Parse) != 0 || len(payload.Embeds) != 1 {
						t.Fatal(payload)
					}
					text := payload.Embeds[0].Description
					if strings.Contains(text, "**確定着順**") {
						if len(payload.Components) != 1 || len(payload.Components[0].Components) != 1 || payload.Components[0].Components[0].CustomID != "sfs-race-public:tickets:"+card.ID {
							t.Fatal(payload.Components)
						}
					} else if len(payload.Components) > 0 {
						t.Fatal("premature buttons")
					}
					messages = append(messages, text)
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			})}
			client := RacingDiscordSession{Session: session, ApplicationID: "440", BotUserID: "444"}
			reader := &deliveryFakeReader{card: card}
			var waited time.Duration
			n := RacingNarrator{Reader: reader, Client: client, Channel: "123", Wait: func(_ context.Context, d time.Duration) error { waited += d; return nil }}
			progress, err := n.Narrate(t.Context(), card.ID, RacingNarrationProgress{})
			if err != nil || !progress.Complete || progress.NextStage != 6 || waited != tc.duration || sends != 1 || len(messages) != 6 {
				t.Fatal(progress, waited, err, messages)
			}
			if !strings.Contains(messages[0], "好スタート") || messages[0] != messages[1] || strings.Contains(messages[1], "ペース") ||
				!strings.Contains(messages[2], "ハイペース") || strings.Contains(messages[2], "一号馬") || !strings.Contains(messages[3], "一号馬") ||
				messages[3] != messages[4] || strings.Contains(messages[4], "着順") || !strings.Contains(messages[5], "4着　4番") {
				t.Fatal(messages)
			}

			store := &deliveryFakeStore{failCheckpoint: -1}
			worker := RacingDeliveryWorker{Store: store, Reader: reader, Client: client, Channel: "123", Guild: "999", Messages: true}
			job := usecase.RacingDeliveryJob{Kind: "result", Subject: card.ID, Destination: "123"}
			if err := worker.deliver(t.Context(), job); err != nil || !store.job.ResultPublished || sends != 2 {
				t.Fatal("summary", err, store.job)
			}
			job.MessageID, job.Stage = "500", 2
			store.failCheckpoint = len(store.checkpoints)
			if err := worker.deliver(t.Context(), job); err == nil {
				t.Fatal("expected lost final checkpoint")
			}
			if err := worker.deliver(t.Context(), job); err != nil || store.job.Stage != 6 || !store.job.ResultPublished {
				t.Fatal("recovery", err, store.job)
			}
			job.ManualRetry = true
			if err := worker.deliver(t.Context(), job); err != nil || checks != 1 || sends != 2 || len(messages) != 10 {
				t.Fatal("manual retry", err, checks, sends, len(messages))
			}
			for _, msg := range messages[6:] {
				if msg != messages[5] {
					t.Fatal("result changed on retry", msg)
				}
			}
			discord := NewRacingDiscord(&racingFakeReader{card: card}, new(racingFakeFinance), "100")
			chat := new(racingFakeDiscord)
			_, err = discord.Handle(t.Context(), chat, racingCommand("300", "race", "result", &discordgo.ApplicationCommandInteractionDataOption{Name: "race-id", Type: discordgo.ApplicationCommandOptionString, Value: card.ID}))
			if err != nil || !chat.private || !strings.HasSuffix(chat.text, "\n"+messages[5]) {
				t.Fatal("history", err, chat.text)
			}
			reader.card.PreActivationSkip = true
			if err := worker.deliver(t.Context(), job); !errors.Is(err, usecase.ErrDeliveryOutOfScope) || len(messages) != 10 {
				t.Fatal("pre-activation result posted", err)
			}
		})
	}
}
