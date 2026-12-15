package interfaces

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type trainerUIReader struct {
	*racingFakeReader
	batch    usecase.RacingTrainerProfiles
	requests []string
}

func (r *trainerUIReader) TrainerProfiles(_ context.Context, race string) (usecase.RacingTrainerProfiles, error) {
	r.requests = append(r.requests, race)
	return r.batch, r.readErr
}

func TestTrainerDiscordPrivateRaceTabs(t *testing.T) {
	const race = "2026-12-07/01"
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, usecase.RacingJST())
	reader := &trainerUIReader{racingFakeReader: &racingFakeReader{}}
	s := NewRacingDiscord(reader, nil, "100")
	s.now = func() time.Time { return now }
	client := &racingFakeDiscord{}
	found := false
	for _, root := range RacingDiscordCommands() {
		if root.Name != "race" {
			continue
		}
		for _, opt := range root.Options {
			if opt.Name == "trainer" {
				found = len(opt.Options) == 3 && opt.Options[0].Name == "id" && opt.Options[0].Required &&
					opt.Options[1].Name == "race-id" && opt.Options[2].Name == "period"
			}
		}
	}
	if !found {
		t.Fatal("missing /race trainer options")
	}
	handle := func(i *discordgo.InteractionCreate, parts ...string) {
		t.Helper()
		client.private = false
		if ok, err := s.Handle(t.Context(), client, i); !ok || err != nil || !client.private {
			t.Fatalf("trainer reply not ephemeral: %v", err)
		}
		for _, part := range parts {
			if !strings.Contains(client.text, part) {
				t.Fatalf("missing %q: %s", part, client.text)
			}
		}
		for _, part := range []string{"Traits", "能力値", "残存体力", "Condition", "Probability", "Position", "Seed", "F$", "おすすめ", "予想着順"} {
			if strings.Contains(client.text, part) {
				t.Fatalf("private information or advice: %s", part)
			}
		}
		var all strings.Builder
		for _, e := range racingInteractionEmbeds(client.text) {
			if len(utf16.Encode([]rune(e.Description))) > 4096 {
				t.Fatal("embed too long")
			}
			all.WriteString(e.Description)
		}
		if len(client.buttons) > 2 || all.String() != client.text {
			t.Fatal("too many rows or text truncated")
		}
		for _, row := range client.buttons {
			controls := row.(discordgo.ActionsRow).Components
			if len(controls) > 5 {
				t.Fatal("button overflow")
			}
			for _, c := range controls {
				if id := c.(discordgo.Button).CustomID; !strings.HasPrefix(id, racingPromptPrefix) || len(id) > 100 {
					t.Fatal("invalid custom ID")
				}
			}
		}
	}
	button := func(label string) string {
		t.Helper()
		for _, row := range client.buttons {
			for _, c := range row.(discordgo.ActionsRow).Components {
				b := c.(discordgo.Button)
				if b.Label == label {
					return b.CustomID
				}
			}
		}
		t.Fatalf("missing %s", label)
		return ""
	}
	tr := usecase.RacingTrainerProfile{ID: 7, Name: "同名"}
	batch := &reader.batch
	batch.AsOf = now
	batch.Trainers = []usecase.RacingTrainerProfile{tr}
	id := &discordgo.ApplicationCommandInteractionDataOption{Name: "id", Type: discordgo.ApplicationCommandOptionInteger, Value: float64(7)}
	raceOpt := &discordgo.ApplicationCommandInteractionDataOption{Name: "race-id", Type: discordgo.ApplicationCommandOptionString, Value: race}
	handle(racingCommand("300", "race", "trainer", id), "現在のプロフィール", "不明", "未出走（N/A）", "出遅れ率 N/A", "平均出遅れ N/A", "復帰率 N/A")
	tr.Type = "standard"
	rec := usecase.RacingRecord{Starts: 6, Wins: 1, Seconds: 2, Thirds: 2, Others: 1, Generated: 2, Grades: map[string]int{"G2": 1}}
	tr.Total = usecase.RacingTrainerPerformance{
		RacingPerformance: usecase.RacingPerformance{RacingRecord: rec, ByCourse: map[int]usecase.RacingRecord{1: rec},
			ByDistance: map[int]usecase.RacingRecord{1: rec}, ByWeather: map[string]usecase.RacingRecord{"": rec}},
		Gate:      usecase.RacingGateRecord{Observed: 4, Generated: 1, Delayed: 2, RecoveryAttempts: 1, Recovered: 1},
		ByHorse:   map[int]usecase.RacingTrainerHorseRecord{1: {RacingRecord: rec, Name: "初代"}},
		ByComment: map[string]map[string]usecase.RacingRecord{"1": {"いつもどおりの状態": rec}, "2": {"いつもどおりの状態": rec}, "": {"": rec}},
	}
	tr.FourWeeks.RacingRecord = usecase.RacingRecord{Starts: 1, Thirds: 1}
	for i := range 5 {
		tr.Recent = append(tr.Recent, usecase.RacingStart{Start: now.AddDate(0, 0, -1-i*28), RaceID: fmt.Sprintf("過去%d", i),
			HorseID: 1, Horse: "旧馬名", Rank: 3, Field: 8, Generated: i == 2})
	}
	batch.RacingAsOf = usecase.RacingAsOf{RaceID: race, RaceName: "開催杯", AsOf: now,
		FourWeeks: usecase.RacingPeriod{From: now.AddDate(0, 0, -21)}, MissingConfirmation: 2, CourseNames: map[int]string{1: "連邦"}}
	batch.Trainers = []usecase.RacingTrainerProfile{tr, {ID: 2, Name: tr.Name, Type: "individual"}}
	for i := 1; i <= 8; i++ {
		terms := &usecase.RacingTerms{Number: i, Distance: 1600, Direction: "left", CourseID: 1, Course: "連邦", Going: "soft", RaceDivision: 1,
			Rest: racing.RestStandard, Interval: 72 * time.Hour, Comment: "いつもどおりの状態", CommentVersion: "1"}
		if i == 1 {
			terms.Rest, terms.Interval = racing.RestShort, 23*time.Hour
		}
		trainer := 2
		if i == 1 || i == 8 {
			trainer = 7
		}
		batch.Horses = append(batch.Horses, usecase.RacingProfile{ID: i, Name: fmt.Sprintf("馬%d", i), TrainerID: trainer, Division: i%2 + 1, Target: terms})
	}
	handle(racingCommand("300", "race", "trainer", id, raceOpt), "発売時点", race, "標準型", "今回担当 1番・8番", "確定時刻不明の旧競走を2件",
		"1-2-2-1", "G2 1勝", "16.67% / 50.00% / 83.33%", "通常4・生成2", "出遅れ率 50.00%（2/4走・参考）", "未観測2走", "復帰率 100.00%",
		"全厩舎の延べ出走", "生成履歴", "過去4")
	token := button("担当馬別")
	handle(racingClick("301", "1", token), "本人")
	other := racingClick("300", "2", token)
	other.ChannelID = "555"
	handle(other, "本人")
	other.GuildID = "999"
	handle(other, "このサーバー")
	handle(racingClick("300", "3", token+"x"), "期限切れ")
	if len(reader.requests) != 2 {
		t.Fatal("unauthorized history lookup")
	}
	handle(racingClick("300", "4", token), race, "今回の担当馬 2頭（D1 1頭・D2 1頭）", "1番 馬1", "8番 馬8", "前走から0日23時間", "未出走")
	handle(racingClick("300", "5", button("距離・馬場")), "★マイル", "★左回り", "★重", "天候不明", "未出走（N/A）")
	handle(racingClick("300", "6", button("競馬場・間隔")), "★連邦", "★当時の所属D1", "★当時の所属D2", "★間隔：2日未満", "★間隔：2〜5日", "★競走DIV.1")
	handle(racingClick("300", "7", button("調子コメント別")), "★いつもどおりの状態（版1）", "いつもどおりの状態（版2）", "コメント未記録")
	handle(racingClick("300", "8", button("直近4週に切替")), "**直近4週**", "★いつもどおりの状態（版1）", "未出走（N/A）")
	handle(racingClick("300", "9", button("近走・ゲート")), "直近5走（直近4週）", "過去0")
	if strings.Contains(client.text, "過去1") {
		t.Fatal("unfiltered recent records")
	}
	token = button("通算に切替")
	now = now.Add(3 * time.Minute)
	handle(racingClick("300", "10", token), "期限切れ")
	for _, got := range reader.requests[1:] {
		if got != race {
			t.Fatal("historical race replaced")
		}
	}
	batch.Provisional = true
	id.Value = float64(2)
	handle(racingCommand("300", "race", "trainer", id, raceOpt), "未発売・暫定", "個性型")
	id.Value = float64(99)
	handle(racingCommand("300", "race", "trainer", id, raceOpt), "見つかりません")
	raceOpt.Value = "history:2026-12-07/01"
	handle(racingCommand("300", "race", "trainer", id, raceOpt), "指定の操作")
}

