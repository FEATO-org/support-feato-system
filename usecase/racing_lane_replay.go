package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// WalkR00 は実運用と同じ14枠の仮想番組を生成、または TestGenerateWeeklyProfile の
// R00 JSONL から指定週数だけ検証・再生する。各競走の入力は比較群間で読み取り専用とする。
// 定時発走、週・枠は0始まり。並びがずれた番組、17枠、欠落・中止は比較に含めない。
func WalkR00(ctx context.Context, seed int64, weeks int, schedules io.Reader, visit func(week, slot int, in racing.EngineInput) error) error {
	if weeks < 1 || weeks > 520 || visit == nil {
		return fmt.Errorf("expected 1..520 weeks and a visitor")
	}
	m, err := racing.GenerateMasterVersion(seed, racing.V9MasterVersion)
	if err != nil {
		return err
	}
	horses := map[int]racing.Horse{}
	trainers := map[int]racing.Trainer{}
	courses := map[int]racing.Course{}
	for _, h := range m.Horses {
		horses[h.ID] = h
	}
	for _, t := range m.Trainers {
		trainers[t.ID] = t
	}
	for _, c := range m.Courses {
		courses[c.ID] = c
	}
	last := map[int]time.Time{}
	rng := rand.New(rand.NewSource(seed))
	start := time.Date(2027, 1, 4, 0, 0, 0, 0, financeJST)
	var history []racing.Schedule
	var decoder *json.Decoder
	if schedules != nil {
		decoder = json.NewDecoder(schedules)
	}
	for week := range weeks {
		if err := ctx.Err(); err != nil {
			return err
		}
		date, weekSeed := start.AddDate(0, 0, week*7), rng.Int63()
		var s racing.Schedule
		if decoder == nil {
			s, err = racing.GenerateScheduleVersion(ctx, m, date, weekSeed, history, racing.SlotScheduleVersion, nil)
		} else {
			err = decoder.Decode(&s)
		}
		if err != nil {
			return fmt.Errorf("week %d: %w", week+1, err)
		}
		if s.Version != racing.SlotScheduleVersion || s.Seed != weekSeed || !s.Week.Equal(date) || len(s.Races) != 14 {
			return fmt.Errorf("wrong R00 schedule at week %d", week+1)
		}
		if err := racing.ValidateSchedule(m, s, history); err != nil {
			return fmt.Errorf("week %d: %w", week+1, err)
		}
		for slot, race := range s.Races {
			if race.Cancelled {
				return fmt.Errorf("cancelled R00 race at week %d slot %d", week+1, slot+1)
			}
			race.Start = race.Start.In(financeJST)
			in := racing.EngineInput{
				RaceID: FinanceRaceID(date.Format(financeDate), slot+1), Race: race, Course: courses[race.CourseID],
				EngineVersion: racing.EngineVersion, ConfigVersion: racing.EngineConfigVersion2,
				Seed: seasonDrawSeed(weekSeed, slot, 0, 1),
			}
			for _, e := range race.Entries {
				h := horses[e.HorseID]
				t := trainers[h.TrainerID]
				var previous *time.Time
				if prior, ok := last[h.ID]; ok {
					previous = &prior
				}
				condition, err := racing.DrawSlotCondition(race.Start, previous, t.Traits, seasonDrawSeed(weekSeed, slot, h.ID, 0))
				if err != nil {
					return err
				}
				in.Entries = append(in.Entries, racing.EngineEntry{Horse: h, Trainer: t, Number: e.Number, Condition: condition.Condition})
				last[h.ID] = race.Start
			}
			if err := visit(week, slot, in); err != nil {
				return fmt.Errorf("week %d slot %d: %w", week+1, slot+1, err)
			}
		}
		history = append(history, s)
		if len(history) > 8 {
			history = history[1:]
		}
	}
	return nil
}
