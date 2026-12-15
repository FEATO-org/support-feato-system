package usecase

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// 同名の別人、型不明、現在とは異なる担当を含める。
func trainerFixture(t *testing.T, id string, at time.Time, rank int, trainerIDs ...int) FinanceRace {
	t.Helper()
	row := horseFixture(t, id, at, len(trainerIDs), rank, 0, "3")
	for i, trainer := range trainerIDs {
		e := &row.Input.Entries[i]
		e.Trainer.ID, e.Horse.TrainerID = trainer, trainer
		e.Trainer.Type = map[int]string{17: "standard", 18: "individual", 19: "hidden_legacy_type"}[trainer]
	}
	return row
}

func TestTrainerAsOfAndAggregation(t *testing.T) {
	const id = "2026-12-14/01"
	open := time.Date(2026, 12, 14, 9, 0, 0, 0, RacingJST())
	from := racing.WeekStart(open).AddDate(0, 0, -21)
	s := &horseSnapshot{now: open.AddDate(0, 0, 14), master: horseMaster()}
	s.master.Trainers[0].Type = "individual"
	s.master.Trainers = append(s.master.Trainers, racing.Trainer{ID: 18, Name: "現厩舎", Type: "standard"},
		racing.Trainer{ID: 19, Name: "型不明", Type: "hidden_legacy_type", Traits: []string{"gate", "recovery"}})
	s.master.Horses[0].TrainerID = 18
	s.target = trainerFixture(t, id, open.Add(time.Hour), 4, 17, 18, 17, 18)
	s.target.Input.Entries[0].Horse.Division = 1
	slices.Reverse(s.target.Input.Entries)
	s.rows = []FinanceRace{
		trainerFixture(t, "old", from.Add(-time.Microsecond), 1, 17, 17, 18, 18),
		trainerFixture(t, "boundary", from, 2, 17, 18, 17, 18),
		trainerFixture(t, "ready", open.Add(-3*time.Hour), 3, 17, 17, 18, 19),
		trainerFixture(t, "late", open.Add(-2*time.Hour), 3, 17, 17, 18, 18),
		trainerFixture(t, "unknown", open.Add(-time.Hour), 3, 17, 17, 18, 18),
		s.target,
	}
	s.rows[0].Input.ConfigVersion, s.rows[0].Result.ConfigVersion = "1", "1"
	s.rows[0].Conditions[0].Snapshot.Condition = 1 // 同じ文言を異なる内部段階で使用。
	s.rows[1].Input.Race.Distance, s.rows[1].Input.Race.Going, s.rows[1].Input.Race.Division = 2000, "good", 2
	s.rows[1].Input.Course.ID, s.rows[1].Input.Race.CourseID, s.rows[1].Input.Course.Direction = 2, 2, "right"
	s.rows[1].Conditions[0].Snapshot.Version = "2"
	s.rows[1].Conditions[2].PreviousStart = time.Time{}
	s.rows[2].Conditions[0].Snapshot.Comment = ""
	s.rows[2].Input.Entries[0].Horse.Name = "改名前"
	s.rows[2].ResultReadyAt, s.rows[2].SettledAt, s.rows[2].State = open, open.Add(time.Hour), Settled
	s.rows[3].ResultReadyAt = open.Add(time.Microsecond)
	s.rows[4].ResultReadyAt = time.Time{}
	oldCard := s.rows[2].public()
	slices.Reverse(s.rows)
	read := NewRacingRead(s)
	b, err := read.TrainerProfiles(t.Context(), id)
	if err != nil || s.views != 1 || s.walks != 1 || b.MissingConfirmation != 1 || !b.AsOf.Equal(open) ||
		!b.FourWeeks.From.Equal(from) || b.Provisional || len(b.Horses) != 4 || len(b.Trainers) != 2 {
		t.Fatalf("combined projection: %v, %+v views=%d, walks=%d", err, b.RacingAsOf, s.views, s.walks)
	}
	p, ok := b.Trainer(17)
	other, ok2 := b.Trainer(18)
	_, extra := b.Trainer(19)
	h, found := b.Horse(1)
	assigned := b.Assigned(17)
	if !ok || !ok2 || extra || !found || p.Type.Label() != "標準型" || other.Type.Label() != "個性型" ||
		p.Name != other.Name || h.TrainerType != p.Type || h.TrainerID != 17 || len(assigned) != 2 ||
		assigned[0].Target.Number != 1 || assigned[1].Target.Number != 3 || assigned[0].Division != 1 ||
		assigned[1].Division != 2 || h.Total.Starts != 3 || h.Target.Interval != 72*time.Hour {
		t.Fatal("roster or type was joined by name, overwritten by current master or not in card order")
	}
	m := p.Total
	if m.Starts != 6 || m.Wins != 1 || m.Seconds != 3 || m.Thirds != 2 || m.Others != 0 || m.Grades["G2"] != 1 ||
		p.FourWeeks.Starts != 4 || p.FourWeeks.Wins != 0 || p.FourWeeks.ByHorse[2].Starts != 1 ||
		len(p.Recent) != 5 || p.Recent[0].HorseID != 2 || p.Recent[1].HorseID != 1 || p.Recent[0].RaceID != "ready" ||
		other.Total.Starts != 5 || b.AllStables.Total.Starts != 12 || b.AllStables.FourWeeks.Starts != 8 ||
		*b.AllStables.Total.Rates().Win != .25 || *m.Rates().TopTwo != 4.0/6 || *m.Rates().TopThree != 1 {
		t.Fatalf("wrong stable records: %+v, all=%+v", m.RacingRecord, b.AllStables.Total.RacingRecord)
	}
	if m.ByHorse[1].Starts != 3 || m.ByHorse[1].Name != "改名前" || m.ByHorse[2].Starts != 2 ||
		m.ByHorse[3].Starts != 1 || m.ByHorse[4].Starts != 0 || m.ByRest[""].Starts != 1 ||
		m.ByRest[racing.RestDebut].Starts != 1 || m.ByRest[racing.RestStandard].Starts != 4 ||
		m.ByComment["1"]["当時のコメント"].Starts != 4 || m.ByComment["2"]["当時のコメント"].Starts != 1 ||
		m.ByComment[""][""].Starts != 1 || m.ByDivision[2].Starts != 2 || m.ByHorseDivision[2].Starts != 6 ||
		m.ByDistance[0].Starts != 4 || m.ByMeters[2000].Starts != 2 || m.ByDirection["right"].Starts != 2 ||
		m.ByCourse[2].Starts != 2 || m.ByGoing["good"].Starts != 2 || m.ByWeather[""].Starts != 6 {
		t.Fatal("wrong independent conditions, comment version or frozen horse ownership")
	}
	s.master.Horses[0].Name = "後日の馬名"
	s.now = s.now.AddDate(0, 0, 21)
	s.target.Result = nil
	again, err := read.TrainerProfiles(t.Context(), id)
	if err != nil || !reflect.DeepEqual(b, again) {
		t.Fatal("historical snapshot changed after opening")
	}
	cur, err := read.TrainerProfiles(t.Context(), "")
	current, _ := cur.Trainer(17)
	legacy, _ := cur.Trainer(19)
	if err != nil || current.Type.Label() != "個性型" || legacy.Type.Label() != "不明" || legacy.Type != "" ||
		len(cur.Assigned(17)) != 8 || current.Total.ByHorse[1].Starts != 6 || cur.Assigned(18)[0].Name != "後日の馬名" {
		t.Fatal("present affiliation reattributed previous results or inferred type")
	}
	ranks, err := read.RacingRanking(t.Context(), true)
	if err != nil || len(ranks) != 2 || ranks[0].Starts != 11 || ranks[1].Starts != 12 {
		t.Fatalf("legacy ranking denominator or threshold: %+v %v", ranks, err)
	}
	for _, value := range []any{b, cur, oldCard} {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		for _, fragment := range []string{"Seed", "83017301", "Abilities", "StylePrimary", "Condition", "Traits",
			"private_trait", "hidden_legacy_type", "Rating", "Probability", "Position", "Stamina", "55.827", "92.8291", "Certificate", "User"} {
			if strings.Contains(string(raw), fragment) {
				t.Fatalf("nonpublic field: %s", fragment)
			}
		}
	}
}

