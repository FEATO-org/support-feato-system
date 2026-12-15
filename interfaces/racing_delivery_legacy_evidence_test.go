package interfaces

import (
	"context"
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

func TestLegacyResultEvidence(t *testing.T) {
	card := racingRaceCard()
	card.State = usecase.Settled
	card.Result = &racing.PublicEngineResult{RaceID: card.ID, Finish: []racing.EngineFinish{
		{Rank: 1, HorseID: 41, Number: 1}, {Rank: 2, HorseID: 67, Number: 2, GapDisplay: "クビ"},
	}}
	published := card
	published.State = usecase.ResultConfirmed
	legacy := racingResult(published)
	stages := racingNarrationStages(published)
	final := racingPublicNarration(stages[len(stages)-1], published, true)
	makeMessage := func(content string) *discordgo.Message {
		return &discordgo.Message{ID: "33", ChannelID: "22", Author: &discordgo.User{ID: "44", Bot: true}, Embeds: []*discordgo.MessageEmbed{{Description: content}}}
	}
	for _, tc := range []struct {
		name     string
		message  *discordgo.Message
		expected bool
	}{
		{"legacy final, summary and recovery edit", makeMessage(legacy), true},
		{"current final", makeMessage(final), true},
		{"narration in progress", makeMessage(stages[4]), false},
		{"final heading without standings", makeMessage("**確定着順**\n" + card.ID), false},
		{"different result", makeMessage(strings.Replace(legacy, "2着", "3着", 1)), false},
		{"other race", makeMessage(strings.ReplaceAll(legacy, card.ID, "2027-01-04/02")), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := racingLegacyResultMatches(tc.message, "22", "33", "44", card); got != tc.expected {
				t.Fatalf("got %v", got)
			}
		})
	}
	for _, change := range []func(*discordgo.Message){
		func(m *discordgo.Message) { m.ChannelID = "23" },
		func(m *discordgo.Message) { m.ID = "34" },
		func(m *discordgo.Message) { m.Author.ID = "45" },
		func(m *discordgo.Message) { m.Author.Bot = false },
		func(m *discordgo.Message) { m.WebhookID = "44" },
		func(m *discordgo.Message) { m.Flags = discordgo.MessageFlagsEphemeral },
		func(m *discordgo.Message) { m.Flags = discordgo.MessageFlagsSuppressEmbeds },
		func(m *discordgo.Message) {
			m.Embeds[0].Footer = &discordgo.MessageEmbedFooter{Text: "着順未確定"}
		},
	} {
		m := makeMessage(legacy)
		change(m)
		if racingLegacyResultMatches(m, "22", "33", "44", card) {
			t.Fatal("incorrect identity accepted")
		}
	}
	card.Result.Finish = card.Result.Finish[:1]
	if racingLegacyResultMatches(makeMessage(legacy), "22", "33", "44", card) {
		t.Fatal("partial saved result accepted")
	}
}

func TestLegacyEvidenceAcceptsOnlyExactPre119Narration(t *testing.T) {
	card := narrationStartCard(4)
	card.Result.Events = []racing.PublicEngineEvent{{Phase: "start", Type: "start_delay", HorseID: 41}}
	const empty = "この区間の公開イベント記録はありません。"
	// #79 の既存投稿を、新レンダラーの出力から組み立てず固定する。
	old := "**試験競走** | 2027-01-04/01\n\n" +
		"**発走**\nさあ、スタートです。\n1番一号馬、出遅れています。\n\n" +
		"**序盤**\nレースは序盤へ。\n" + empty + "\n\n" +
		"**中盤**\nレースは中盤に入ります。\n" + empty + "\n\n" +
		"**最後の直線**\nレースは直線へ。\n" + empty + "\n\n" +
		"**ゴール前**\nまもなくゴールです。\n" + empty + "\n\n" +
		"**確定着順**\n1番一号馬が1着でゴールイン！\n" + racingResult(card)
	card.State = usecase.Settled
	msg := &discordgo.Message{ID: "33", ChannelID: "22", Author: &discordgo.User{ID: "44", Bot: true}, Embeds: []*discordgo.MessageEmbed{{Description: old}}}
	if !racingLegacyResultMatches(msg, "22", "33", "44", card) {
		t.Fatal("existing public result no longer verifiable")
	}
	msg.Embeds[0].Description = strings.Replace(old, "1番一号馬、出遅れています。", "2番二号馬、出遅れています。", 1)
	if racingLegacyResultMatches(msg, "22", "33", "44", card) {
		t.Fatal("altered narration was accepted on finish order alone")
	}
}

type legacyEvidenceTransport func(*http.Request) (*http.Response, error)

func (f legacyEvidenceTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestLegacyResultReadOnlyDiscord(t *testing.T) {
	card := racingRaceCard()
	card.State = usecase.Settled
	card.Result = &racing.PublicEngineResult{RaceID: card.ID, Finish: []racing.EngineFinish{{Rank: 1, HorseID: 41, Number: 1}, {Rank: 2, HorseID: 67, Number: 2}}}
	payload := racingResult(card)
	for _, tc := range []struct {
		name         string
		channelGuild string
		status       int
		want         error
	}{
		{"matching message", "11", http.StatusOK, nil},
		{"different guild", "12", http.StatusOK, ErrRacingLegacyResultMismatch},
		{"deleted message", "11", http.StatusNotFound, ErrRacingNarrationMissing},
		{"forbidden", "11", http.StatusForbidden, ErrRacingDeliveryPermission},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session, err := discordgo.New("Bot test")
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			session.Client = &http.Client{Transport: legacyEvidenceTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.Method != http.MethodGet {
					t.Fatalf("unexpected method %s", req.Method)
				}
				status := http.StatusOK
				var body string
				if strings.HasSuffix(req.URL.Path, "/channels/22") {
					body = fmt.Sprintf(`{"id":"22","guild_id":%q}`, tc.channelGuild)
				} else if strings.HasSuffix(req.URL.Path, "/channels/22/messages/33") {
					status = tc.status
					body = fmt.Sprintf(`{"id":"33","channel_id":"22","author":{"id":"44","bot":true},"embeds":[{"description":%q}]}`, payload)
				} else {
					t.Fatalf("unexpected path %s", req.URL.Path)
				}
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			})}
			err = (RacingDiscordSession{Session: session, ApplicationID: "45", BotUserID: "44"}).VerifyLegacyRacingResult(context.Background(), "11", "22", "33", card)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if tc.channelGuild != "11" && calls != 1 {
				t.Fatalf("unexpected message fetch after guild mismatch: %d", calls)
			}
		})
	}
}

