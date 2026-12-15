package infrastructure

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/db/sqlc"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

func TestHistoricalReadDistinguishesZeroFromMissing(t *testing.T) {
	var row usecase.FinanceRace
	frozen := []byte(`{"Conditions":[{"HorseID":1,"PreviousStart":"0001-01-01T00:00:00Z"},{"HorseID":2},{"HorseID":3,"PreviousStart":null}]}`)
	result := []byte(`{"Phases":[{"Name":"early","Horses":[{"HorseID":1,"Style":0},{"HorseID":2},{"HorseID":3,"Style":null}]}]}`)
	mustFinance(t, decodeRacingReadEvidence(&row, frozen, result))
	if row.Conditions[0].PreviousStartUnknown || !row.Conditions[1].PreviousStartUnknown || !row.Conditions[2].PreviousStartUnknown {
		t.Fatal("missing previous start was treated as a debut")
	}
	states := row.Result.Phases[0].Horses
	if states[0].Style != 0 || states[1].Style >= 0 || states[2].Style >= 0 {
		t.Fatal("missing style was treated as a front runner")
	}
}

type racingProfileYear struct {
	master           racing.Master
	horses           map[int]racing.Horse
	starts           map[int]int
	lastID           string
	lastHorse, total int
	lastOpened       time.Time
}

const profileWeeks = 52

// Whole-year read benchmark on actual persisted, four-market snapshots. This
// fixture writes to a dedicated local P5 test schema only. No scheduler, bets,
// deliveries or external Discord connection are involved.
func seedRacingProfileYear(t *testing.T, db *sql.DB) racingProfileYear {
	t.Helper()
	db.SetMaxOpenConns(1) // keep session counters on the measured connection
	ctx := t.Context()
	master, err := racing.GenerateMasterVersion(7301, racing.V9MasterVersion)
	mustFinance(t, err)
	// 馬主導入前の年次実績を再現する。過去の発走を現在のFRAに帰属させない。
	rawMaster, err := json.Marshal(master)
	mustFinance(t, err)
	mustFinance(t, sqlc.New(db).CreateRacingMaster(ctx, sqlc.CreateRacingMasterParams{GenerationSeed: master.Seed, GenerationVersion: master.Version, Snapshot: string(rawMaster)}))
	horses, trainers, courses := map[int]racing.Horse{}, map[int]racing.Trainer{}, map[int]racing.Course{}
	for _, h := range master.Horses {
		horses[h.ID] = h
	}
	for _, tr := range master.Trainers {
		trainers[tr.ID] = tr
	}
	for _, c := range master.Courses {
		courses[c.ID] = c
	}
	profile, err := racing.NewStandardProfile("R4X1", "B")
	mustFinance(t, err)
	const weeks = profileWeeks
	week := time.Date(2024, 1, 1, 0, 0, 0, 0, usecase.RacingJST())
	previous := map[int]time.Time{}
	var schedules []racing.Schedule
	var lastID string
	var lastHorse int
	var lastOpened time.Time
	starts, total := map[int]int{}, 0
	for i := range weeks {
		schedule, err := racing.GenerateScheduleVersion(ctx, master, week, int64(100+i), schedules, racing.SlotScheduleVersion, nil)
		mustFinance(t, err)
		raw, err := json.Marshal(schedule)
		mustFinance(t, err)
		key := week.Format(racingDate)
		mustFinance(t, sqlc.New(db).CreateRacingSchedule(ctx, sqlc.CreateRacingScheduleParams{
			WeekKey: key, GenerationVersion: schedule.Version, GenerationSeed: schedule.Seed, Snapshot: string(raw),
		}))
		tx, err := db.BeginTx(ctx, nil)
		mustFinance(t, err)
		for slot, race := range schedule.Races {
			id := usecase.FinanceRaceID(key, slot+1)
			if race.Cancelled {
				t.Fatalf("unexpected cancellation %s", id)
			}
			in := &racing.EngineInput{RaceID: id, Race: race, Course: courses[race.CourseID], EngineVersion: racing.EngineVersion,
				ConfigVersion: racing.EngineConfigVersion2, Seed: int64(14*i + slot)}
			row := usecase.FinanceRace{ID: id, Week: key, Slot: slot + 1, State: usecase.ResultConfirmed,
				Scheduled: race.Start, OpenedAt: race.Start.Add(-time.Hour), ActualStart: race.Start, Input: in,
				MasterVersion: master.Version, ScheduleVersion: schedule.Version, ResultID: "result:" + id}
			for _, e := range race.Entries {
				h := horses[e.HorseID]
				tr := trainers[h.TrainerID]
				var prior *time.Time
				if t0, ok := previous[h.ID]; ok {
					prior = &t0
				}
				c, err := racing.DrawSlotCondition(race.Start, prior, tr.Traits, int64(h.ID)+in.Seed)
				mustFinance(t, err)
				in.Entries = append(in.Entries, racing.EngineEntry{Number: e.Number, Horse: h, Trainer: tr, Condition: c.Condition})
				row.Conditions = append(row.Conditions, usecase.FinanceCondition{HorseID: h.ID, PreviousStart: previous[h.ID], Snapshot: c})
				previous[h.ID] = race.Start
				starts[h.ID]++
				total++
			}
			odds, err := racing.CalculateOdds(*in)
			mustFinance(t, err)
			mustFinance(t, racing.FreezeCertifiedOdds(&odds, racing.StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true}, profile))
			result, err := racing.RunRace(*in)
			mustFinance(t, err)
			row.Odds, row.Result = &odds, &result
			store := racingFinanceTx{tx: tx, ctx: ctx, now: race.Start.Add(time.Second)}
			mustFinance(t, store.SaveRace(row))
			if i != weeks-1 || slot != len(schedule.Races)-1 {
				row.State, row.SettledAt = usecase.Settled, race.Start.Add(time.Minute)
				mustFinance(t, store.SaveRace(row))
			}
			lastID, lastOpened = id, row.OpenedAt
			lastHorse = in.Entries[0].Horse.ID
		}
		mustFinance(t, tx.Commit())
		schedules = append(schedules, schedule)
		if len(schedules) > 8 {
			schedules = schedules[1:]
		}
		week = week.AddDate(0, 0, 7)
	}
	mustFinance(t, NewRacingRepository(db).PrepareRacingOwners(ctx))
	return racingProfileYear{master: master, horses: horses, starts: starts, lastID: lastID, lastHorse: lastHorse, total: total, lastOpened: lastOpened}
}

