package interfaces

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type fgbRankingReader struct {
	bonusReader
	rows  []usecase.FGBRank
	err   error
	reads int
}

func (r *fgbRankingReader) FGRanking(_ context.Context, roi bool) ([]usecase.FGBRank, error) {
	r.reads++
	if roi {
		rate := 1.25
		return []usecase.FGBRank{{User: "10001", Rank: 1, ROI: &rate, Tickets: 5}}, r.err
	}
	return r.rows, r.err
}
func (r *fgbRankingReader) Account(context.Context, string) (usecase.FinanceAccount, error) {
	return usecase.FinanceAccount{Joined: true, ConsentVersion: "2", Balance: fgb.Balances{Debt: 7789}}, nil
}
func (r *fgbRankingReader) Tickets(context.Context, string, int64) (usecase.RacingPage[usecase.RacingOwnTicket], error) {
	return usecase.RacingPage[usecase.RacingOwnTicket]{}, nil
}
func (r *fgbRankingReader) RacingRanking(context.Context, bool) ([]usecase.RacingRank, error) {
	return []usecase.RacingRank{{Rank: 1, Name: "競走馬", Starts: 5, Wins: 1}}, nil
}

type fgbRankingFinance struct {
	racingFakeFinance
	consent string
}

func (f *fgbRankingFinance) Join(_ context.Context, _, _, version string) error {
	f.consent = version
	return nil
}

type fgbRankingDiscord struct {
	racingFakeDiscord
	lookups, posts   []string
	sendErr, editErr error
}

func (c *fgbRankingDiscord) AcknowledgeUpdate(context.Context, *discordgo.Interaction) error {
	return errors.New("ranking must not edit the source")
}
func (c *fgbRankingDiscord) Edit(ctx context.Context, i *discordgo.Interaction, msg string, buttons []discordgo.MessageComponent) error {
	if c.editErr != nil {
		return c.editErr
	}
	return c.racingFakeDiscord.Edit(ctx, i, msg, buttons)
}
func (c *fgbRankingDiscord) Member(ctx context.Context, guild, user string) (*discordgo.Member, error) {
	c.lookups = append(c.lookups, user)
	if _, ok := ctx.Deadline(); !ok || guild != "100" {
		return nil, errors.New("wrong scope")
	}
	m := &discordgo.Member{GuildID: guild, Nick: "同名", User: &discordgo.User{ID: user}}
	switch user {
	case "10003":
		m.Nick = "*馬*\n\u202e"
	case "10004":
		m.User.ID = "998"
	case "10005":
		return nil, errors.New("network error: private ID")
	case "10006":
		m.Nick = "<@123456789012345678> @everyone"
	case "10007":
		m.Nick = user
	case "10008":
		m.GuildID = "101"
	case "10009":
		m.Nick = "次の参加者"
	}
	return m, nil
}
func (c *fgbRankingDiscord) publishFGBRanking(_ context.Context, _ *discordgo.Interaction, text string) error {
	c.posts = append(c.posts, text)
	return c.sendErr
}

func fgbOption(k, v string) *discordgo.ApplicationCommandInteractionDataOption {
	return &discordgo.ApplicationCommandInteractionDataOption{Name: k, Type: discordgo.ApplicationCommandOptionString, Value: v}
}
func fgbRank(action string, opts ...*discordgo.ApplicationCommandInteractionDataOption) *discordgo.InteractionCreate {
	return racingCommand("301", "fgb", "ranking", append([]*discordgo.ApplicationCommandInteractionDataOption{fgbOption("action", action)}, opts...)...)
}
func fgbClick(user, id, token string) *discordgo.InteractionCreate {
	evt := racingClick(user, id, token)
	evt.Data = discordgo.MessageComponentInteractionData{CustomID: token, ComponentType: discordgo.ButtonComponent}
	evt.Message = &discordgo.Message{Flags: discordgo.MessageFlagsEphemeral}
	return evt
}

