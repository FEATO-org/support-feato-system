package interfaces

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

var routePublic = flag.String("route-public", "", "saved route events after private replay and public projection")
var routeWords = map[string]string{
	"boxed_inside": "内で包まれ", "route_obstructed": "進路が狭く", "move_out": "外に持ち出",
	"split_pack": "馬群を割って", "held_up": "すぐには抜け出せません", "caught_fader": "前の馬の失速に巻き込まれ",
}

func TestRouteNarrationTemplates(t *testing.T) {
	for kind, word := range routeWords {
		c := racingRaceCard()
		c.Result = &racing.PublicEngineResult{Events: []racing.PublicEngineEvent{{Phase: "straight", HorseID: 41, Type: kind}}}
		text := strings.Join(racingNarrationPages(c), "")
		if !strings.Contains(text, word) || !strings.Contains(text, "1番一号馬") {
			t.Fatal(text)
		}
		c.Result.Events[0].HorseID = 999
		if strings.Contains(strings.Join(racingNarrationPages(c), ""), word) {
			t.Fatal("unknown horse narrated")
		}
		c.Result.Events[0].HorseID = 41
		c.Result.Events[0].Phase = "middle"
		if strings.Contains(strings.Join(racingNarrationPages(c), ""), word) {
			t.Fatal("wrong phase narrated")
		}
	}
}

// 比較実験から引き渡すのはイベントの区間・種別・馬IDと既存の公開結果のみ。
// 保存結果の再生と /race result の経路で同じ事実が読めることを確認する。
func TestRouteNarrationReplay(t *testing.T) {
	if *routePublic == "" {
		t.Skip("explicit -route-public required")
	}
	f, err := os.Open(*routePublic)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	var results []racing.PublicEngineResult
	if err := dec.Decode(&results); err != nil || len(results) == 0 {
		t.Fatal("missing or private field", err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		t.Fatal("trailing data")
	}
	seen := map[string]bool{}
	for _, r := range results {
		card := racingRaceCard()
		card.ID, card.Result, card.State = r.RaceID, &r, usecase.ResultConfirmed
		card.Entries = nil
		for _, finish := range r.Finish {
			card.Entries = append(card.Entries, usecase.PublicFinanceEntry{HorseID: finish.HorseID, Number: finish.Number, Name: fmt.Sprintf("試験馬%d", finish.Number)})
		}
		reader := &racingFakeReader{card: card}
		client := new(structuredNarration)
		narrator := RacingNarrator{Channel: "200", Reader: reader, Client: client, Wait: func(context.Context, time.Duration) error { return nil }}
		progress, err := narrator.Narrate(t.Context(), card.ID, RacingNarrationProgress{})
		if err != nil || !progress.Complete || len(client.output) == 0 {
			t.Fatal(progress, err)
		}
		complete := client.output[len(client.output)-1]
		if !strings.Contains(complete, "確定着順") || strings.Contains(complete, "表示できません") {
			t.Fatal(complete)
		}
		ui := NewRacingDiscord(reader, new(racingFakeFinance), "100")
		response := new(racingFakeDiscord)
		_, err = ui.Handle(t.Context(), response, racingCommand("300", "race", "result", &discordgo.ApplicationCommandInteractionDataOption{Name: "race-id", Type: discordgo.ApplicationCommandOptionString, Value: card.ID}))
		pages := racingNarrationPages(card)
		if err != nil || !response.private || !strings.Contains(response.text, pages[0]) {
			t.Fatal(response.text, err)
		}
		private := strings.Join(pages, "")
		for _, e := range r.Events {
			if word, ok := routeWords[e.Type]; ok {
				if e.Phase != "straight" || !strings.Contains(complete, word) || !strings.Contains(private, word) {
					t.Fatal(e, complete)
				}
				seen[e.Type] = true
			}
		}
		for _, bad := range []string{"レーン", "抽選", "体力", "評価値", "能力値", "確率", "Position", "Stamina", "Seed", "Value", "Odds", "lane", "%"} {
			if strings.Contains(private, bad) || strings.Contains(complete, bad) {
				t.Fatal("private field in narration", bad)
			}
		}
	}
	if len(seen) != len(routeWords) {
		t.Fatal("incomplete public event coverage", seen)
	}
	t.Logf("%d private/public narration pairs; %d route event types", len(results), len(seen))
}
