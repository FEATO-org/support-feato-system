package interfaces

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type paperReader struct{ *trainerUIReader }

func (r *paperReader) HorseProfiles(ctx context.Context, race string) (usecase.RacingHorseProfiles, error) {
	b, err := r.TrainerProfiles(ctx, race)
	return b.RacingHorseProfiles, err
}

func paperFixture(n int) usecase.RacingTrainerProfiles {
	at := time.Date(2026, 12, 7, 11, 30, 0, 0, usecase.RacingJST())
	course := courseFixture().courses[0]
	course.Straight = 525 // 当時の保存値。現在の550mにしない。
	var b usecase.RacingTrainerProfiles
	b.RacingAsOf = usecase.RacingAsOf{RaceID: "2026-12-07/01", RaceName: "試験記念", Grade: "G2", AsOf: at, Scheduled: at.Add(time.Hour),
		Course: course, FourWeeks: usecase.RacingPeriod{From: at.AddDate(0, 0, -21)}, MissingConfirmation: 2}
	r := usecase.RacingRecord{Starts: 6, Wins: 1, Seconds: 2, Thirds: 2, Others: 1, Generated: 2, PlaceStarts: 2, PlaceHits: 1}
	small := usecase.RacingRecord{Starts: 2, Wins: 0, Seconds: 1, Thirds: 1}
	stats := usecase.RacingPerformance{RacingRecord: r,
		ByDistance: map[int]usecase.RacingRecord{1: r}, ByDirection: map[string]usecase.RacingRecord{"left": small},
		ByGoing: map[string]usecase.RacingRecord{"good": r}, ByWeather: map[string]usecase.RacingRecord{"": r},
		ByRest: map[racing.RestInterval]usecase.RacingRecord{racing.RestShort: small, racing.RestStandard: r},
		Styles: usecase.RacingObservedStyles{Counts: [4]int{1, 1, 1, 1}, Observed: 4}}
	recent := usecase.RacingPerformance{RacingRecord: small, ByDistance: map[int]usecase.RacingRecord{1: small}}
	tr := usecase.RacingTrainerPeriods{Total: usecase.RacingTrainerPerformance{RacingPerformance: stats,
		Gate: usecase.RacingGateRecord{Observed: 4, Generated: 1, Delayed: 1}}, FourWeeks: usecase.RacingTrainerPerformance{RacingPerformance: recent}}
	b.AllStables.Total.RacingRecord = usecase.RacingRecord{Starts: 37, Wins: 9}
	for i := 1; i <= n; i++ {
		terms := usecase.RacingTerms{Number: i, CourseID: course.ID, Course: course.Name, Distance: 1600, Direction: "left", Going: "soft",
			RaceDivision: 1, Rest: racing.RestStandard, Interval: 72 * time.Hour, Evaluation: "B", OddsTenths: 48, OddsRank: 2, Comment: "順調な仕上がり"}
		trainer := i + 10
		if i == 1 {
			terms.Rest, terms.Interval = racing.RestShort, 23*time.Hour
		}
		if i == 2 {
			trainer = 11
		} else {
			t := usecase.RacingTrainerProfile{ID: trainer, Name: "同名", Type: "individual", RacingTrainerPeriods: tr}
			if i == 1 {
				t.Type = "standard"
			}
			b.Trainers = append(b.Trainers, t)
		}
		h := usecase.RacingProfile{ID: i + 20, Name: fmt.Sprintf("テストウマ%d", i), Trainer: "同名", TrainerID: trainer,
			Target: &terms, Total: stats, FourWeeks: recent}
		if i == n {
			h.Total, h.FourWeeks = usecase.RacingPerformance{}, usecase.RacingPerformance{}
		} else {
			for j := range 5 {
				h.Recent = append(h.Recent, usecase.RacingStart{Rank: 1 + j, Field: 8, Start: at.AddDate(0, 0, -1-12*j), Generated: j > 2})
			}
		}
		b.Horses = append(b.Horses, h)
	}
	return b
}

