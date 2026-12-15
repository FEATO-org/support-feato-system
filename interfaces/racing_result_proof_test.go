package interfaces

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

func TestRacingReceiptRequiresPublicFinalMessage(t *testing.T) {
	card := narrationStartCard(4)
	card.Scheduled = time.Now().Add(-time.Hour)
	for _, tc := range []struct {
		name, id string
		mutate   func(*discordgo.Message)
	}{
		{"summary, missing text", "", func(m *discordgo.Message) { m.Embeds = nil }},
		{"wrong channel", "", func(m *discordgo.Message) { m.ChannelID = "124" }},
		{"app is not author", "", func(m *discordgo.Message) { m.Author.ID = "440" }},
		{"not a bot", "", func(m *discordgo.Message) { m.Author.Bot = false }},
		{"webhook", "500", func(m *discordgo.Message) { m.WebhookID = "444" }},
		{"wrong edit", "500", func(m *discordgo.Message) { m.ID = "501" }},
		{"still partial", "500", func(m *discordgo.Message) { m.Embeds[0].Description = card.ID }},
		{"no final button", "500", func(m *discordgo.Message) { m.Components = nil }},
		{"wrong button", "500", func(m *discordgo.Message) {
			m.Components[0].(*discordgo.ActionsRow).Components[0].(*discordgo.Button).CustomID += "-changed"
		}},
		{"hidden", "500", func(m *discordgo.Message) { m.Flags = discordgo.MessageFlagsSuppressEmbeds }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session, err := discordgo.New("Bot test")
			if err != nil {
				t.Fatal(err)
			}
			writes := 0
			session.Client = &http.Client{Transport: legacyEvidenceTransport(func(req *http.Request) (*http.Response, error) {
				body := `[{"id":"123","guild_id":"999"}]`
				switch req.Method {
				case http.MethodGet:
					if !strings.HasSuffix(req.URL.Path, "/guilds/999/channels") {
						t.Fatal("unexpected lookup")
					}
				case http.MethodPost, http.MethodPatch:
					writes++
					if (req.Method == http.MethodPatch) != (tc.id != "") {
						t.Fatal("wrong delivery path")
					}
					var m discordgo.Message
					if err := json.NewDecoder(req.Body).Decode(&m); err != nil {
						t.Fatal(err)
					}
					m.ID, m.ChannelID, m.Author = "500", "123", &discordgo.User{ID: "444", Bot: true}
					tc.mutate(&m)
					// discordgo.Message の Components は復号専用。返信には明示して含める。
					data, err := json.Marshal(struct {
						*discordgo.Message
						Components []discordgo.MessageComponent `json:"components"`
					}{&m, m.Components})
					if err != nil {
						t.Fatal(err)
					}
					body = string(data)
				default:
					t.Fatal("unexpected method")
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			})}
			client := RacingDiscordSession{Session: session, ApplicationID: "440", BotUserID: "444"}
			store := &deliveryFakeStore{failCheckpoint: -1}
			w := RacingDeliveryWorker{Store: store, Reader: &deliveryFakeReader{card: card}, Client: client, Channel: "123", Guild: "999", Messages: true}
			job := usecase.RacingDeliveryJob{Kind: "result", Subject: card.ID, Destination: "123", MessageID: tc.id}
			err = w.deliver(t.Context(), job)
			if !errors.Is(err, ErrRacingNarrationUncertain) || store.job.ResultPublished || writes != 1 {
				t.Fatalf("unverified result: err=%v published=%v writes=%d", err, store.job.ResultPublished, writes)
			}
			if tc.id == "" {
				if !store.job.SendUncertain || !errors.Is(w.deliver(t.Context(), store.job), ErrRacingNarrationUncertain) || writes != 1 {
					t.Fatal("unconfirmed POST was retried")
				}
			}
		})
	}
}

func TestRacingLegacyPublicationAcrossRenderers(t *testing.T) {
	card := narrationStartCard(4)
	card.State, card.Owners.Legacy = usecase.Settled, true
	msg := &discordgo.Message{ID: "33", ChannelID: "22", Author: &discordgo.User{ID: "44", Bot: true}}
	match := func() bool { return racingLegacyResultMatches(msg, "22", "33", "44", card) }
	// 2026-12-06.2 の最終更新・Summary・復旧編集の共通本文。馬主表示導入前。
	msg.Embeds = []*discordgo.MessageEmbed{{Description: "**試験競走**  `2027-01-04/01`\n01/04 12:30 JST｜DIV.0 ｜ 0m｜—｜4頭｜結果確定・精算前\n" +
		"1着　1番 一号馬　—\n2着　2番 二号馬　—\n3着　3番 出走馬3　—\n4着　4番 出走馬4　—"}}
	if !match() {
		t.Fatal("original pre-owner result was rejected")
	}
	card = narrationStartCard(8)
	card.State = usecase.Settled
	for i := range card.Entries {
		e := &card.Entries[i]
		e.Name += strings.Repeat("🏇", 130)
		card.Result.Events = append(card.Result.Events, racing.PublicEngineEvent{Phase: "straight", Type: "standard", HorseID: e.HorseID})
	}
	for _, old := range []bool{true, false} {
		stages := racingStagesFromBlocks(card, racingPhaseBlocks(card, old))
		msg.Embeds = racingNarrationEmbeds(racingPublicNarration(stages[len(stages)-1], card, true))
		if len(msg.Embeds) < 2 || !match() {
			t.Fatal("missing multi-embed fixture")
		}
		for _, embed := range msg.Embeds {
			embed.Description = strings.TrimSpace(embed.Description)
		}
		if !match() {
			t.Fatal("Discord trimming at embed boundaries lost the proof")
		}
		msg.Embeds[0].Description += "改変"
		if match() {
			t.Fatal("partial content match proved a different result")
		}
	}
	for _, breakFinish := range []func(*racing.EngineFinish){
		func(f *racing.EngineFinish) { f.HorseID, f.Number = 0, 0 },
		func(f *racing.EngineFinish) { f.Rank = 0 },
		func(f *racing.EngineFinish) { f.Rank = 1 },
	} {
		card = narrationStartCard(4)
		card.State = usecase.Settled
		breakFinish(&card.Result.Finish[1])
		msg.Embeds = racingNarrationEmbeds(racingResult(card))
		if match() {
			t.Fatal("invalid saved finish used as proof")
		}
	}
}