func fgbRankBot() (*RacingDiscord, *fgbRankingReader, *fgbRankingFinance) {
	reader := new(fgbRankingReader)
	for j := 1; j <= 9; j++ {
		reader.rows = append(reader.rows, usecase.FGBRank{User: fmt.Sprint(10000 + j), Rank: j, NetWorth: int64(1000 - j)})
	}
	finance := new(fgbRankingFinance)
	bot := NewRacingDiscord(reader, finance, "100")
	now := time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)
	bot.now = func() time.Time { return now }
	bot.SetModeReader(func(context.Context) (usecase.RacingMode, error) { return usecase.RacingActive, nil })
	bot.SetFGBRanking("100", now, func(context.Context) (usecase.RacingSettings, error) {
		return usecase.RacingSettings{GuildID: "100", Revision: 1}, nil
	})
	return bot, reader, finance
}

func fgbHandle(t *testing.T, bot *RacingDiscord, evt *discordgo.InteractionCreate) *fgbRankingDiscord {
	t.Helper()
	client := new(fgbRankingDiscord)
	if ok, err := bot.Handle(t.Context(), client, evt); !ok || err != nil || !client.private || client.text == "" {
		t.Fatalf("private interaction: %t %v %+v", ok, err, client)
	}
	return client
}

func TestFGBRankingDiscordScopePagesAndNames(t *testing.T) {
	bot, reader, _ := fgbRankBot()
	result := fgbHandle(t, bot, fgbRank("net"))
	if len(result.posts) != 1 || len(result.lookups) != 8 || strings.Contains(result.text, "同名") {
		t.Fatalf("wrong first page: %+v", result)
	}
	text := result.posts[0]
	if !strings.Contains(text, "FGBランキング｜現在の純資産") || !strings.Contains(text, "1 / 2 ページ") ||
		strings.Count(text, "同名") != 2 || !strings.Contains(text, "\\*馬\\*") || strings.Count(text, "識別不能") != 5 {
		t.Fatal(text)
	}
	for _, bad := range []string{"1000", "123456789", "@", "次の参加者", "債務", "7789", "network error", "\u202e"} {
		if strings.Contains(text, bad) {
			t.Fatalf("leak %q: %s", bad, text)
		}
	}
	row := result.buttons[0].(discordgo.ActionsRow)
	next, switchROI := row.Components[0].(discordgo.Button).CustomID, row.Components[1].(discordgo.Button).CustomID
	wrongChannel := fgbClick("301", "910", next)
	wrongChannel.ChannelID = "201"
	wrongGuild := fgbClick("301", "911", next)
	wrongGuild.GuildID = "101"
	for _, evt := range []*discordgo.InteractionCreate{wrongChannel, wrongGuild, fgbClick("302", "912", next)} {
		denied := fgbHandle(t, bot, evt)
		if len(denied.posts) != 0 || reader.reads != 1 {
			t.Fatal("unbound control accepted")
		}
	}
	second := fgbHandle(t, bot, fgbClick("301", "913", next))
	if !slices.Equal(second.lookups, []string{"10009"}) || len(second.posts) != 1 || !strings.Contains(second.posts[0], "9位　次の参加者｜991 F$") {
		t.Fatal(second)
	}
	if got := fgbHandle(t, bot, fgbClick("301", "914", next)); len(got.posts) > 0 {
		t.Fatal("page replay accepted")
	}
	roi := fgbHandle(t, bot, fgbClick("301", "915", switchROI))
	if len(roi.posts) != 1 || !strings.Contains(roi.posts[0], "125.00%（5枚）") || strings.Contains(roi.posts[0], "F$") {
		t.Fatal(roi)
	}
	evenLater := bot.now().Add(2 * time.Minute)
	bot.now = func() time.Time { return evenLater }
	expired := fgbHandle(t, bot, fgbClick("301", "916", racingButton(t, &second.racingFakeDiscord)))
	if len(expired.posts) != 0 || !strings.Contains(expired.text, "期限切れ") {
		t.Fatal("expired token accepted")
	}
}

func TestFGBRankingRequestedPage(t *testing.T) {
	bot, reader, _ := fgbRankBot()
	page := func(n int) *discordgo.InteractionCreate {
		return fgbRank("net", &discordgo.ApplicationCommandInteractionDataOption{Name: "page", Type: discordgo.ApplicationCommandOptionInteger, Value: float64(n)})
	}
	direct := fgbHandle(t, bot, page(2))
	if !slices.Equal(direct.lookups, []string{"10009"}) || len(direct.posts) != 1 || !strings.Contains(direct.posts[0], "2 / 2 ページ") {
		t.Fatal(direct)
	}
	for _, n := range []int{0, 3, 101} {
		rejected := fgbHandle(t, bot, page(n))
		if len(rejected.posts) != 0 || len(rejected.lookups) != 0 {
			t.Fatalf("empty or invalid page %d published", n)
		}
	}
	reader.rows = nil
	if empty := fgbHandle(t, bot, page(1)); len(empty.posts) > 0 || !strings.Contains(empty.text, "該当する記録はありません") {
		t.Fatal(empty)
	}
}