func checkPaperLimits(t *testing.T, body string, rows []discordgo.MessageComponent) {
	t.Helper()
	length := func(s string) int { return len(utf16.Encode([]rune(s))) }
	var joined strings.Builder
	for _, embed := range racingInteractionEmbeds(body) {
		if length(embed.Description) > 4096 {
			t.Fatal("embed overflow")
		}
		joined.WriteString(embed.Description)
	}
	if joined.String() != body || length(body) > 5900 || len(rows) > 5 {
		t.Fatal("truncated text or too many rows")
	}
	for _, row := range rows {
		components := row.(discordgo.ActionsRow).Components
		if len(components) == 0 || len(components) > 5 {
			t.Fatal("invalid row")
		}
		for _, component := range components {
			var id string
			switch c := component.(type) {
			case discordgo.Button:
				if length(c.Label) > 80 {
					t.Fatal("long button")
				}
				id = c.CustomID
			case discordgo.SelectMenu:
				if len(components) != 1 || len(c.Options) < 1 || len(c.Options) > 25 || c.MaxValues != 1 {
					t.Fatal("invalid menu")
				}
				for _, entry := range c.Options {
					if length(entry.Label) > 100 || length(entry.Description) > 100 || length(entry.Value) > 100 ||
						strings.ContainsRune(entry.Label, '�') || strings.ContainsRune(entry.Description, '�') {
						t.Fatal("invalid UTF-16 option")
					}
				}
				id = c.CustomID
			default:
				t.Fatal("unexpected control")
			}
			if !strings.HasPrefix(id, racingPromptPrefix) || length(id) > 100 {
				t.Fatalf("invalid private token %q", id)
			}
		}
	}
}

func TestPaperAllSectionsAndSizes(t *testing.T) {
	for n := 4; n <= 8; n++ {
		b := paperFixture(n)
		if n == 8 {
			// 最大8人の厩舎・補助文字・長い名称でも最後の馬を切り捨てない。
			b.Horses[1].TrainerID = 12
			tr := b.Trainers[0]
			tr.ID = 12
			b.Trainers = append(b.Trainers, tr)
			for i := range b.Horses {
				b.Horses[i].Name, b.Trainers[i].Name = strings.Repeat("🏇", 64), strings.Repeat("🏇", 64)
				b.Horses[i].Target.Comment = strings.Repeat("🏇", 64)
			}
		}
		r := &trainerUIReader{racingFakeReader: &racingFakeReader{}, batch: b}
		s := NewRacingDiscord(r, nil, "100")
		for _, section := range paperSections {
			p := racingPrompt{actor: racingActor{"100", "200", "300"}, alias: horseAll, race: b.RaceID, action: "paper:show",
				paper: &racingPaperView{Section: section, Metric: paperWin}}
			body, rows, err := s.handlePaperPrompt(t.Context(), p, "")
			if err != nil {
				t.Fatal(err)
			}
			checkPaperLimits(t, body, rows)
			if section != paperCourse && section != paperStable {
				last := -1
				for i := 1; i <= n; i++ {
					at := strings.Index(body, fmt.Sprintf("**%d番　", i))
					if at <= last {
						t.Fatalf("missing or unsorted %d: %s", i, body)
					}
					last = at
				}
			}
			if section == paperStable && strings.Count(body, "（ID ") != len(b.Trainers) {
				t.Fatalf("trainer lost: %s", body)
			}
			if !strings.Contains(body, "天候不明") {
				t.Fatalf("weather guessed: %s", body)
			}
		}
	}
}