func TestTrainerGateEvidence(t *testing.T) {
	for _, config := range []string{"1", "2"} {
		at := time.Date(2026, 12, 10, 9, 0, 0, 0, RacingJST())
		row := horseFixture(t, "old", at, 8, 2, 0, "1")
		row.Result.ConfigVersion, row.Input.ConfigVersion = config, config
		event := func(h int, phase, kind string, value float64) racing.EngineEvent {
			return racing.EngineEvent{HorseID: h, Phase: phase, Type: kind, Value: value}
		}
		row.Result.Events = []racing.EngineEvent{
			event(1, "start", "start_delay", .30000000000000004), event(1, "start", "start_delay", .3),
			event(1, "early", "recovery_success", 19.393), event(1, "early", "recovery_success", 0),
			event(2, "start", "start_delay", .25), event(2, "early", "recovery_failure", .2),
			event(3, "start", "start_delay", 1), event(3, "early", "flow", 0),
			event(4, "start", "start_delay", .4), event(4, "start", "start_delay", .6),
			event(4, "early", "recovery_success", .4), event(4, "early", "recovery_failure", .4),
			event(5, "straight", "fade", 19.393), event(7, "early", "recovery_failure", .7),
			event(8, "early", "start_delay", .5),
		}
		s := &horseSnapshot{now: at.Add(time.Hour), master: horseMaster(), rows: []FinanceRace{row}}
		b, err := NewRacingRead(s).TrainerProfiles(t.Context(), "")
		if err != nil {
			t.Fatal(err)
		}
		tr, _ := b.Trainer(17)
		g := tr.Total.Gate
		if g.Observed != 6 || g.Delayed != 4 || g.Timed != 2 || g.RecoveryAttempts != 2 || g.Recovered != 1 ||
			*g.MeanDelaySeconds() != .65 || *g.RecoveryRate() != .5 || *g.DelayRate() != 4.0/6 ||
			g != tr.FourWeeks.Gate || g != b.AllStables.Total.Gate {
			t.Fatalf("gate: %+v", g)
		}
		raw, err := json.Marshal(b)
		if err != nil || strings.Contains(string(raw), "19.393") || strings.Contains(string(raw), "start_delay") {
			t.Fatal("private raw event data disclosed")
		}
	}
}

