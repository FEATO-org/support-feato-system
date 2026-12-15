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

type horseUIReader struct {
	*racingFakeReader
	batch    usecase.RacingHorseProfiles
	requests []string
}

func (r *horseUIReader) HorseProfiles(_ context.Context, race string) (usecase.RacingHorseProfiles, error) {
	r.requests = append(r.requests, race)
	return r.batch, r.readErr
}

func TestHorseDiscordPrivateRaceBoundTabs(t *testing.T) {
	const race = "2026-12-07/01"
	at := time.Date(2026, 12, 7, 11, 0, 0, 0, usecase.RacingJST())
	reader := &horseUIReader{racingFakeReader: &racingFakeReader{}}
	service := NewRacingDiscord(reader, new(racingFakeFinance), "100")
	now := at
	service.now = func() time.Time { return now }
	client := new(racingFakeDiscord)
	found := false
	for _, root := range RacingDiscordCommands() {
		if root.Name != "race" {
			continue
		}
		for _, opt := range root.Options {
			if opt.Name == "horse" {
				found = len(opt.Options) == 3 && opt.Options[0].Name == "id" && opt.Options[0].Required &&
					opt.Options[1].Name == "race-id" && opt.Options[2].Name == "period"
			}
		}
	}
	if !found {
		t.Fatal("missing /race horse options")
	}
	handle := func(i *discordgo.InteractionCreate, parts ...string) {
		t.Helper()
		if ok, err := service.Handle(t.Context(), client, i); !ok || err != nil || !client.private {
			t.Fatalf("not private: %v", err)
		}
		for _, part := range parts {
			if !strings.Contains(client.text, part) {
				t.Fatalf("missing %q: %s", part, client.text)
			}
		}
		for _, part := range []string{"Traits", "Seed", "Position", "Probability", "Condition", "Ability", "余力", "内部評価", "予想着順", "おすすめ", "F$"} {
			if strings.Contains(client.text, part) {
				t.Fatalf("private or irrelevant field %q", part)
			}
		}
		var body strings.Builder
		for _, embed := range racingInteractionEmbeds(client.text) {
			if len(utf16.Encode([]rune(embed.Description))) > 4096 {
				t.Fatal("embed over limit")
			}
			body.WriteString(embed.Description)
		}
		if body.String() != client.text || len(utf16.Encode([]rune(client.text))) > 5900 {
			t.Fatal("truncated profile")
		}
	}
	button := func(label string) string {
		t.Helper()
		if len(client.buttons) != 1 {
			t.Fatal("missing actions")
		}
		row := client.buttons[0].(discordgo.ActionsRow)
		if len(row.Components) > 5 {
			t.Fatal("button limit")
		}
		for _, component := range row.Components {
			b := component.(discordgo.Button)
			if b.Label == label && len(b.CustomID) <= 100 {
				return b.CustomID
			}
		}
		t.Fatalf("missing button %s", label)
		return ""
	}
	p := usecase.RacingProfile{ID: 7, Name: "メイショウナナ", Division: 2, Trainer: "調教師名", TrainerID: 3}
	reader.batch = usecase.RacingHorseProfiles{RacingAsOf: usecase.RacingAsOf{AsOf: at}, Horses: []usecase.RacingProfile{p}}
	id := &discordgo.ApplicationCommandInteractionDataOption{Name: "id", Type: discordgo.ApplicationCommandOptionInteger, Value: float64(7)}
	handle(racingCommand("300", "race", "horse", id), "現在のプロフィール", "未出走（N/A）", "未観測")
	raceOpt := &discordgo.ApplicationCommandInteractionDataOption{Name: "race-id", Type: discordgo.ApplicationCommandOptionString, Value: race}
	terms := usecase.RacingTerms{Number: 2, RaceDivision: 1, Course: "連邦競馬場", CourseID: 1, Distance: 1600, Direction: "left", Going: "good", Evaluation: "B", Comment: "順調な仕上がり", OddsTenths: 35, OddsRank: 3, Rest: racing.RestShort, Interval: 23 * time.Hour}
	p.Target = &terms
	stats := usecase.RacingRecord{Starts: 6, Wins: 2, Seconds: 1, Thirds: 2, Others: 1, PlaceHits: 1, PlaceStarts: 2, Generated: 2}
	p.Total = usecase.RacingPerformance{RacingRecord: stats, Styles: usecase.RacingObservedStyles{Observed: 4, Counts: [4]int{2, 2}},
		ByDistance: map[int]usecase.RacingRecord{1: stats}, ByCourse: map[int]usecase.RacingRecord{1: stats},
		ByRest: map[racing.RestInterval]usecase.RacingRecord{racing.RestShort: stats}, ByWeather: map[string]usecase.RacingRecord{"": stats},
		ByMeters: map[int]usecase.RacingRecord{1600: stats}}
	p.FourWeeks = usecase.RacingPerformance{RacingRecord: usecase.RacingRecord{Starts: 1, Thirds: 1}}
	for i := range 5 {
		p.Recent = append(p.Recent, usecase.RacingStart{RaceID: fmt.Sprintf("掲載競走%d", i), RacingTerms: terms,
			Start: at.AddDate(0, 0, -1-i*29), Rank: 3, Field: 8, Name: "旧競走名", Grade: "G2", Gap: "クビ", Generated: i > 2})
	}
	reader.batch = usecase.RacingHorseProfiles{RacingAsOf: usecase.RacingAsOf{RaceID: race, RaceName: "対象レース", AsOf: at,
		Scheduled: at.Add(90 * time.Minute), MissingConfirmation: 1, FourWeeks: usecase.RacingPeriod{From: racing.WeekStart(at).AddDate(0, 0, -21)},
		CourseNames: map[int]string{1: "連邦競馬場", 2: "皇国競馬場"}}, Horses: []usecase.RacingProfile{p}}
	handle(racingCommand("300", "race", "horse", id, raceOpt), "発売時点", race, "通常4・生成2", "2-1-2-1", "33.33% / 50.00% / 83.33% / 50.00%（1/2・参考）",
		"確定時刻不明", "逃げ・先行（同率）", "未観測2走", "単勝 3.5倍（3位）", "掲載競走4", "3着/8頭", "G2", "生成履歴", "実投票人気ではありません")
	token := button("距離・馬場")
	handle(racingClick("301", "9001", token), "本人")
	foreign := racingClick("300", "9002", token)
	foreign.ChannelID = "444"
	handle(foreign, "本人")
	handle(racingClick("300", "9003", token+"x"), "期限切れ")
	if len(reader.requests) != 2 {
		t.Fatal("unauthorized read")
	}
	handle(racingClick("300", "9004", token), race, "★マイル", "★1600m", "天候不明", "★左回り")
	handle(racingClick("300", "9005", button("競馬場・間隔")), race, "★連邦競馬場", "★間隔：2日未満", "★競走DIV.1", "★所属D2")
	handle(racingClick("300", "9006", button("直近4週に切替")), race, "**直近4週**")
	handle(racingClick("300", "9007", button("近走・脚質")), race, "掲載競走0", "直近5走（直近4週）")
	if strings.Contains(client.text, "掲載競走1") {
		t.Fatal("recent filter ignored")
	}
	token = button("通算に切替")
	now = at.Add(3 * time.Minute)
	handle(racingClick("300", "9008", token), "期限切れ")
	for _, id := range reader.requests[1:] {
		if id != race {
			t.Fatal("race replaced on navigation")
		}
	}
	reader.batch.Provisional = true
	handle(racingCommand("300", "race", "horse", id, raceOpt), "未発売・暫定")
	id.Value = float64(8)
	handle(racingCommand("300", "race", "horse", id, raceOpt), "見つかりません")
	id.Value = float64(7)
	raceOpt.Value = "history:2026-10-12/01"
	handle(racingCommand("300", "race", "horse", id, raceOpt), "指定の操作")
}