func TestPaperDiscordFromCardToDetails(t *testing.T) {
	b := paperFixture(8)
	reader := &paperReader{&trainerUIReader{racingFakeReader: &racingFakeReader{card: racingRaceCard()}, batch: b}}
	now := b.AsOf.AddDate(0, 0, 28) // 次週以降で、Next は別競走。
	s := NewRacingDiscord(reader, nil, "100")
	s.now = func() time.Time { return now }
	client := new(racingFakeDiscord)
	var seq int
	click := func(id string, values ...string) *discordgo.InteractionCreate {
		seq++
		i := racingClick("300", fmt.Sprint(900+seq), id)
		if strings.HasPrefix(id, racingPromptPrefix) {
			i.Message = &discordgo.Message{Flags: discordgo.MessageFlagsEphemeral, ChannelID: i.ChannelID}
		}
		kind := discordgo.ButtonComponent
		if len(values) > 0 {
			kind = discordgo.SelectMenuComponent
		}
		i.Data = discordgo.MessageComponentInteractionData{CustomID: id, ComponentType: kind, Values: values}
		return i
	}
	public := func() *discordgo.InteractionCreate {
		m := &discordgo.Message{ChannelID: "200", GuildID: "100", Components: racingCardButtons(b.RaceID)}
		btn := m.Components[1].(discordgo.ActionsRow).Components[1].(discordgo.Button)
		if btn.Label != "競馬新聞" {
			t.Fatal("entry point missing")
		}
		i := click(btn.CustomID)
		raw, err := json.Marshal(map[string]any{"channel_id": m.ChannelID, "guild_id": m.GuildID, "components": m.Components})
		if err != nil || json.Unmarshal(raw, &i.Message) != nil {
			t.Fatal("message round-trip")
		}
		return i
	}
	control := func(label string) string {
		t.Helper()
		for _, row := range client.buttons {
			for _, c := range row.(discordgo.ActionsRow).Components {
				switch x := c.(type) {
				case discordgo.Button:
					if x.Label == label {
						return x.CustomID
					}
				case discordgo.SelectMenu:
					if x.Placeholder == label {
						return x.CustomID
					}
				}
			}
		}
		t.Fatalf("missing %q: %s", label, client.text)
		return ""
	}
	handle := func(i *discordgo.InteractionCreate, want ...string) {
		t.Helper()
		client.private = false
		before := len(reader.requests)
		if ok, err := s.Handle(t.Context(), client, i); !ok || err != nil || !client.private {
			t.Fatalf("private interaction: %v %v", ok, err)
		}
		checkPaperLimits(t, client.text, client.buttons)
		if len(reader.requests) > before+1 || len(client.buttons) > 0 && len(reader.requests) != before+1 {
			t.Fatal("expected a single batch")
		}
		for _, p := range want {
			if !strings.Contains(client.text, p) {
				t.Fatalf("missing %q: %s", p, client.text)
			}
		}
		for _, p := range []string{"Probability", "Ability", "Traits", "Seed", "Position", "Condition", "購入済み", "F$", "推奨買い目", "予想着順", reader.card.ID} {
			if strings.Contains(client.text, p) {
				t.Fatalf("unexpected data %q", p)
			}
		}
	}
	tamper := public()
	tamper.Data = discordgo.MessageComponentInteractionData{CustomID: racingPublicPrefix + "paper:2026-12-07/02", ComponentType: discordgo.ButtonComponent}
	handle(tamper, "元の投稿")
	other := public()
	other.GuildID = "999"
	handle(other, "サーバー")
	other = public()
	other.ChannelID = "777"
	handle(other, "元の投稿")
	if len(reader.requests) > 0 || validRacingPublicRace("2026-12-07/+1") {
		t.Fatal("unauthorized public entry")
	}
	handle(public(), b.RaceID, "今回条件・勝率", "発売時点", "確定時刻不明の旧競走を2件", "全条件一致の成績ではありません",
		"評価B・単勝 4.8倍", "マイル 16.67%（6走・通常4・生成2）", "左回り 0.00%（2走・参考）", "馬場重 N/A（0走）", "天候不明")
	horseMenu := client.buttons[2].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	trainerMenu := client.buttons[3].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if len(horseMenu.Options) != 8 || len(trainerMenu.Options) != 7 || trainerMenu.Options[0].Label == trainerMenu.Options[1].Label ||
		!strings.Contains(trainerMenu.Options[0].Description, "標準型｜担当 1番・2番") {
		t.Fatal("horse or trainer choices")
	}
	horse, trainer := horseMenu.Options[0].Value, trainerMenu.Options[0].Value
	token := control("連対率")
	other = click(token)
	other.Member.User.ID = "301"
	handle(other, "本人")
	other = click(token)
	other.ChannelID = "201"
	handle(other, "本人")
	other = click(token)
	other.GuildID = "999"
	handle(other, "サーバー")
	handle(click(token+"x"), "期限切れ")
	if len(reader.requests) != 1 {
		t.Fatal("unauthorized batch")
	}
	handle(click(token), "今回条件・連対率", "マイル 50.00%（6走")
	handle(click(control("3着内率")), "マイル 83.33%")
	handle(click(control("複勝率")), "マイル 50.00%（2走・参考）", "左回り N/A", "通常開催のみ")
	handle(click(control("直近4週へ")), "**直近4週**", "マイル N/A")
	handle(click(control("勝率")), "マイル 0.00%（2走・参考）")
	handle(click(control("紙面を選択"), "基本情報"), "順調な仕上がり", "前走から0日23時間", "近5走 1着/8頭・2着/8頭", "未出走")
	if strings.Contains(client.text, "3着/8頭") {
		t.Fatal("ignored period")
	}
	handle(click(control("通算へ")), "生成5着/8頭")
	handle(click(control("紙面を選択"), "戦績"), "1-2-2-1", "16.67% / 50.00% / 83.33% / 50.00%")
	handle(click(control("紙面を選択"), "展開"), "同率7・未観測1", "逃げ・先行・差し・追込（同率）", "未観測2走", "今回の脚質予測ではありません")
	handle(click(control("紙面を選択"), "コース"), "現在の一般ガイド", "525m", "コーナー 緩やか", "坂 直線に弱い坂", "対象競走", b.RaceID)
	handle(click(control("紙面を選択"), "調教師"), "1番・2番　同名（ID 11・標準型）", "同名（ID 13・個性型）", "全厩舎（延べ）",
		"24.32%（37走）", "出遅れ率 25.00%（1/4走・参考）", "1番 間隔2日未満", "2番 間隔2〜5日")
	handle(click(control("3着内率")), "調教師・3着内率", "マイル 83.33%")
	handle(click(control("調教師詳細を開く"), trainer), "調教師ID 11", "今回担当 1番・2番")
	handle(click(control("担当馬別")), "今回の担当馬 2頭")
	handle(click(control("競馬新聞に戻る")), "調教師・3着内率")
	handle(click(control("馬詳細を開く"), horse), "馬ID 21", b.RaceID)
	handle(click(control("直近4週に切替")), "**直近4週**")
	handle(click(control("競馬新聞に戻る")), "調教師・3着内率", "**直近4週**")
	expiring := control("紙面を選択")
	now = now.Add(2 * time.Minute)
	handle(click(expiring, "コース"), "期限切れ", "元の投稿")
	for _, value := range []string{"2026-12-07/02:21", b.RaceID + ":021", b.RaceID + ":99", b.RaceID + ":11"} {
		handle(public(), b.RaceID)
		handle(click(control("馬詳細を開く"), value), "元の投稿")
	}
	handle(public(), b.RaceID)
	handle(click(control("調教師詳細を開く"), b.RaceID+":99"), "元の投稿")
	handle(public(), b.RaceID)
	handle(click(control("紙面を選択"), "不正"), "元の投稿")
	reader.batch.Provisional = true
	handle(public(), "未発売・暫定")
	handle(click(control("紙面を選択"), "基本情報"), "未発売・暫定")
	if strings.Contains(client.text, "4.8倍") || strings.Contains(client.text, "順調な仕上がり") {
		t.Fatal("unopened odds or condition")
	}
	reader.batch.RaceID = reader.card.ID
	handle(public(), "見つかりません")
	reader.readErr = usecase.ErrRacingOpeningUnknown
	handle(public(), "発売時刻を確認できない")
	reader.readErr = usecase.ErrRacingCancelled
	handle(public(), "中止")
	for _, id := range reader.requests {
		if id != b.RaceID {
			t.Fatalf("wrong race %q", id)
		}
	}
}