func TestTrainerGateMissingAndInvalid(t *testing.T) {
	r := &racing.EngineResult{EngineVersion: "1", ConfigVersion: "2", Finish: []racing.EngineFinish{{HorseID: 1}}}
	read := func() RacingGateRecord {
		var g RacingGateRecord
		g.observe(observedRacingGates(r)[1], false)
		return g
	}
	missing := read()
	if missing.Observed != 0 || missing.DelayRate() != nil || missing.MeanDelaySeconds() != nil || missing.RecoveryRate() != nil {
		t.Fatal("missing records became zeroes")
	}
	r.Events = []racing.EngineEvent{{}}
	if read().Observed != 0 {
		t.Fatal("missing event fields were accepted")
	}
	r.Events = []racing.EngineEvent{}
	if g := read(); g.Observed != 1 || *g.DelayRate() != 0 || g.MeanDelaySeconds() != nil || g.RecoveryRate() != nil {
		t.Fatal("explicit empty list or missing denominator")
	}
	for _, n := range []float64{0, -.2, .15, .45, 1.1, math.NaN(), math.Inf(1)} {
		r.Events = []racing.EngineEvent{{HorseID: 1, Phase: "start", Type: "start_delay", Value: n}}
		if g := read(); g.Delayed != 1 || g.Timed != 0 || g.MeanDelaySeconds() != nil || g.RecoveryRate() != nil {
			t.Fatalf("invalid timing counted: %v", n)
		}
	}
	r.ConfigVersion = "other"
	if read().Observed != 0 {
		t.Fatal("unknown config interpreted")
	}
	r.EngineVersion, r.ConfigVersion = "other", "1"
	if read().Observed != 0 {
		t.Fatal("unknown engine interpreted")
	}
}

