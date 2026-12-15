package interfaces

import (
	"context"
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

func pedigreeString(key, value string) *discordgo.ApplicationCommandInteractionDataOption {
	return &discordgo.ApplicationCommandInteractionDataOption{Name: key, Type: discordgo.ApplicationCommandOptionString, Value: value}
}

func TestPedigreeCommandOptions(t *testing.T) {
	for _, root := range []*discordgo.ApplicationCommand{RacingDiscordCommands()[0], RacingAdminCommand()} {
		if len(root.Options) > 25 || !slices.ContainsFunc(root.Options, func(o *discordgo.ApplicationCommandOption) bool {
			return o.Name == "pedigree" && o.Type == discordgo.ApplicationCommandOptionSubCommand && len(o.Options) <= 25
		}) {
			t.Fatal("missing or oversized command", root.Name)
		}
	}
	for _, v := range []string{"", "1", "1P", "P0", " P1", "P01", "P+1", "P-1", "P10001", "p9", "P９", "new:"} {
		if _, err := parsePedigreeID(v); err == nil {
			t.Fatalf("ambiguous ID %q", v)
		}
	}
	option := pedigreeString
	parse := func(args ...*discordgo.ApplicationCommandInteractionDataOption) (racing.PedigreeRequest, error) {
		call, err := pedigreeAdminOptions(&discordgo.ApplicationCommandInteractionDataOption{Options: args})
		if err != nil {
			return racing.PedigreeRequest{}, err
		}
		return pedigreeRequest(call)
	}
	edit := option("action", "edit")
	r, err := parse(edit, option("id", "P7"), option("sire", "new:サクラ"), option("dam", "clear"), option("reason", "訂正"))
	if err != nil || r.ID != 7 || r.Sire.NewName != "サクラ" || !r.Dam.Clear {
		t.Fatal(r, err)
	}
	for _, bad := range [][]*discordgo.ApplicationCommandInteractionDataOption{
		{edit, edit}, {edit, nil}, {edit, option("id", "7")}, {edit, option("id", "P1"), option("sire", "new:")},
		{edit, option("id", "P1"), option("sex", "female")}, {option("action", "show")}, {option("action", "delete")},
		{option("action", "list"), option("sex", "gelding")}, {option("action", "list"), option("page", "1")},
		{option("action", "register"), option("id", "P2")}, {option("action", "list"), option("extra", "P1")},
	} {
		if _, err := parse(bad...); err == nil {
			t.Fatal("malformed mutation accepted")
		}
	}
}

type pedigreeUIReader struct {
	*horseUIReader
	detail   usecase.RacingPedigree
	requests int
}

func (r *pedigreeUIReader) Pedigree(_ context.Context, id racing.PedigreeID, horseID int) (usecase.RacingPedigree, error) {
	r.requests++
	if id != r.detail.Subject.ID && horseID != r.detail.Subject.RaceHorseID {
		return usecase.RacingPedigree{}, usecase.ErrFinanceMissing
	}
	return r.detail, nil
}

func TestPedigreeSlashAndLargeFamily(t *testing.T) {
	d := usecase.RacingPedigree{Initialized: true, Subject: usecase.RacingPedigreeRef{ID: 10000, RaceHorseID: 12, Name: "カゼノシラベ", Sex: "male"}}
	for i := range d.Ancestors {
		d.Ancestors[i] = usecase.RacingPedigreeRef{ID: racing.PedigreeID(9980 + i), Name: strings.Repeat("ホ", 9)}
	}
	page := pedigreeTreePage(d)
	if len(page.options) != 14 || len(utf16.Encode([]rune(page.body))) >= 1990 {
		t.Fatal(page)
	}
	d.Ancestors[4] = d.Ancestors[2]
	for i := 1; i < 9980; i++ {
		d.Offspring = append(d.Offspring, usecase.RacingPedigreeRef{ID: racing.PedigreeID(i), Name: "ユキ", Sex: "female"})
	}
	d.Siblings = []usecase.RacingSibling{{Relation: "全兄弟", Horse: d.Offspring[0]}}
	reader := &pedigreeUIReader{horseUIReader: &horseUIReader{racingFakeReader: &racingFakeReader{}}, detail: d}
	s := NewRacingDiscord(reader, nil, "100")
	at := time.Now()
	s.now = func() time.Time { return at }
	handle := func(event *discordgo.InteractionCreate, want string) *racingFakeDiscord {
		t.Helper()
		c := new(racingFakeDiscord)
		if ok, err := s.Handle(t.Context(), c, event); !ok || err != nil || !c.private || !strings.Contains(c.text, want) || len(c.buttons) > 5 || len(utf16.Encode([]rune(c.text))) > 1990 {
			t.Fatalf("want %s, got %s (%v)", want, c.text, err)
		}
		return c
	}
	button := func(c *racingFakeDiscord, label string) string {
		t.Helper()
		for _, row := range c.buttons {
			items := row.(discordgo.ActionsRow).Components
			if len(items) > 5 {
				t.Fatal("too many buttons")
			}
			for _, item := range items {
				if b, ok := item.(discordgo.Button); ok && b.Label == label && len(b.CustomID) <= 100 {
					return b.CustomID
				}
			}
		}
		t.Fatalf("missing button %s", label)
		return ""
	}
	cmd := racingCommand("300", "race", "pedigree", pedigreeString("id", "P10000"))
	tree := handle(cmd, "3代血統表（現在の登録）")
	menu := tree.buttons[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if len(menu.Options) != 13 || strings.Count(tree.text, "P9982 ") != 2 || len(menu.CustomID) > 100 {
		t.Fatal(menu, tree.text)
	}
	handle(racingSelect(menu.CustomID, "P10"), "期限切れ")
	token := button(tree, "直接産駒")
	handle(racingClick("301", "905", token), "本人")
	if reader.requests != 1 {
		t.Fatal("read without permission")
	}
	first := handle(racingClick("300", "906", token), "1 / 1248 ページ")
	handle(racingClick("300", "907", button(first, "次へ")), "2 / 1248 ページ")
	handle(racingClick("300", "908", button(tree, "兄弟・片親共通")), "全兄弟")
	at = at.Add(2 * time.Minute)
	handle(racingClick("300", "909", button(first, "血統表へ")), "期限切れ")
	last := pedigreeListPage(d.Offspring, 1248, "直接産駒")
	if len(last.options) != 3 || last.options[2].Value != "P9979" || len(last.body) > 1990 {
		t.Fatal(last)
	}
	handle(racingCommand("300", "race", "pedigree", pedigreeString("id", "12")), "一方だけ")
	// 血統の他に現在名義・既存タブ・期間切替を残しても1行5個以内。
	reader.batch = usecase.RacingHorseProfiles{Horses: []usecase.RacingProfile{{ID: 12, Name: "カゼノシラベ", Parents: usecase.RacingParents{ID: 10000}, Owner: usecase.RacingOwnerRef{ID: 1, Name: "FRA"}}}}
	horse := handle(racingCommand("300", "race", "horse", &discordgo.ApplicationCommandInteractionDataOption{Name: "id", Type: discordgo.ApplicationCommandOptionInteger, Value: float64(12)}), "父 不明｜母 不明")
	for i, label := range []string{"馬主詳細（現在）", "距離・馬場", "競馬場・間隔", "直近4週に切替", "血統表（現在）"} {
		id := button(horse, label)
		if label == "血統表（現在）" {
			handle(racingClick("300", strconv.Itoa(920+i), id), "直接産駒 9979頭")
		}
	}
}