func profileSelects(t *testing.T, db *sql.DB) int {
	t.Helper()
	var key string
	var n int
	mustFinance(t, db.QueryRowContext(t.Context(), "SHOW SESSION STATUS LIKE 'Com_select'").Scan(&key, &n))
	return n
}

func TestHorseProfilesMariaDB(t *testing.T) {
	db := p5Database(t, "SFS_RACING_HORSE_TEST_DSN")
	year := seedRacingProfileYear(t, db)
	ctx := t.Context()
	reads := NewRacingReadRepository(db)
	service := usecase.NewRacingRead(reads)
	begin := time.Now()
	walked := 0
	mustFinance(t, reads.View(ctx, func(tx usecase.RacingReadSnapshot) error {
		return tx.WalkRaces(usecase.RacingPeriod{}, func(row usecase.FinanceRace) error {
			if row.ResultReadyAt.IsZero() || !row.ResultReadyAt.Equal(row.ActualStart.Add(time.Second)) {
				t.Fatal("confirmation confused with settlement")
			}
			walked++
			return nil
		})
	}))
	t.Logf("WalkRaces: %d races, %d starts, %s", walked, year.total, time.Since(begin))
	if walked != profileWeeks*14 {
		t.Fatalf("incomplete walk: %d", walked)
	}
	for _, id := range []string{"", year.lastID} {
		before := profileSelects(t, db)
		begin = time.Now()
		b, err := service.HorseProfiles(ctx, id)
		elapsed := time.Since(begin)
		mustFinance(t, err)
		delta := profileSelects(t, db) - before
		t.Logf("race=%q: %d profiles, %d SELECT, %s", id, len(b.Horses), delta, elapsed)
		if delta != 5 {
			t.Fatalf("expected clock + master/target + one live walk + one generated history walk + one ownership batch; got %d", delta)
		}
		if id == "" && len(b.Horses) != len(year.master.Horses) || id != "" && (len(b.Horses) < 4 || !b.AsOf.Equal(year.lastOpened) || b.Provisional) {
			t.Fatal("wrong field or as-of boundary")
		}
		for _, h := range b.Horses {
			want := year.starts[h.ID]
			if id != "" {
				want--
			}
			if h.Total.Starts != want || h.Total.Styles.Observed != want || len(h.Recent) != 5 || h.Total.PlaceStarts == 0 ||
				id != "" && (h.Recent[0].RaceID == id || h.Target == nil || h.Target.OddsTenths == 0) {
				t.Fatalf("horse %d: starts=%d expected=%d", h.ID, h.Total.Starts, want)
			}
		}
	}
	// Real slash-command dispatch, service, repeatable-read repository and
	// persistent prompt claims; only Discord transport is replaced.
	discord := interfaces.NewRacingDiscord(service, nil, "100")
	discord.SetPromptDB(db)
	client := new(horseProfileClient)
	reads.clock = func(ctx context.Context, tx *sql.Tx) (time.Time, error) {
		if !client.private {
			t.Fatal("history scan began before private acknowledgment")
		}
		return financeDatabaseTime(ctx, tx)
	}
	event := &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{
		ID: "901", GuildID: "100", ChannelID: "200", Member: &discordgo.Member{User: &discordgo.User{ID: "300"}},
		Type: discordgo.InteractionApplicationCommand, Data: discordgo.ApplicationCommandInteractionData{
			Name: "race", Options: []*discordgo.ApplicationCommandInteractionDataOption{
				{Name: "horse", Type: discordgo.ApplicationCommandOptionSubCommand, Options: []*discordgo.ApplicationCommandInteractionDataOption{
					{Name: "id", Type: discordgo.ApplicationCommandOptionInteger, Value: float64(year.lastHorse)},
					{Name: "race-id", Type: discordgo.ApplicationCommandOptionString, Value: year.lastID},
				}},
			},
		},
	}}
	started := time.Now()
	ok, err := discord.Handle(ctx, client, event)
	mustFinance(t, err)
	if !ok || !client.private || !strings.Contains(client.text, "発売時点") || !strings.Contains(client.text, year.lastID) ||
		!strings.Contains(client.text, year.horses[year.lastHorse].Name) || !strings.Contains(client.text, "直近5走") || len(client.buttons) != 1 {
		t.Fatal("could not open historical horse profile")
	}
	t.Logf("slash: ack=%s complete=%s", client.ack.Sub(started), time.Since(started))
	button := client.buttons[0].(discordgo.ActionsRow).Components[0].(discordgo.Button)
	event.ID, event.Type = "902", discordgo.InteractionMessageComponent
	event.Data = discordgo.MessageComponentInteractionData{ComponentType: discordgo.ButtonComponent, CustomID: button.CustomID}
	client.private = false
	ok, err = discord.Handle(ctx, client, event)
	mustFinance(t, err)
	if !ok || !client.private || !strings.Contains(client.text, year.lastID) || !strings.Contains(client.text, "天候不明") || !strings.Contains(client.text, "★") {
		t.Fatal("persistent tab lost original race")
	}
}

type horseProfileClient struct {
	private bool
	ack     time.Time
	text    string
	buttons []discordgo.MessageComponent
}

func (c *horseProfileClient) Acknowledge(_ context.Context, _ *discordgo.Interaction, private bool) error {
	c.private, c.ack = private, time.Now()
	return nil
}
func (c *horseProfileClient) Edit(_ context.Context, _ *discordgo.Interaction, text string, buttons []discordgo.MessageComponent) error {
	c.text, c.buttons = text, buttons
	return nil
}