func TestTrainerCardAndProvisionalBoundary(t *testing.T) {
	const id = "2026-12-14/01"
	open := time.Date(2026, 12, 14, 9, 0, 0, 0, RacingJST())
	row := trainerFixture(t, id, open.Add(time.Hour), 3, 17, 17, 18, 19)
	s := &horseSnapshot{now: open.Add(-time.Hour), master: horseMaster(), linked: horseMaster(),
		schedule: racing.Schedule{Week: racing.WeekStart(open), Races: []racing.Race{row.Input.Race}}}
	s.linked.Trainers[0].Name, s.linked.Trainers[0].Type = "番組の担当者", "individual"
	read := NewRacingRead(s)
	b, err := read.TrainerProfiles(t.Context(), id)
	p, ok := b.Trainer(17)
	if err != nil || !ok || !b.Provisional || !b.AsOf.Equal(s.now) || p.Name != "番組の担当者" ||
		p.Type.Label() != "個性型" || len(b.Assigned(17)) != 4 || b.Horses[0].Target.Comment != "" || b.Horses[0].Target.OddsTenths != 0 {
		t.Fatal("unopened lookup failed or disclosed future conditions")
	}
	card, err := cardFor(s, s.schedule, 1, s.linked)
	if err != nil || card.Entries[0].TrainerType.Label() != "個性型" {
		t.Fatal("scheduled card did not show known type")
	}
	s.target, s.now = row, open
	card, err = read.Card(t.Context(), id)
	if err != nil || card.Entries[0].TrainerType.Label() != "標準型" || card.Entries[2].TrainerType.Label() != "個性型" ||
		card.Entries[3].TrainerType.Label() != "不明" || card.Entries[3].TrainerType != "" {
		t.Fatal("opened card did not use frozen and sanitized types")
	}
	s.target.OpenedAt = time.Time{}
	if _, err = read.TrainerProfiles(t.Context(), id); !errors.Is(err, ErrRacingOpeningUnknown) {
		t.Fatal("missing opening inferred")
	}
	s.target.State = Cancelled
	if _, err = read.TrainerProfiles(t.Context(), id); !errors.Is(err, ErrRacingCancelled) {
		t.Fatal("cancelled target accepted")
	}
}

func TestTrainerGeneratedImportAndWeightedComparison(t *testing.T) {
	const id = "2026-12-14/01"
	open := time.Date(2026, 12, 14, 9, 0, 0, 0, RacingJST())
	target := trainerFixture(t, id, open.Add(time.Hour), 1, 17, 18, 18, 18)
	actual := trainerFixture(t, "real", open.Add(-time.Hour), 1, 17, 18, 18, 18)
	actual.Result.Events = []racing.EngineEvent{{HorseID: 1, Phase: "start", Type: "start_delay", Value: .2}}
	s := &horseHistoryStore{horseSnapshot: &horseSnapshot{now: open.Add(72 * time.Hour), target: target, rows: []FinanceRace{actual}}}
	history := func(key string, start, imported time.Time) RacingHistoryRace {
		r := trainerFixture(t, "history:"+key, start, 1, 17, 18, 18, 18)
		r.Result.Events = []racing.EngineEvent{}
		return RacingHistoryRace{ID: r.ID, Start: start, ImportedAt: imported, Input: r.Input, Conditions: r.Conditions, Odds: r.Odds, Result: r.Result}
	}
	first := history("a", open.AddDate(0, 0, -60), open)
	s.history = []RacingHistoryRace{first, first, history("same", actual.Scheduled, open),
		history("late", open.AddDate(0, 0, -50), open.Add(time.Microsecond))}
	b, err := NewRacingRead(s).TrainerProfiles(t.Context(), id)
	p, _ := b.Trainer(17)
	m := b.AllStables.Total
	if err != nil || s.calls != 1 || s.views != 1 || s.walks != 1 || m.Starts != 8 || m.Generated != 4 ||
		m.Gate.Observed != 8 || m.Gate.Generated != 4 || *m.Gate.DelayRate() != .125 ||
		p.Total.Starts != 2 || p.Total.Generated != 1 || p.Total.ByHorse[1].Generated != 1 ||
		p.Total.ByComment["1"]["当時のコメント"].Generated != 1 || *p.Total.Gate.DelayRate() != .5 ||
		*p.Total.Gate.MeanDelaySeconds() != .2 || p.Total.Gate.RecoveryRate() != nil ||
		p.FourWeeks.Starts != 1 || m.PlaceStarts != 0 || !p.Recent[1].Generated {
		t.Fatalf("history or weighted denominator: %v, %+v", err, m.RacingRecord)
	}
}