func TestFGBRankingFailsClosed(t *testing.T) {
	for _, tt := range []string{"default", "future", "wrong-notice", "stale", "unavailable", "changed", "dm", "guild", "bot", "read-error", "inactive", "bad-channel"} {
		t.Run(tt, func(t *testing.T) {
			bot, reader, _ := fgbRankBot()
			call := fgbRank("net")
			switch tt {
			case "default":
				bot.ranking = fgbRankingPublication{}
			case "future":
				bot.ranking.from = bot.now().Add(time.Second)
			case "wrong-notice":
				bot.ranking.guild = "101"
			case "stale", "unavailable", "changed":
				reads := 0
				bot.ranking.settings = func(context.Context) (usecase.RacingSettings, error) {
					reads++
					switch tt {
					case "stale":
						return usecase.RacingSettings{GuildID: "101"}, nil
					case "unavailable":
						return usecase.RacingSettings{}, errors.New("private")
					}
					return usecase.RacingSettings{GuildID: "100", Revision: int64(reads)}, nil
				}
			case "dm":
				call.GuildID = ""
				call.Member = nil
			case "guild":
				call.GuildID = "101"
			case "bot":
				call.Member.User.Bot = true
			case "read-error":
				reader.err = errors.New("private")
			case "inactive":
				bot.SetModeReader(func(context.Context) (usecase.RacingMode, error) { return usecase.RacingUnconfigured, nil })
			case "bad-channel":
				call.ChannelID = ""
			}
			c := fgbHandle(t, bot, call)
			if len(c.posts) != 0 || strings.Contains(c.text, "private") || len(c.buttons) > 0 ||
				tt != "read-error" && tt != "changed" && reader.reads != 0 {
				t.Fatal(c)
			}
		})
	}
	bot, _, _ := fgbRankBot()
	failure := errors.New("private")
	c := &fgbRankingDiscord{editErr: failure}
	if _, err := bot.Handle(t.Context(), c, fgbRank("net")); !errors.Is(err, failure) || len(c.posts) != 0 {
		t.Fatal("public response before private edit")
	}
	c = &fgbRankingDiscord{sendErr: failure}
	if _, err := bot.Handle(t.Context(), c, fgbRank("net")); err != nil || len(c.posts) != 1 || !c.private || !strings.Contains(c.text, "確認できません") || strings.Contains(c.text, "private") {
		t.Fatal("publish failed", err, c)
	}
}

