package interfaces

import (
	"context"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

// 通常の Card 等を実装した読み手を渡さず、生成履歴だけでページを移動できることを検証。
type historyOnlyReader struct {
	racingDiscordReader
	card  usecase.PublicRacingCard
	reads int
}

func (r *historyOnlyReader) HistoryResult(_ context.Context, id string) (usecase.PublicRacingCard, error) {
	r.reads++
	if id != r.card.ID {
		return usecase.PublicRacingCard{}, usecase.ErrFinanceMissing
	}
	return r.card, nil
}

func TestHistoryResultPrivatePages(t *testing.T) {
	card := narrationStartCard(8)
	card.ID = usecase.RacingHistoryIDPrefix + card.ID
	card.Result.RaceID, card.State = card.ID, ""
	for i := range 120 {
		card.Result.Events = append(card.Result.Events, racing.PublicEngineEvent{Phase: "finish", Type: "duel", HorseID: card.Entries[i%8].HorseID})
	}
	reader := &historyOnlyReader{card: card}
	d := NewRacingDiscord(reader, nil, "100")
	c := new(racingFakeDiscord)
	send := func(event *discordgo.InteractionCreate, want string) {
		t.Helper()
		ok, err := d.Handle(t.Context(), c, event)
		if !ok || err != nil || !c.private || !strings.Contains(c.text, want) || len(utf16.Encode([]rune(c.text))) > 2000 {
			t.Fatalf("invalid private page: %s %v", c.text, err)
		}
	}
	send(racingCommand("300", "race", "result", &discordgo.ApplicationCommandInteractionDataOption{Name: "race-id", Type: discordgo.ApplicationCommandOptionString, Value: card.ID}), "生成履歴（馬券発売なし） "+card.ID+" | 1 /")
	token := racingButton(t, c)
	send(racingClick("301", "911", token), "期限切れ")
	send(racingClick("300", "912", token), "生成履歴（馬券発売なし） "+card.ID+" | 2 /")
	if reader.reads != 2 {
		t.Fatal("foreign actor reached history reader")
	}
}
