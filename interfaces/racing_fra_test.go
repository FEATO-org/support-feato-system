package interfaces

import (
	"context"
	"errors"
	"math"
	"math/big"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type fraTestReader struct {
	racingFakeReader
	calls  []usecase.FRARequest
	report usecase.FRAReport
}

func (r *fraTestReader) FRAReport(ctx context.Context, q usecase.FRARequest) (usecase.FRAReport, error) {
	if until, ok := ctx.Deadline(); !ok || time.Until(until) > 15*time.Second {
		return usecase.FRAReport{}, errors.New("no read budget")
	}
	r.calls = append(r.calls, q)
	if !q.Admin {
		return usecase.FRAReport{AsOf: r.report.AsOf}, nil
	}
	return r.report, r.readErr
}

type fraClient struct {
	racingFakeDiscord
	updated bool
}

func (c *fraClient) AcknowledgeUpdate(_ context.Context, i *discordgo.Interaction) error {
	c.updated = true
	c.private = i.Message.Flags&discordgo.MessageFlagsEphemeral != 0
	return nil
}

func TestFRACommandPrivacyAndPaging(t *testing.T) {
	found := map[string]bool{}
	for _, root := range RacingDiscordCommands() {
		if len(root.Options) > 25 {
			t.Fatal("subcommand limit")
		}
		for _, sub := range root.Options {
			found[root.Name+"/"+sub.Name] = true
		}
	}
	for _, cmd := range []string{"race/fra-report", "race/win5", "race/ranking", "fgb/ranking", "fgb/report"} {
		if !found[cmd] {
			t.Fatal(cmd)
		}
	}
	clock := time.Date(2027, 1, 12, 12, 34, 56, 0, usecase.RacingJST())
	reader := &fraTestReader{}
	adapter := NewRacingDiscord(reader, nil, "100")
	adapter.now = func() time.Time { return clock }
	amount := &usecase.FRAAmounts{Tickets: 5, Sales: *big.NewInt(60), Payout: *big.NewInt(120), Refunds: big.NewInt(900)}
	reader.report = usecase.FRAReport{AsOf: clock.UTC(), Total: usecase.FRARow{Completed: 2, Amounts: amount}}
	for i := range 13 {
		reader.report.Weeks = append(reader.report.Weeks, usecase.FRARow{Key: clock.AddDate(0, 0, -7*i-1).Format(time.DateOnly), Amounts: amount})
	}
	handle := func(i *discordgo.InteractionCreate, read, update bool) *fraClient {
		t.Helper()
		c := new(fraClient)
		n := len(reader.calls)
		ok, err := adapter.Handle(t.Context(), c, i)
		if !ok || err != nil || !c.private || c.updated != update || (len(reader.calls) == n) == read ||
			len(utf16.Encode([]rune(c.text))) > 3900 || strings.Contains(c.text, "84510077") || strings.Contains(c.text, "%!") {
			t.Fatalf("handle: %t %v %+v %d → %d", ok, err, c, n, len(reader.calls))
		}
		if !read && (len(c.buttons) > 0 || strings.Contains(c.text, "売上")) {
			t.Fatal(c.text)
		}
		return c
	}
	option := func(key, value string) *discordgo.ApplicationCommandInteractionDataOption {
		return &discordgo.ApplicationCommandInteractionDataOption{Name: key, Type: discordgo.ApplicationCommandOptionString, Value: value}
	}
	call := func(opts ...*discordgo.ApplicationCommandInteractionDataOption) *discordgo.InteractionCreate {
		return racingCommand("84510077", "race", "fra-report", opts...)
	}
	admin := option("scope", "admin")
	denied := call(admin)
	handle(denied, false, false)
	for _, fields := range [][]*discordgo.ApplicationCommandInteractionDataOption{
		{option("period", "unknown")}, {option("category", "owner")}, {option("scope", "")}, {option("page", "2")},
		{admin, option("scope", "public")}, {nil}, {{Name: "period", Type: discordgo.ApplicationCommandOptionInteger, Value: float64(2)}},
	} {
		handle(call(fields...), false, false)
	}
	for _, change := range []func(*discordgo.InteractionCreate){
		func(i *discordgo.InteractionCreate) { i.GuildID = "999" },
		func(i *discordgo.InteractionCreate) { i.Member = nil },
		func(i *discordgo.InteractionCreate) { i.Member.GuildID = "456" },
		func(i *discordgo.InteractionCreate) { i.Member.Permissions = -1 },
		func(i *discordgo.InteractionCreate) { i.Member.User.Bot = true },
		func(i *discordgo.InteractionCreate) { i.Member.User.System = true },
	} {
		i := call()
		change(i)
		handle(i, false, false)
	}
	ordinary := call()
	ordinary.Member.Permissions = discordgo.PermissionAdministrator
	c := handle(ordinary, true, false)
	if reader.calls[0] != (usecase.FRARequest{GuildID: "100", Period: "all", Category: "all"}) ||
		!strings.Contains(c.text, "非開示") || !strings.Contains(c.text, "購入者5人以上") || strings.Contains(c.text, "900") ||
		len(c.buttons[2].(discordgo.ActionsRow).Components) != 1 {
		t.Fatal(c.text)
	}
	denied.Member.Permissions = discordgo.PermissionAdministrator
	c = handle(denied, true, false)
	for _, s := range []string{"FRA", "2027-01-12 12:34:56 JST", "売上 60", "純収支 -60", "200.00%", "-100.00%", "参考：返還 900"} {
		if !strings.Contains(c.text, s) {
			t.Fatal(s, c.text)
		}
	}
	button := func(label string) string {
		t.Helper()
		for _, item := range c.buttons[2].(discordgo.ActionsRow).Components {
			if b := item.(discordgo.Button); b.Label == label {
				return b.CustomID
			}
		}
		t.Fatal("no such button", label)
		return ""
	}
	click := func(key string, values ...string) *discordgo.InteractionCreate {
		i := racingClick("84510077", "905", key)
		i.Member.Permissions = discordgo.PermissionAdministrator
		i.Message = &discordgo.Message{Flags: discordgo.MessageFlagsEphemeral, GuildID: "100", ChannelID: "200", Timestamp: clock,
			Author: &discordgo.User{Bot: true}, InteractionMetadata: &discordgo.MessageInteractionMetadata{Type: discordgo.InteractionApplicationCommand, User: &discordgo.User{ID: "84510077"}}}
		d := discordgo.MessageComponentInteractionData{ComponentType: discordgo.ButtonComponent, CustomID: key}
		if len(values) > 0 {
			d.ComponentType = discordgo.SelectMenuComponent
			d.Values = values
		}
		i.Data = d
		return i
	}
	weekly := button("週間推移")
	for _, change := range []func(*discordgo.InteractionCreate){
		func(i *discordgo.InteractionCreate) { i.Member.User.ID = "301" },
		func(i *discordgo.InteractionCreate) { i.Member.Permissions = 0 },
		func(i *discordgo.InteractionCreate) { i.ChannelID = "456" },
		func(i *discordgo.InteractionCreate) { i.Message.Flags = 0 },
		func(i *discordgo.InteractionCreate) { i.Message.InteractionMetadata = nil },
		func(i *discordgo.InteractionCreate) { i.Message.Timestamp = clock.Add(-2 * time.Minute) },
	} {
		i := click(weekly)
		change(i)
		handle(i, false, false)
	}
	handle(click(fraPrefix+"public:all:all:markets:1:open"), false, false)
	handle(click(fraPrefix+"admin:all:all:weeks:0:open"), false, false)
	c = handle(click(weekly), true, true)
	c = handle(click(button("次へ")), true, true)
	if !strings.Contains(c.text, "2/3") || len(c.buttons[2].(discordgo.ActionsRow).Components) != 5 {
		t.Fatal(c.text)
	}
	c = handle(click(button("次へ")), true, true)
	if !strings.Contains(c.text, "3/3") || strings.Count(c.text, "成立 5枚") != 1 {
		t.Fatal(c.text)
	}
	period := c.buttons[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	handle(click(period.CustomID, "week-1"), false, false)
	handle(click(period.CustomID, "all", "year"), false, false)
	c = handle(click(period.CustomID, "last-4-weeks"), true, true)
	category := c.buttons[1].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	c = handle(click(category.CustomID, "betting"), true, true)
	if got := reader.calls[len(reader.calls)-1]; !got.Admin || got.Period != "last-4-weeks" || got.Category != "betting" || !strings.Contains(c.text, "1/3") {
		t.Fatal(got, c.text)
	}
	reader.readErr = context.DeadlineExceeded
	if bad := handle(denied, true, false); !strings.Contains(bad.text, "期間を短く") || len(bad.buttons) > 0 {
		t.Fatal(bad.text)
	}
	reader.readErr = errors.New("sensitive query detail")
	if bad := handle(denied, true, false); strings.Contains(bad.text, "sensitive") || len(bad.buttons) > 0 {
		t.Fatal(bad.text)
	}
}

func TestFRADiscordLimits(t *testing.T) {
	large := new(big.Int).Exp(big.NewInt(10), big.NewInt(40), nil)
	a := &usecase.FRAAmounts{Tickets: math.MaxInt64, Sales: *big.NewInt(10), Payout: *large, Refunds: large}
	r := usecase.FRAReport{AsOf: time.Now()}
	for _, kind := range []string{"win", "place", "quinella", "exacta", "trifecta", "wide", "trio", "win5"} {
		r.Markets = append(r.Markets, usecase.FRARow{Key: kind, Amounts: a})
	}
	var all string
	for page := 1; page <= 2; page++ {
		body, rows, err := (fraView{"admin", "last-4-weeks", "betting", "markets", page}).render(r)
		if err != nil || len(racingInteractionEmbeds(body)) != 1 || len(rows) > 5 {
			t.Fatal(err, body)
		}
		all += body
		for _, row := range rows {
			items := row.(discordgo.ActionsRow).Components
			if len(items) > 5 {
				t.Fatal(items)
			}
			for _, item := range items {
				var key string
				switch c := item.(type) {
				case discordgo.Button:
					key = c.CustomID
				case discordgo.SelectMenu:
					key = c.CustomID
				}
				if len(key) > 100 || !strings.HasPrefix(key, fraPrefix) {
					t.Fatal(key)
				}
			}
		}
	}
	for _, label := range []string{"単勝", "複勝", "馬連", "馬単", "三連単", "ワイド", "三連複", "WIN5"} {
		if !strings.Contains(all, "**"+label+"**") {
			t.Fatal(label)
		}
	}
}
