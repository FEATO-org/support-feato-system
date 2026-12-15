package interfaces

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

func TestRacingOwnerCommands(t *testing.T) {
	for _, want := range []struct {
		root *discordgo.ApplicationCommand
		name string
	}{{RacingDiscordCommands()[0], "owners"}, {RacingDiscordCommands()[0], "owner"}, {RacingAdminCommand(), "owner"}} {
		if !slices.ContainsFunc(want.root.Options, func(o *discordgo.ApplicationCommandOption) bool {
			return o.Name == want.name && o.Type == discordgo.ApplicationCommandOptionSubCommand && len(o.Options) <= 25
		}) {
			t.Fatalf("missing /%s %s", want.root.Name, want.name)
		}
	}
	text := func(key, s string) *discordgo.ApplicationCommandInteractionDataOption {
		return &discordgo.ApplicationCommandInteractionDataOption{Name: key, Type: discordgo.ApplicationCommandOptionString, Value: s}
	}
	integer := func(key string, n int) *discordgo.ApplicationCommandInteractionDataOption {
		return &discordgo.ApplicationCommandInteractionDataOption{Name: key, Type: discordgo.ApplicationCommandOptionInteger, Value: float64(n)}
	}
	parse := func(args ...*discordgo.ApplicationCommandInteractionDataOption) (racing.OwnerRequest, error) {
		call, err := ownerOptions(&discordgo.ApplicationCommandInteractionDataOption{Options: args})
		if err != nil {
			return racing.OwnerRequest{}, err
		}
		return ownerRequest(call)
	}
	action := text("action", "generate-allocate")
	req, err := parse(action, text("reason", "追加配分"), integer("owners", 2), text("replace", "1=春風牧場|ホシ|suffix;2=山崎クラブ"), text("seed", "1234"), integer("count", 0))
	if err != nil || req.Seed != 1234 || !req.NewOnly || req.Count == nil || *req.Count != 0 || req.Replacements[1].Placement != "suffix" || req.Replacements[2].Crown != "" {
		t.Fatal(req, err)
	}
	req, err = parse(text("action", "allocate"), text("targets", "5, 2"))
	if err != nil || !slices.Equal(req.Targets, []int{5, 2}) || req.Count != nil {
		t.Fatal(req, err)
	}
	for _, args := range [][]*discordgo.ApplicationCommandInteractionDataOption{
		{action, action}, {action, text("seed", "乱数")}, {action, integer("owners", 2), text("replace", "1=春風;1=山風")},
		{text("action", "register"), text("horses", "1,,2")}, {text("action", "assign"), text("name", "見落とし")},
		{text("action", "allocate"), integer("count", -1)}, {text("action", "register-user")}, {action, text("targets", "0")},
	} {
		if _, err := parse(args...); err == nil {
			t.Fatal("accepted malformed owner request")
		}
	}
}

