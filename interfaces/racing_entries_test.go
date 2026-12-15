package interfaces

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

// 公開ボタンから返信のコンポーネントを辿る。現在の Next は別週・別競走。
type entryUI struct {
	t      *testing.T
	reader *paperReader
	client standardEditorFakeClient
	s      *RacingDiscord
	now    time.Time
	seq    int
}

func newEntryUI(t *testing.T, n int) *entryUI {
	r := &paperReader{&trainerUIReader{racingFakeReader: &racingFakeReader{card: racingRaceCard()}, batch: paperFixture(n)}}
	u := &entryUI{t: t, reader: r, s: NewRacingDiscord(r, nil, "100"), now: r.batch.AsOf.AddDate(0, 0, 28)}
	u.s.now = func() time.Time { return u.now }
	return u
}

func (u *entryUI) click(label string, values ...string) *discordgo.InteractionCreate {
	u.t.Helper()
	u.seq++
	rows := u.client.buttons
	flags := discordgo.MessageFlagsEphemeral
	if strings.HasPrefix(label, "投稿:") {
		rows = racingCardButtons(u.reader.batch.RaceID)
		label = strings.TrimPrefix(label, "投稿:")
		flags = 0
	}
	data := discordgo.MessageComponentInteractionData{Values: values}
	for _, row := range rows {
		for _, c := range row.(discordgo.ActionsRow).Components {
			switch v := c.(type) {
			case discordgo.Button:
				if v.Label == label {
					data.CustomID, data.ComponentType = v.CustomID, discordgo.ButtonComponent
				}
			case discordgo.SelectMenu:
				if v.Placeholder == label {
					data.CustomID, data.ComponentType = v.CustomID, discordgo.SelectMenuComponent
				}
			}
		}
	}
	if data.CustomID == "" {
		u.t.Fatalf("missing %q: %s", label, u.client.text)
	}
	i := racingClick("300", fmt.Sprint(900+u.seq), data.CustomID)
	i.AppID, i.Data = "401", data
	i.Message = &discordgo.Message{ChannelID: i.ChannelID, GuildID: i.GuildID, Flags: flags,
		Components: rows, Author: &discordgo.User{ID: i.AppID, Bot: true}}
	return i
}

func (u *entryUI) handle(i *discordgo.InteractionCreate, want ...string) {
	u.t.Helper()
	before := len(u.reader.requests)
	u.client.private = false
	if ok, err := u.s.Handle(u.t.Context(), &u.client, i); !ok || err != nil || !u.client.private || u.client.updates != 0 {
		u.t.Fatalf("not a private reply: %t %v", ok, err)
	}
	checkPaperLimits(u.t, u.client.text, u.client.buttons)
	reads := u.reader.requests[before:]
	if len(reads) > 1 || len(reads) == 1 && reads[0] != u.reader.batch.RaceID || len(u.client.buttons) > 0 && len(reads) != 1 {
		u.t.Fatalf("expected one original race snapshot: %v", reads)
	}
	for _, part := range want {
		if !strings.Contains(u.client.text, part) {
			u.t.Fatalf("missing %q: %s", part, u.client.text)
		}
	}
	for _, part := range []string{"Traits", "Ability", "Condition", "Probability", "Seed", "F$", "購入済み", u.reader.card.ID} {
		if strings.Contains(u.client.text, part) {
			u.t.Fatalf("private or wrong race data: %q", part)
		}
	}
}

