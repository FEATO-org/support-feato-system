package infrastructure

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

// Discordの通信だけを代替し、各操作を新しいハンドラで受ける。
// 古い出走表から起動し、結果確定済みの対象競走自身と後日の記録を含まないことも確認する。
func TestPaperMariaDB(t *testing.T) {
	db := p5Database(t, "SFS_RACING_PAPER_TEST_DSN")
	year := seedRacingProfileYear(t, db)
	ctx := t.Context()
	repo := NewRacingReadRepository(db)
	service := usecase.NewRacingRead(repo)
	b, err := service.TrainerProfiles(ctx, year.lastID)
	mustFinance(t, err)
	if !b.AsOf.Equal(year.lastOpened) || b.AllStables.Total.Starts != year.total-len(b.Horses) {
		t.Fatal("incorrect as-of projection")
	}
	client := new(horseProfileClient)
	repo.clock = func(ctx context.Context, tx *sql.Tx) (time.Time, error) {
		if !client.private {
			t.Fatal("history scan before private acknowledgement")
		}
		return financeDatabaseTime(ctx, tx)
	}
	var sequence int
	click := func(race, label string, values ...string) {
		t.Helper()
		sequence++
		public := strings.HasPrefix(label, "投稿:")
		label = strings.TrimPrefix(label, "投稿:")
		rows := client.buttons
		if public {
			rows = interfaces.RacingPublicButtons(race)
		}
		data := discordgo.MessageComponentInteractionData{Values: values}
		for _, row := range rows {
			for _, component := range row.(discordgo.ActionsRow).Components {
				switch c := component.(type) {
				case discordgo.Button:
					if c.Label == label {
						data.CustomID, data.ComponentType = c.CustomID, discordgo.ButtonComponent
					}
				case discordgo.SelectMenu:
					if c.Placeholder == label {
						data.CustomID, data.ComponentType = c.CustomID, discordgo.SelectMenuComponent
					}
				}
			}
		}
		if data.CustomID == "" {
			t.Fatalf("missing %q", label)
		}
		event := &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{
			ID: fmt.Sprint(900 + sequence), GuildID: "100", ChannelID: "200", Member: &discordgo.Member{User: &discordgo.User{ID: "300"}},
			Type: discordgo.InteractionMessageComponent, Data: data,
			Message: &discordgo.Message{ChannelID: "200", GuildID: "100", Components: rows},
		}}
		want := 4 // DB時刻・対象競走・通常履歴・生成履歴。頭数・担当者数に依存しない。
		if !public {
			event.Message.Flags = discordgo.MessageFlagsEphemeral
			want++ // 期限・本人・競走固定の永続トークン照合
		}
		discord := interfaces.NewRacingDiscord(service, nil, "100")
		discord.SetPromptDB(db)
		client.private = false
		before := profileSelects(t, db)
		start := time.Now()
		ok, err := discord.Handle(ctx, client, event)
		elapsed := time.Since(start)
		mustFinance(t, err)
		delta := profileSelects(t, db) - before
		t.Logf("%s %s: %d SELECT, ack=%s complete=%s", race, label, delta, client.ack.Sub(start), elapsed)
		if !ok || !client.private || delta != want || !strings.Contains(client.text, race) || !strings.Contains(client.text, "発売時点") {
			t.Fatalf("unexpected private response: %s", client.text)
		}
	}
	click("2024-01-01/01", "投稿:競馬新聞")
	if strings.Contains(client.text, "%") || !strings.Contains(client.text, "N/A（0走）") {
		t.Fatal("first race newspaper contains later results")
	}
	click(year.lastID, "投稿:競馬新聞")
	if !strings.Contains(client.text, "今回条件・勝率") {
		t.Fatal("wrong first page")
	}
	click(year.lastID, "紙面を選択", "戦績")
	for _, h := range b.Horses {
		want := fmt.Sprintf("**%d番　%s**\n%d走", h.Target.Number, h.Name, year.starts[h.ID]-1)
		if !strings.Contains(client.text, want) {
			t.Fatalf("missing %q or own result included", want)
		}
	}
	click(year.lastID, "調教師詳細を開く", fmt.Sprintf("%s:%d", year.lastID, b.Horses[0].TrainerID))
	if !strings.Contains(client.text, "出遅れ率") {
		t.Fatal("missing trainer profile")
	}
	click(year.lastID, "競馬新聞に戻る")
	if !strings.Contains(client.text, "競馬新聞｜戦績") {
		t.Fatal("lost paper view after a restart")
	}

	// 詳細の往復と選択一覧もレプリカをまたいで、保存された担当と期間を維持する。
	h := b.Horses[0]
	horse := fmt.Sprintf("%s:%d", year.lastID, h.ID)
	trainer := fmt.Sprintf("%s:%d", year.lastID, h.TrainerID)
	click(year.lastID, "投稿:馬詳細")
	click(year.lastID, "出走馬を選択", horse)
	click(year.lastID, "担当調教師")
	if !strings.Contains(client.text, fmt.Sprintf("調教師ID %d", h.TrainerID)) {
		t.Fatalf("wrong trainer after a restart: %s", client.text)
	}
	click(year.lastID, "直近4週に切替")
	click(year.lastID, "今回の担当馬を選択", horse)
	if !strings.Contains(client.text, fmt.Sprintf("馬ID %d", h.ID)) || !strings.Contains(client.text, "**直近4週**") {
		t.Fatalf("lost assigned horse or period: %s", client.text)
	}
	click(year.lastID, "選択一覧に戻る")
	if !strings.Contains(client.text, "出走馬を選択") || !strings.Contains(client.text, "直近4週") {
		t.Fatal("lost original list")
	}
	click(year.lastID, "投稿:調教師詳細")
	click(year.lastID, "調教師を選択", trainer)
	click(year.lastID, "今回の担当馬を選択", horse)
	click(year.lastID, "選択一覧に戻る")
	if !strings.Contains(client.text, "調教師を選択") {
		t.Fatal("lost trainer list")
	}
	click(year.lastID, "競馬新聞")
	if !strings.Contains(client.text, "今回条件・勝率") {
		t.Fatal("lost card-to-paper link")
	}
}
