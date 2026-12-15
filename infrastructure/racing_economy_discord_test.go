package infrastructure

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

// SDKのHTTP境界だけを差し替える。非公開の元応答と公開の後続投稿は別々に検査する。
type economyDiscord struct {
	deferred        bool
	private, public string
}

func (d *economyDiscord) RoundTrip(req *http.Request) (*http.Response, error) {
	path := req.URL.Path
	response := "{}"
	switch {
	case req.Method == "POST" && strings.HasSuffix(path, "/fixture/callback"):
		var ack discordgo.InteractionResponse
		if err := json.NewDecoder(req.Body).Decode(&ack); err != nil || d.deferred || ack.Type != discordgo.InteractionResponseDeferredChannelMessageWithSource ||
			ack.Data == nil || ack.Data.Flags != discordgo.MessageFlagsEphemeral {
			return nil, fmt.Errorf("unexpected defer: %+v", ack)
		}
		d.deferred = true
	case req.Method == "GET" && strings.Contains(path, "/guilds/901/members/"):
		_, id, _ := strings.Cut(path, "/guilds/901/members/")
		name := map[string]string{"101": "甲", "102": "乙", "103": "丙", "104": "丁", "105": "戊"}[id]
		if name == "" {
			return nil, fmt.Errorf("unexpected member %q", id)
		}
		response = fmt.Sprintf(`{"user":{"id":%q},"nick":%q}`, id, name)
	case req.Method == "PATCH" && strings.HasSuffix(path, "/webhooks/44/fixture/messages/@original"),
		req.Method == "POST" && strings.HasSuffix(path, "/webhooks/44/fixture"):
		var p struct {
			Embeds     []discordgo.MessageEmbed
			Mentions   *discordgo.MessageAllowedMentions `json:"allowed_mentions"`
			Components []json.RawMessage
			Flags      discordgo.MessageFlags
			Content    string
		}
		if err := json.NewDecoder(req.Body).Decode(&p); err != nil || !d.deferred || len(p.Embeds) != 1 || p.Content != "" ||
			p.Mentions == nil || p.Mentions.Parse == nil || len(p.Mentions.Parse)+len(p.Mentions.Users)+len(p.Mentions.Roles) != 0 {
			return nil, fmt.Errorf("unexpected webhook: %+v", p)
		}
		if req.Method == "PATCH" {
			d.private = p.Embeds[0].Description
			response = `{"id":"91","channel_id":"903","flags":64}`
		} else {
			if d.private == "" || d.public != "" || len(p.Components) != 0 || p.Flags != 0 {
				return nil, fmt.Errorf("unexpected follow-up: %+v", p)
			}
			d.public = p.Embeds[0].Description
			response = `{"id":"92","channel_id":"903","flags":0}`
		}
	default:
		return nil, fmt.Errorf("unexpected Discord request: %s %s", req.Method, path)
	}
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(response)), Request: req}, nil
}