func (u *entryUI) menu(label string, count int) []discordgo.SelectMenuOption {
	u.t.Helper()
	for _, row := range u.client.buttons {
		m, ok := row.(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
		if ok && m.Placeholder == label && len(m.Options) == count {
			return m.Options
		}
	}
	u.t.Fatalf("missing %q with %d choices", label, count)
	return nil
}

func TestRacingEntryChoicesAndSharedProfiles(t *testing.T) {
	for n := 4; n <= 8; n++ {
		u := newEntryUI(t, n)
		b := &u.reader.batch
		if n == 8 {
			b.Horses[1].TrainerID = 12
			tr := b.Trainers[0]
			tr.ID = 12
			b.Trainers = append(b.Trainers, tr)
			b.Horses[7].Name, b.Trainers[6].Name = strings.Repeat("🏇", 64), strings.Repeat("🏇", 64)
		}
		trainers := b.Trainers
		b.Trainers = append(b.Trainers, b.Trainers[0], usecase.RacingTrainerProfile{ID: 99, Name: "非担当"})
		for k, h := range b.Horses {
			u.handle(u.click("投稿:馬詳細"), b.RaceID, "発売時点")
			option := u.menu("出走馬を選択", n)[k]
			if !strings.HasPrefix(option.Label, fmt.Sprintf("%d番　", k+1)) || option.Value != fmt.Sprintf("%s:%d", b.RaceID, h.ID) {
				t.Fatal(option)
			}
			shared, err := racingHorseText(b.RacingAsOf, h, horseSummary, horseAll)
			u.handle(u.click("出走馬を選択", option.Value), b.RaceID)
			if err != nil || shared != u.client.text {
				t.Fatal("not the shared horse profile")
			}
		}
		for k, tr := range trainers {
			u.handle(u.click("投稿:調教師詳細"), b.RaceID, "発売時点")
			option := u.menu("調教師を選択", len(trainers))[k]
			if !strings.HasPrefix(option.Label, fmt.Sprintf("ID %d　", tr.ID)) ||
				option.Description != tr.Type.Label()+"｜担当 "+paperNumbers(b.Assigned(tr.ID)) {
				t.Fatal(option)
			}
			shared, _, err := racingTrainerText(*b, tr, racingPrompt{action: trainerSummary, alias: horseAll})
			u.handle(u.click("調教師を選択", option.Value), b.RaceID)
			if err != nil || shared != u.client.text {
				t.Fatal("not the shared trainer profile")
			}
		}
	}
}

func TestRacingEntryRoundTrip(t *testing.T) {
	u := newEntryUI(t, 8)
	race := u.reader.batch.RaceID
	u.handle(u.click("投稿:馬詳細"), "出走馬を選択", race)
	u.handle(u.click("出走馬を選択", race+":21"), "馬ID 21")
	u.handle(u.click("距離・馬場"), "★マイル")
	u.handle(u.click("直近4週に切替"), "**直近4週**")
	u.handle(u.click("担当調教師"), "調教師ID 11", "今回担当 1番・2番", "**直近4週**")
	assigned := u.menu("今回の担当馬を選択", 2)
	if assigned[0].Value != race+":21" || assigned[1].Value != race+":22" {
		t.Fatal(assigned)
	}
	u.handle(u.click("担当馬別"), "今回の担当馬 2頭")
	u.handle(u.click("今回の担当馬を選択", assigned[1].Value), "馬ID 22", "**直近4週**")
	u.handle(u.click("担当調教師"), "調教師ID 11")
	u.handle(u.click("選択一覧に戻る"), "出走馬を選択", "直近4週")
	u.handle(u.click("出走馬を選択", race+":28"), "馬ID 28")
	u.handle(u.click("競馬新聞"), "今回条件・勝率", "**直近4週**")
	u.handle(u.click("連対率"), "今回条件・連対率")
	u.handle(u.click("馬詳細を開く", race+":21"), "馬ID 21")
	u.handle(u.click("担当調教師"), "調教師ID 11")
	u.handle(u.click("競馬新聞に戻る"), "今回条件・連対率", "**直近4週**")

	u.handle(u.click("投稿:調教師詳細"), "調教師を選択", race)
	u.handle(u.click("調教師を選択", race+":13"), "調教師ID 13", "個性型")
	u.handle(u.click("今回の担当馬を選択", race+":23"), "馬ID 23")
	u.handle(u.click("選択一覧に戻る"), "調教師を選択")
	u.handle(u.click("馬詳細"), "出走馬を選択")
	u.handle(u.click("調教師詳細"), "調教師を選択")
	u.handle(u.click("調教師を選択", race+":11"), "調教師ID 11", "標準型")
	// 過去の担当馬が複数ページあっても、今回の選択肢には混ぜない。
	history := map[int]usecase.RacingTrainerHorseRecord{}
	for k := range 50 {
		history[k+100] = usecase.RacingTrainerHorseRecord{Name: strings.Repeat("🏇", 64)}
	}
	u.reader.batch.Trainers[0].Total.ByHorse = history
	u.handle(u.click("担当馬別"), "1 / ")
	u.handle(u.click("次のページ"), "2 / ")
	if len(u.client.buttons) != 5 {
		t.Fatal("expected two tab rows, pagination, assigned menu and navigation")
	}
	u.menu("今回の担当馬を選択", 2)
	u.handle(u.click("今回の担当馬を選択", race+":22"), "馬ID 22")
	u.handle(u.click("担当調教師"), "調教師ID 11", "ゲート")
}

func TestRacingEntryAuthorizationAndAsOf(t *testing.T) {
	u := newEntryUI(t, 6)
	b := &u.reader.batch
	race := b.RaceID
	for _, alter := range []func(*discordgo.InteractionCreate){
		func(i *discordgo.InteractionCreate) { i.Message = nil },
		func(i *discordgo.InteractionCreate) { i.Message.Author.ID = "420" },
		func(i *discordgo.InteractionCreate) { i.Message.ChannelID = "201" },
		func(i *discordgo.InteractionCreate) { i.Message.GuildID = "101" },
		func(i *discordgo.InteractionCreate) { i.Member.User.Bot = true },
		func(i *discordgo.InteractionCreate) {
			i.Data = discordgo.MessageComponentInteractionData{CustomID: racingPublicPrefix + "horse:2026-12-07/02", ComponentType: discordgo.ButtonComponent}
		},
	} {
		i := u.click("投稿:馬詳細")
		alter(i)
		u.handle(i)
		if len(u.reader.requests) != 0 || len(u.client.buttons) != 0 {
			t.Fatal("unverified public source accepted")
		}
	}
	u.handle(u.click("投稿:馬詳細"), race)
	entry := u.click("出走馬を選択", race+":21")
	entry.Member.User.ID = "301"
	u.handle(entry, "本人")
	entry.Member.User.ID, entry.ChannelID, entry.ID = "300", "201", "1100"
	u.handle(entry, "本人")
	entry.ChannelID, entry.GuildID, entry.ID = "200", "101", "1101"
	u.handle(entry, "サーバー")
	if len(u.reader.requests) != 1 {
		t.Fatal("unauthorized read")
	}
	entry.GuildID, entry.ID = "100", "1102"
	u.handle(entry, "馬ID 21")
	entry.ID = "1103"
	u.handle(entry, "操作済み")
	for _, values := range [][]string{{"2026-12-07/02:21"}, {race + ":021"}, {race + ":99"}, {race + ":21", race + ":22"}, nil} {
		u.handle(u.click("投稿:馬詳細"), race)
		u.handle(u.click("出走馬を選択", values...), "元の投稿")
	}
	u.handle(u.click("投稿:調教師詳細"), race)
	u.handle(u.click("調教師を選択", race+":99"), "元の投稿")
	u.handle(u.click("投稿:調教師詳細"), race)
	u.handle(u.click("調教師を選択", race+":11"), "調教師ID 11")
	u.handle(u.click("今回の担当馬を選択", race+":23"), "元の投稿")
	u.handle(u.click("投稿:馬詳細"), race)
	u.handle(u.click("出走馬を選択", race+":21"), "馬ID 21")
	b.Horses[0].TrainerID = 13
	u.handle(u.click("担当調教師"), "元の投稿")
	u.handle(u.click("投稿:馬詳細"), race)
	u.now = u.now.Add(2 * time.Minute)
	u.handle(u.click("出走馬を選択", race+":21"), "期限切れ")
	b.Provisional = true
	u.handle(u.click("投稿:馬詳細"), "未発売・暫定")
	u.handle(u.click("出走馬を選択", race+":22"), "未発売・暫定")
	if strings.Contains(u.client.text, "4.8倍") {
		t.Fatal("unopened price")
	}
	b.Provisional = false
	u.handle(u.click("担当調教師"), race, "発売時点")
	u.reader.readErr = usecase.ErrRacingCancelled
	u.handle(u.click("今回の担当馬を選択", race+":22"), "中止")
	u.reader.readErr = usecase.ErrRacingOpeningUnknown
	u.handle(u.click("投稿:調教師詳細"), "発売時刻を確認できない")
}

func TestRacingEntryPrivateSourceAndMissingTrainer(t *testing.T) {
	u := newEntryUI(t, 4)
	b := &u.reader.batch
	for _, alter := range []func(*discordgo.InteractionCreate){
		func(i *discordgo.InteractionCreate) { i.Message = nil },
		func(i *discordgo.InteractionCreate) { i.Message.Flags = 0 },
		func(i *discordgo.InteractionCreate) { i.Message.ChannelID = "210" },
		func(i *discordgo.InteractionCreate) {
			d := i.Data.(discordgo.MessageComponentInteractionData)
			d.ComponentType = discordgo.ButtonComponent
			i.Data = d
		},
	} {
		u.handle(u.click("投稿:馬詳細"), "出走馬を選択")
		i := u.click("出走馬を選択", b.RaceID+":21")
		alter(i)
		before := len(u.reader.requests)
		u.handle(i, "元の投稿")
		if len(u.reader.requests) != before {
			t.Fatal("unexpected lookup")
		}
	}
	for k := range b.Horses {
		b.Horses[k].TrainerID = 0
	}
	b.Trainers = nil
	u.handle(u.click("投稿:調教師詳細"), b.RaceID, "記録されていません")
	u.handle(u.click("馬詳細"), "出走馬を選択")
	u.handle(u.click("出走馬を選択", b.RaceID+":21"), "馬ID 21")
	for _, row := range u.client.buttons {
		for _, button := range row.(discordgo.ActionsRow).Components {
			if button.(discordgo.Button).Label == "担当調教師" {
				t.Fatal("unknown trainer replaced by current master")
			}
		}
	}
}

func TestRacingEntryNoticeRetry(t *testing.T) {
	card := racingRaceCard()
	for _, kind := range []string{"open", "reminder"} {
		for _, existing := range []string{"", "345"} {
			store := &deliveryReminderStore{deliveryFakeStore: deliveryFakeStore{failCheckpoint: -1}, allowed: true}
			client := &courseDeliveryClient{}
			w := RacingDeliveryWorker{Store: store, Reader: &deliveryFakeReader{card: card}, Client: client, Channel: "123", Guild: "999", Messages: true}
			job := usecase.RacingDeliveryJob{Kind: kind, Subject: card.ID, Destination: "123", MessageID: existing}
			limited := &discordgo.RateLimitError{RateLimit: &discordgo.RateLimit{TooManyRequests: &discordgo.TooManyRequests{RetryAfter: time.Second}}}
			client.err = narrationAPIError(limited, existing == "")
			if err := w.deliver(t.Context(), job); deliveryFailure(err, 1) != "rate_limit" {
				t.Fatal(err)
			}
			first := client.components
			if len(first) != 2 || !reflect.DeepEqual(first, RacingPublicButtons(card.ID)) {
				t.Fatal("lost notice controls")
			}
			for _, r := range first {
				width := 0
				for _, comp := range r.(discordgo.ActionsRow).Components {
					btn := comp.(discordgo.Button)
					width += len(utf16.Encode([]rune(btn.Label)))
					if len(btn.CustomID) > 100 || btn.Disabled || btn.Label == "出走表" {
						t.Fatal(btn)
					}
				}
				if width > 18 {
					t.Fatal("long mobile button row")
				}
			}
			client.err = nil
			if err := w.deliver(t.Context(), job); err != nil || !reflect.DeepEqual(first, client.components) {
				t.Fatal("retry lost original buttons", err)
			}
			// 503 は別の配信試行として開始し、送信結果不明と編集の再試行を区別する。
			store = &deliveryReminderStore{deliveryFakeStore: deliveryFakeStore{failCheckpoint: -1}, allowed: true}
			client = &courseDeliveryClient{}
			w.Store, w.Client = store, client
			server := &discordgo.RESTError{Response: &http.Response{StatusCode: 503}}
			client.err = narrationAPIError(server, existing == "")
			err := w.deliver(t.Context(), job)
			if existing == "" {
				if deliveryFailure(err, 1) != "uncertain" || !store.job.SendUncertain {
					t.Fatal("server failure treated as safe to resend")
				}
				sends := client.sends
				if err = w.deliver(t.Context(), store.job); !errors.Is(err, ErrRacingNarrationUncertain) || client.sends != sends {
					t.Fatal("blind resend")
				}
			} else {
				if deliveryFailure(err, 1) != "server_error" {
					t.Fatal(err)
				}
				client.err = nil
				if err = w.deliver(t.Context(), job); err != nil || !reflect.DeepEqual(first, client.components) {
					t.Fatal("edit lost original buttons")
				}
			}
		}
	}
}