func TestTrainerLongRosterAndCard(t *testing.T) {
	card := racingRaceCard()
	card.Entries = nil
	for i := 1; i <= 8; i++ {
		card.Entries = append(card.Entries, usecase.PublicFinanceEntry{HorseID: i, Number: i, Name: "キュウモジノウマナ", Division: 2, TrainerID: i,
			Trainer: "高山", TrainerType: []usecase.RacingTrainerType{"", "standard", "individual"}[i%3], Comment: "やや動きに物足りなさが残る", OddsTenths: 230})
	}
	rendered := "**締切30分前のご案内**\n" + racingCard(card)
	if len(utf16.Encode([]rune(rendered))) > 1990 || !strings.Contains(rendered, "高山（標準型・調教師ID 1）") ||
		!strings.Contains(rendered, "高山（個性型・調教師ID 2）") || !strings.Contains(rendered, "高山（不明・調教師ID 3）") || !strings.Contains(rendered, "8. ") {
		t.Fatal("card type missing or oversized")
	}
	tr := usecase.RacingTrainerProfile{ID: 1, Name: strings.Repeat("🏇", 64)}
	tr.Total.ByHorse = map[int]usecase.RacingTrainerHorseRecord{}
	for i := range 40 {
		tr.Total.ByHorse[i+1] = usecase.RacingTrainerHorseRecord{Name: strings.Repeat("🏇", 64), RacingRecord: usecase.RacingRecord{Starts: 1, Wins: 1}}
	}
	b := usecase.RacingTrainerProfiles{Trainers: []usecase.RacingTrainerProfile{tr}}
	s := NewRacingDiscord(&trainerUIReader{racingFakeReader: &racingFakeReader{}, batch: b}, nil, "100")
	p := racingPrompt{actor: racingActor{"100", "200", "300"}, trainer: 1, action: trainerRoster, alias: horseAll}
	for i := 0; i < 40; i++ {
		b.Horses = append(b.Horses, usecase.RacingProfile{ID: i + 1, TrainerID: 1, Name: strings.Repeat("🏇", 64), Division: 1})
	}
	seen := 0
	for {
		msg, rows, err := s.renderTrainer(b, p)
		if err != nil || len(rows) != 2 || len(utf16.Encode([]rune(msg))) > 4096 {
			t.Fatalf("long page: %v", err)
		}
		seen += strings.Count(msg, "（馬ID ")
		next := ""
		for _, component := range rows[1].(discordgo.ActionsRow).Components {
			button := component.(discordgo.Button)
			if button.Label == "次のページ" {
				next = button.CustomID
			}
		}
		if next == "" {
			break
		}
		p, err = s.tokens.claim(next, p.actor, "123", s.now())
		if err != nil || p.trainer != 1 || p.cursor > 40 {
			t.Fatal("next page lost actor or trainer")
		}
	}
	if seen != 40 {
		t.Fatalf("missing or duplicated horses: %d", seen)
	}
}