func TestFGBRankingMigrationAndVisibility(t *testing.T) {
	var rank *discordgo.ApplicationCommandOption
	for _, root := range RacingDiscordCommands() {
		if root.Name == "fgb" {
			for _, sub := range root.Options {
				if sub.Name == "ranking" {
					rank = sub
				}
			}
		}
	}
	if rank == nil || len(rank.Options) != 2 || rank.Options[0].Name != "action" || rank.Options[1].Name != "page" || len(rank.Options[0].Choices) != 2 ||
		rank.Options[0].Choices[0].Value != "net" || rank.Options[0].Choices[1].Value != "roi" {
		t.Fatal("unexpected FGB ranking definition")
	}
	bot, reader, finance := fgbRankBot()
	for _, call := range []*discordgo.InteractionCreate{
		fgbRank("opt-in", fgbOption("alias", "private")), fgbRank("opt-out"), fgbRank("net", fgbOption("alias", "private")),
		fgbRank("roi", fgbOption("action", "net")), fgbRank("net", fgbOption("page", "1")), fgbRank("net", nil),
		racingCommand("301", "fgb", "report", fgbOption("scope", "self")), racingCommand("301", "fgb", "report", fgbOption("scope", "public")),
		racingCommand("301", "fgb", "history"), racingCommand("301", "fgb", "leave"), racingCommand("301", "race", "tickets"),
		racingCommand("301", "race", "notifications", fgbOption("action", "status")), racingCommand("301", "race", "ranking", fgbOption("kind", "horse")),
	} {
		if result := fgbHandle(t, bot, call); len(result.posts) != 0 || strings.Contains(result.text, "private") || reader.reads != 0 {
			t.Fatal(result)
		}
	}
	for _, action := range []string{"join", "ranking", "page:fgb-ranking"} {
		token, err := bot.flowToken(racingPrompt{actor: racingActor{"100", "200", "301"}, action: action, alias: "net", cursor: 1})
		if err != nil {
			t.Fatal(err)
		}
		rejected := fgbHandle(t, bot, fgbClick("301", "970", token))
		if len(rejected.posts) != 0 || !strings.Contains(rejected.text, "期限切れ") || finance.consent != "" || reader.reads != 0 {
			t.Fatalf("accepted obsolete confirmation: %s", action)
		}
	}
	balance := fgbHandle(t, bot, racingCommand("301", "fgb", "balance"))
	if !strings.Contains(balance.text, "7789") || !strings.Contains(balance.text, "/fgb join") || len(balance.posts) > 0 {
		t.Fatal(balance)
	}
	join := fgbHandle(t, bot, racingCommand("301", "fgb", "join"))
	for _, text := range []string{"参加同意 v3", "個別に非公開にはできません", "/fgb leave", "確定購入枚数", "週間報奨金"} {
		if !strings.Contains(join.text, text) {
			t.Fatal(join.text)
		}
	}
	confirmed := fgbHandle(t, bot, fgbClick("301", "971", racingButton(t, &join.racingFakeDiscord)))
	if finance.consent != "3" || len(join.posts)+len(confirmed.posts) != 0 {
		t.Fatal("new confirmation failed")
	}
}

type fgbTransport func(*http.Request) (*http.Response, error)

func (f fgbTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestFGBRankingDiscordWebhook(t *testing.T) {
	bot, reader, _ := fgbRankBot()
	reader.rows = reader.rows[:1]
	session, err := discordgo.New("Bot fixture")
	if err != nil {
		t.Fatal(err)
	}
	var events []string
	session.Client = &http.Client{Transport: fgbTransport(func(req *http.Request) (*http.Response, error) {
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatal(err)
		}
		body := string(raw)
		response := "{}"
		switch {
		case req.Method == "POST" && strings.HasSuffix(req.URL.Path, "/interactions/903/test/callback"):
			events = append(events, "defer")
			if !strings.Contains(body, `"flags":64`) || !strings.Contains(body, `"type":5`) {
				t.Fatal(body)
			}
		case req.Method == "PATCH" && strings.HasSuffix(req.URL.Path, "/webhooks/44/test/messages/@original"):
			events = append(events, "controls")
			if !strings.Contains(body, "custom_id") || strings.Contains(body, "参加者A") {
				t.Fatal(body)
			}
			response = `{"id":"90","channel_id":"200","flags":64}`
		case req.Method == "GET" && strings.HasSuffix(req.URL.Path, "/guilds/100/members/10001"):
			events = append(events, "member")
			response = `{"user":{"id":"10001","username":"not used"},"nick":"参加者A"}`
		case req.Method == "POST" && strings.HasSuffix(req.URL.Path, "/webhooks/44/test"):
			events = append(events, "publish")
			var payload struct {
				Flags      int
				Components []json.RawMessage
				Mentions   *discordgo.MessageAllowedMentions `json:"allowed_mentions"`
			}
			if err := json.Unmarshal(raw, &payload); err != nil || payload.Flags != 0 || len(payload.Components) != 0 || payload.Mentions == nil ||
				payload.Mentions.Parse == nil || len(payload.Mentions.Parse) != 0 || !strings.Contains(body, "参加者A｜999 F$") || strings.Contains(body, "10001") {
				t.Fatal("unsafe public payload", body, err)
			}
			response = `{"id":"91","channel_id":"200","flags":0}`
		default:
			t.Fatal("unexpected request", req.Method, req.URL.Path)
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(response)), Request: req}, nil
	})}
	call := fgbRank("net")
	call.AppID, call.Token = "44", "test"
	ok, err := bot.Handle(t.Context(), RacingDiscordSession{Session: session, ApplicationID: "44"}, call)
	if !ok || err != nil || !slices.Equal(events, []string{"defer", "controls", "member", "publish"}) {
		t.Fatal(ok, err, events)
	}
}
