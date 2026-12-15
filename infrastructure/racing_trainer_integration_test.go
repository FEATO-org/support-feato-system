package infrastructure

import (
	"context"
	"database/sql"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

func TestTrainerEventPresenceOnRead(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		missing bool
	}{{"{}", true}, {`{"Events":null}`, true}, {`{"Events":[]}`, false}} {
		var row usecase.FinanceRace
		mustFinance(t, decodeRacingReadEvidence(&row, nil, []byte(tc.raw)))
		if row.Result == nil || (row.Result.Events == nil) != tc.missing {
			t.Fatal("legacy event absence confused with explicit empty list")
		}
	}
}

func TestTrainerProfilesMariaDB(t *testing.T) {
	db := p5Database(t, "SFS_RACING_TRAINER_TEST_DSN")
	year := seedRacingProfileYear(t, db)
	ctx := t.Context()
	reads := NewRacingReadRepository(db)
	service := usecase.NewRacingRead(reads)
	// 生成した実エンジンの保存結果を直接数え、公開DTOの抽出結果と突き合わせる。
	var observed, delayed, timedTenths, attempts, recovered int
	mustFinance(t, reads.View(ctx, func(tx usecase.RacingReadSnapshot) error {
		return tx.WalkRaces(usecase.RacingPeriod{}, func(r usecase.FinanceRace) error {
			if r.Result.Events != nil {
				observed += len(r.Result.Finish)
			}
			for _, e := range r.Result.Events {
				switch e.Type {
				case "start_delay":
					delayed++
					timedTenths += int(math.Round(e.Value * 10))
				case "recovery_success":
					attempts++
					recovered++
				case "recovery_failure":
					attempts++
				}
			}
			return nil
		})
	}))
	trainerID := year.horses[year.lastHorse].TrainerID
	var trainerName, label string
	for _, id := range []string{"", year.lastID} {
		before := profileSelects(t, db)
		start := time.Now()
		b, err := service.TrainerProfiles(ctx, id)
		elapsed := time.Since(start)
		mustFinance(t, err)
		delta := profileSelects(t, db) - before
		g := b.AllStables.Total.Gate
		t.Logf("race=%q: %d horses, %d trainers, %d SELECT, %s; starts=%d observed=%d delayed=%d timed=%d recovered=%d/%d",
			id, len(b.Horses), len(b.Trainers), delta, elapsed, b.AllStables.Total.Starts, g.Observed, g.Delayed, g.Timed, g.Recovered, g.RecoveryAttempts)
		if delta != 4 {
			t.Fatalf("expected clock + master/target + one live walk + one generated history walk; got %d", delta)
		}
		if id == "" {
			if b.AllStables.Total.Starts != year.total || len(b.Trainers) != 10 || len(b.Horses) != 40 ||
				g.Observed != observed || g.Delayed != delayed || g.Timed != delayed || delayed == 0 ||
				g.RecoveryAttempts != attempts || g.Recovered != recovered || attempts == 0 ||
				*g.MeanDelaySeconds() != float64(timedTenths)/float64(10*delayed) {
				t.Fatal("gate or observation mismatch")
			}
		} else if b.AllStables.Total.Starts != year.total-len(b.Horses) || b.Provisional || !b.AsOf.Equal(year.lastOpened) {
			t.Fatal("opening lookup included target, or used current time")
		}
		seen := 0
		for _, tr := range b.Trainers {
			assigned := b.Assigned(tr.ID)
			seen += len(assigned)
			if id == "" && len(assigned) != 4 || len(assigned) == 0 || tr.Type.Label() == "不明" {
				t.Fatal("profile missing type or roster")
			}
			want := 0
			for h, n := range year.starts {
				if year.horses[h].TrainerID == tr.ID {
					want += n
				}
			}
			if id != "" {
				want -= len(assigned)
			}
			if tr.Total.Starts != want || len(tr.Recent) != 5 {
				t.Fatalf("trainer %d: %d starts, expected %d", tr.ID, tr.Total.Starts, want)
			}
		}
		if seen != len(b.Horses) {
			t.Fatal("some entrants missing from trainer lists")
		}
		target, found := b.Trainer(trainerID)
		if !found {
			t.Fatal("target trainer missing")
		}
		trainerName, label = target.Name, target.Type.Label()
	}

	client := new(horseProfileClient)
	reads.clock = func(ctx context.Context, tx *sql.Tx) (time.Time, error) {
		if !client.private {
			t.Fatal("history scan began before private acknowledgment")
		}
		return financeDatabaseTime(ctx, tx)
	}
	// 受付以外は実際の永続トークンと読み取りを経由。ページ操作は別インスタンスで行う。
	event := &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{
		ID: "910", GuildID: "100", ChannelID: "200", Member: &discordgo.Member{User: &discordgo.User{ID: "300"}},
		Type: discordgo.InteractionApplicationCommand, Data: discordgo.ApplicationCommandInteractionData{
			Name: "race", Options: []*discordgo.ApplicationCommandInteractionDataOption{
				{Name: "trainer", Type: discordgo.ApplicationCommandOptionSubCommand, Options: []*discordgo.ApplicationCommandInteractionDataOption{
					{Name: "id", Type: discordgo.ApplicationCommandOptionInteger, Value: float64(trainerID)},
					{Name: "race-id", Type: discordgo.ApplicationCommandOptionString, Value: year.lastID},
				}},
			},
		},
	}}
	for _, action := range []string{"出遅れ率", "今回の担当馬"} {
		discord := interfaces.NewRacingDiscord(service, nil, "100")
		discord.SetPromptDB(db)
		client.private = false
		start := time.Now()
		ok, err := discord.Handle(ctx, client, event)
		mustFinance(t, err)
		t.Logf("%s ack=%s complete=%s", action, client.ack.Sub(start), time.Since(start))
		if !ok || !client.private || !strings.Contains(client.text, "発売時点") || !strings.Contains(client.text, year.lastID) ||
			!strings.Contains(client.text, trainerName) || !strings.Contains(client.text, label) || !strings.Contains(client.text, action) {
			t.Fatal("trainer tab lost historical context")
		}
		if action == "出遅れ率" {
			if len(client.buttons) == 0 {
				t.Fatal("missing trainer controls")
			}
			button := client.buttons[0].(discordgo.ActionsRow).Components[0].(discordgo.Button)
			event.ID, event.Type = "911", discordgo.InteractionMessageComponent
			event.Data = discordgo.MessageComponentInteractionData{ComponentType: discordgo.ButtonComponent, CustomID: button.CustomID}
		}
	}
}