func TestOwnerPreviewAllPagesBeforeConfirmation(t *testing.T) {
	title := strings.Repeat("𠮷", 24)
	b := racing.OwnerBook{Revision: 5, NextID: 2, Owners: []racing.Owner{{ID: 1, Kind: racing.OwnerSystem, OwnerIdentity: racing.OwnerIdentity{Name: "FRA"}}}}
	for i := 1; i <= 40; i++ {
		b.Horses = append(b.Horses, racing.OwnedHorse{ID: i, OwnerID: 1, Name: "カナヒカリアオゾラ"})
	}
	req := racing.OwnerRequest{Action: "generate-allocate", Reason: strings.Repeat("𠮷", 100), Generate: 20, Seed: 91, Replacements: map[int]racing.OwnerIdentity{}}
	for i := 1; i <= 20; i++ {
		req.Replacements[i] = racing.OwnerIdentity{Name: strings.Repeat("𠮷", 22) + strconv.Itoa(i), Crown: "カナ", Placement: "prefix"}
	}
	plan, err := racing.PlanOwners(b, req)
	if err != nil {
		t.Fatal(err)
	}
	c := usecase.RacingOwnerConfirmation{Request: req, Plan: plan}
	pages := ownerPlanPages(c)
	body := strings.Join(pages, "\n")
	for _, match := range []string{"seed 91", "運営残り 0頭", "競合20名", "馬40", "追加 20", "ID 21", "共通語幹候補"} {
		if !strings.Contains(body, match) {
			t.Fatal("missing", match)
		}
	}
	if len(pages) < 2 {
		t.Fatal("preview was not paged")
	}
	actor := racingActor{Guild: "100", Channel: "200", User: "300"}
	cache := new(masterPromptCache[usecase.RacingOwnerConfirmation])
	key, err := cache.add(actor, c, pages, ownerHasChange(c))
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"apply", "2", "-1"} {
		if _, _, err := cache.claim(key, action, actor, "17"); !errors.Is(err, errRacingPrompt) {
			t.Fatal("skipped review", err)
		}
	}
	for i := range pages {
		if _, page, err := cache.claim(key, strconv.Itoa(i), actor, "17"); err != nil || page != i {
			t.Fatal(page, err)
		}
		text, rows, err := masterPreviewPage(ownerPromptPrefix, pages, key, i, true)
		if err != nil || len(utf16.Encode([]rune(text))) > 1990 || len(rows) != 1 {
			t.Fatal("preview overflow", i, err)
		}
	}
	if _, _, err := cache.claim(key, "apply", actor, "18"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := cache.claim(key, "apply", actor, "19"); !errors.Is(err, errRacingPrompt) {
		t.Fatal("double action")
	}
	cache.items[key].expires = time.Now().Add(-time.Second)
	if _, _, err := cache.claim(key, "apply", actor, "18"); !errors.Is(err, errRacingPrompt) {
		t.Fatal("expired action")
	}
	// 8頭全員が24コードポイント（48 UTF-16単位）の名義でも配送フッター用の余白を残す。
	card := racingRaceCard()
	card.Entries = nil
	card.Owners.Open = map[int]usecase.RacingOwnerRef{}
	card.Owners.Start = map[int]usecase.RacingOwnerRef{}
	card.Result = &racing.PublicEngineResult{RaceID: card.ID}
	for i := 1; i <= 8; i++ {
		card.Entries = append(card.Entries, usecase.PublicFinanceEntry{HorseID: i, Number: i, Name: "キュウモジノウマナ", Sex: "male", Division: 2, TrainerID: 10, Trainer: "青空管理厩舎", TrainerType: "individual", Comment: "やや動きに物足りなさが残る", OddsTenths: 1000, Rank: "A"})
		card.Owners.Open[i] = usecase.RacingOwnerRef{ID: 2, Name: title}
		card.Owners.Start[i] = usecase.RacingOwnerRef{ID: 2, Name: strings.Repeat("𠮷", 23) + "春"}
		card.Result.Finish = append(card.Result.Finish, racing.EngineFinish{Rank: i, HorseID: i, Number: i, GapDisplay: "アタマ"})
	}
	for heading, body := range map[string]string{"発売時": racingCard(card), "発走時": racingResult(card)} {
		n := len(utf16.Encode([]rune(body)))
		t.Logf("%s: %d UTF-16 units", heading, n)
		if n > 1700 || !strings.Contains(body, heading) || strings.Count(body, "｜馬主 ") != 8 {
			t.Fatal(heading, n)
		}
	}
}
func TestLegacyOwnerResultEvidence(t *testing.T) {
	c := racingRaceCard()
	c.State = usecase.Settled
	c.Result = &racing.PublicEngineResult{RaceID: c.ID, Finish: []racing.EngineFinish{{Rank: 1, HorseID: 41, Number: 1}, {Rank: 2, HorseID: 67, Number: 2}}}
	m := &discordgo.Message{ID: "30", ChannelID: "20", Author: &discordgo.User{ID: "10", Bot: true}, Embeds: []*discordgo.MessageEmbed{{Description: racingResult(c)}}}
	c.Owners.Legacy = true
	if !racingLegacyResultMatches(m, "20", "30", "10", c) || !strings.Contains(racingResult(c), "記録なし") {
		t.Fatal("legacy delivery evidence lost")
	}
	c.Owners = usecase.RacingCardOwners{Start: map[int]usecase.RacingOwnerRef{41: {ID: 1, Name: "FRA"}, 67: {ID: 1, Name: "FRA"}}}
	if racingLegacyResultMatches(m, "20", "30", "10", c) {
		t.Fatal("accepted delivery with missing new snapshot")
	}
}