func TestLegacyResultReadIgnoresSharedDiscordBuckets(t *testing.T) {
	card := racingRaceCard()
	card.State = usecase.Settled
	card.Result = &racing.PublicEngineResult{RaceID: card.ID, Finish: []racing.EngineFinish{{Rank: 1, HorseID: 41, Number: 1}, {Rank: 2, HorseID: 67, Number: 2}}}
	session, err := discordgo.New("Bot test")
	if err != nil {
		t.Fatal(err)
	}
	session.Client = &http.Client{Transport: legacyEvidenceTransport(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("Authorization") != "Bot test" {
			t.Error("missing credentials on isolated read")
		}
		body := `{"id":"22","guild_id":"11"}`
		if strings.HasSuffix(req.URL.Path, "/messages/33") {
			body = fmt.Sprintf(`{"id":"33","channel_id":"22","author":{"id":"44","bot":true},"embeds":[{"description":%q}]}`, racingResult(card))
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	})}
	channelBucket := session.Ratelimiter.LockBucket(discordgo.EndpointChannel("22"))
	messageBucket := session.Ratelimiter.LockBucket(discordgo.EndpointChannelMessage("22", ""))
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		done <- (RacingDiscordSession{Session: session, ApplicationID: "45", BotUserID: "44"}).VerifyLegacyRacingResult(ctx, "11", "22", "33", card)
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("isolated read failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Error("isolated read blocked on normal session buckets")
		messageBucket.Release(nil)
		channelBucket.Release(nil)
		<-done
		return
	}
	messageBucket.Release(nil)
	channelBucket.Release(nil)
}

func TestLegacyResultReadRespectsDiscordRetryAfter(t *testing.T) {
	session, err := discordgo.New("Bot test")
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	session.Client = &http.Client{Transport: legacyEvidenceTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusTooManyRequests, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"retry_after":12.5,"message":"private response"}`)), Request: req}, nil
	})}
	err = (RacingDiscordSession{Session: session, ApplicationID: "45", BotUserID: "44"}).VerifyLegacyRacingResult(context.Background(), "11", "22", "33", racingRaceCard())
	var limited *racingRateLimit
	if !errors.As(err, &limited) || limited.delay != 12500*time.Millisecond || calls != 1 {
		t.Fatalf("unexpected 429 outcome: %v (%d requests)", err, calls)
	}
	if strings.Contains(err.Error(), "private response") {
		t.Fatal("response body leaked in error")
	}
}

func TestLegacyCancellationAndTruncation(t *testing.T) {
	card := racingRaceCard()
	card.Cancelled = true
	card.State = usecase.Refunded
	published := card
	published.State = usecase.Cancelled
	message := &discordgo.Message{ID: "33", ChannelID: "22", Author: &discordgo.User{ID: "44", Bot: true}, Embeds: []*discordgo.MessageEmbed{{Description: racingResult(published)}}}
	if !racingLegacyResultMatches(message, "22", "33", "44", card) {
		t.Fatal("cancelled result rejected")
	}
	card.PreActivationSkip = true
	if racingLegacyResultMatches(message, "22", "33", "44", card) {
		t.Fatal("pre-activation skip accepted")
	}
	card = racingRaceCard()
	card.State = usecase.Settled
	card.Entries[1].Name = strings.Repeat("馬", 2100)
	card.Result = &racing.PublicEngineResult{RaceID: card.ID, Finish: []racing.EngineFinish{{Rank: 1, HorseID: 41, Number: 1}, {Rank: 2, HorseID: 67, Number: 2}}}
	message.Embeds[0].Description = limitRacingText(racingResult(card))
	if racingLegacyResultMatches(message, "22", "33", "44", card) {
		t.Fatal("truncated result accepted")
	}
}

func TestLegacyReadErrorClassification(t *testing.T) {
	for _, tc := range []struct {
		status  int
		message bool
		want    error
	}{
		{http.StatusForbidden, true, ErrRacingDeliveryPermission},
		{http.StatusNotFound, true, ErrRacingNarrationMissing},
		{http.StatusNotFound, false, ErrRacingDeliveryPermission},
	} {
		err := &discordgo.RESTError{Response: &http.Response{StatusCode: tc.status}}
		if got := racingLegacyReadError(err, tc.message); !errors.Is(got, tc.want) {
			t.Fatalf("status %d got %v want %v", tc.status, got, tc.want)
		}
	}
	var limited *racingRateLimit
	if got := racingLegacyReadError(&discordgo.RESTError{Response: &http.Response{StatusCode: http.StatusTooManyRequests}}, true); !errors.As(got, &limited) {
		t.Fatalf("429 got %v", got)
	}
	if got := racingLegacyReadError(context.DeadlineExceeded, true); !errors.Is(got, context.DeadlineExceeded) {
		t.Fatalf("timeout got %v", got)
	}
}