func checkEconomyDiscord(t *testing.T, x *win5Test, users []economyAccount, total *usecase.FRAAmounts, fifth bool) {
	t.Helper()
	bot := interfaces.NewRacingDiscord(x.read, x.f, "901")
	bot.SetModeReader(x.repo.RacingMode)
	bot.SetPromptDB(x.db)
	command := func(sub, value string, admin, public bool) string {
		t.Helper()
		root, key := "fgb", "scope"
		opt := &discordgo.ApplicationCommandInteractionDataOption{Name: sub, Type: discordgo.ApplicationCommandOptionSubCommand}
		add := func(k, v string) {
			opt.Options = append(opt.Options, &discordgo.ApplicationCommandInteractionDataOption{Name: k, Type: discordgo.ApplicationCommandOptionString, Value: v})
		}
		if sub == "fra-report" {
			root = "race"
			add("period", "last-week")
		}
		if sub == "ranking" {
			key = "action"
		}
		if value != "" {
			add(key, value)
		}
		member := &discordgo.Member{GuildID: "901", User: &discordgo.User{ID: "102"}}
		if admin {
			member.Permissions = discordgo.PermissionAdministrator
		}
		i := &discordgo.Interaction{ID: x.token(), AppID: "44", Token: "fixture", GuildID: "901", ChannelID: "903", Member: member,
			Type: discordgo.InteractionApplicationCommand, Data: discordgo.ApplicationCommandInteractionData{Name: root, Options: []*discordgo.ApplicationCommandInteractionDataOption{opt}}}
		session, err := discordgo.New("Bot fixture")
		mustFinance(t, err)
		d := new(economyDiscord)
		session.Client = &http.Client{Transport: d}
		ok, err := bot.Handle(x.ctx, interfaces.RacingDiscordSession{Session: session, ApplicationID: "44"}, &discordgo.InteractionCreate{Interaction: i})
		mustFinance(t, err)
		if !ok || d.private == "" || (d.public != "") != public {
			t.Fatalf("%s/%s: %+v", sub, value, d)
		}
		if public {
			return d.public
		}
		return d.private
	}
	state := fraChecksums(t, x.db)
	financial := fmt.Sprintf("売上 %s・払戻 %s・純収支 %+d F$", &total.Sales, &total.Payout, total.Net())
	denied := command("fra-report", "admin", false, false)
	admin := command("fra-report", "admin", true, false)
	general := command("fra-report", "public", false, false)
	if !strings.Contains(denied, "Administrator") || strings.Contains(denied, "売上") ||
		!strings.Contains(admin, financial) || !strings.Contains(admin, "参考：返還 70 F$") ||
		strings.Contains(general, "参考：返還") || strings.Contains(general, financial) != fifth ||
		strings.Contains(general, "馬券集計は非開示") == fifth {
		t.Fatal(denied, admin, general)
	}
	if !maps.Equal(state, fraChecksums(t, x.db)) {
		t.Fatal("FRA query created a prompt or changed stored state")
	}
	group := command("report", "public", false, false)
	self := command("report", "self", false, false)
	history := command("history", "", false, false)
	if strings.Contains(group, "総額 2000 F$") != fifth || strings.Contains(group, "賭金") != fifth ||
		(!fifth && (strings.Contains(group, "F$") || strings.Contains(general, "F$"))) ||
		!strings.Contains(self, fmt.Sprintf("馬券純利益 %+d F$｜第1段階・500 F$", users[1].paid-users[1].stake)) ||
		!strings.Contains(history, "週間報奨金（"+x.week+"週・第1段階）｜利用可能 +500") {
		t.Fatal(group, self, history)
	}
	for _, msg := range []string{group, admin, general} {
		if strings.Contains(msg, "本人の金銭変動") || strings.Contains(msg, "債務") || strings.Contains(msg, "馬券純利益") || strings.Contains(msg, "@") {
			t.Fatal("private details escaped", msg)
		}
	}
	// 4人週でもランキングの公開判断は別。告知設定なしでは投稿できず、設定後も本文だけ。
	if msg := command("ranking", "net", false, false); !strings.Contains(msg, "公開できません") {
		t.Fatal(msg)
	}
	bot.SetFGBRanking("901", time.Unix(1, 0), x.repo.RacingSettings)
	net := command("ranking", "net", false, true)
	roi := command("ranking", "roi", false, true)
	wantNet := fmt.Sprintf("1位　甲｜%d F$\n2位　乙｜%d F$\n3位　戊｜%d F$\n4位　丙｜%d F$",
		users[0].netWorth(), users[1].netWorth(), users[4].netWorth(), users[2].netWorth())
	wantROI := fmt.Sprintf("1位　甲｜%.2f%%（5枚）", 100*(float64(users[0].paid)/float64(users[0].stake)))
	if _, rows, _ := strings.Cut(net, "\n"); rows != wantNet {
		t.Fatal(net)
	}
	if _, rows, _ := strings.Cut(roi, "\n"); rows != wantROI {
		t.Fatal(roi)
	}
	// 本人履歴・順位のページ操作用トークン以外は変化しない。
	after := fraChecksums(t, x.db)
	for table, sum := range state {
		if !strings.HasSuffix(table, ".racing_discord_prompts") && after[table] != sum {
			t.Fatal("unexpected change", table)
		}
	}
}