type paperCourseReader struct {
	*courseTestReader
	b usecase.RacingTrainerProfiles
}

func (r *paperCourseReader) TrainerProfiles(_ context.Context, race string) (usecase.RacingTrainerProfiles, error) {
	if race != r.b.RaceID {
		return usecase.RacingTrainerProfiles{}, usecase.ErrFinanceMissing
	}
	return r.b, nil
}

func TestPaperLegacyEntriesAndNext(t *testing.T) {
	r := &paperCourseReader{courseTestReader: courseFixture(), b: paperFixture(4)}
	r.b.RaceID = r.card.ID
	client := new(racingFakeDiscord)
	s := NewRacingDiscord(r, nil, "100")
	for n, entry := range []*discordgo.InteractionCreate{
		racingCommand("300", "race", "next"),
		racingClick("300", "901", racingPublicPrefix+"card:"+r.b.RaceID),
		racingClick("300", "902", racingPublicPrefix+"course:"+r.b.RaceID),
	} {
		if ok, err := s.Handle(t.Context(), client, entry); !ok || err != nil || !client.private || len(client.buttons) != 1 {
			t.Fatalf("missing legacy route: %v %s", err, client.text)
		}
		row := client.buttons[0].(discordgo.ActionsRow)
		want := 4
		if n == 2 { // 競馬場ガイドからの導線は従来通り一覧と新聞。
			want = 2
		}
		if len(row.Components) != want || row.Components[1].(discordgo.Button).Label != "競馬新聞" {
			t.Fatal("paper link missing")
		}
		click := racingClick("300", "903", "")
		click.Message = &discordgo.Message{Flags: discordgo.MessageFlagsEphemeral, ChannelID: click.ChannelID, Components: client.buttons}
		click.Data = discordgo.MessageComponentInteractionData{CustomID: row.Components[1].(discordgo.Button).CustomID, ComponentType: discordgo.ButtonComponent}
		if ok, err := s.Handle(t.Context(), client, click); !ok || err != nil || !client.private ||
			!strings.Contains(client.text, "競馬新聞｜今回条件") || !strings.Contains(client.text, r.b.RaceID) {
			t.Fatalf("lost original race: %v %s", err, client.text)
		}
	}
	if _, rows, err := s.showCourse(t.Context(), racingActor{"100", "200", "300"}, 2, r.b.RaceID); err != nil ||
		len(rows[0].(discordgo.ActionsRow).Components) != 1 {
		t.Fatal("paper attached to another venue")
	}
}
