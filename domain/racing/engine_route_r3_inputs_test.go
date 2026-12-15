package racing

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"time"
)

// usecaseの週次シミュレータと同一の調子/判定seed。価格を作る時点で
// 全候補から独立して決め、実験用の乱数用途と混ぜない。
func r3InputSeed(seed int64, slot, horse, purpose int) int64 {
	x := uint64(seed) ^ uint64(slot+1)*0x9e3779b97f4a7c15 ^ uint64(horse)*0xbf58476d1ce4e5b9 ^ uint64(purpose)*0x94d049bb133111eb
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return int64(x ^ (x >> 31))
}

func visitR3R00Inputs(ctx context.Context, src io.Reader, seed int64, limit int, visit func(EngineInput, int) error) error {
	if limit < 1 || limit > 520*14 {
		return fmt.Errorf("invalid R00 replay length")
	}
	m, err := GenerateMasterVersion(seed, V9MasterVersion)
	if err != nil {
		return err
	}
	horses, trainers, courses := map[int]Horse{}, map[int]Trainer{}, map[int]Course{}
	for _, h := range m.Horses {
		horses[h.ID] = h
	}
	for _, v := range m.Trainers {
		trainers[v.ID] = v
	}
	for _, v := range m.Courses {
		courses[v.ID] = v
	}
	rng := rand.New(rand.NewSource(seed))
	var decoder *json.Decoder
	if src != nil {
		decoder = json.NewDecoder(src)
	}
	start := time.Date(2027, 1, 4, 0, 0, 0, 0, jst)
	previous := make(map[int]time.Time, len(m.Horses))
	var history []Schedule
	races := 0
	for week := 0; races < limit; week++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		date, inputSeed := start.AddDate(0, 0, 7*week), rng.Int63()
		var s Schedule
		if decoder != nil {
			err = decoder.Decode(&s)
		} else {
			s, err = GenerateScheduleVersion(ctx, m, date, inputSeed, history, SlotScheduleVersion, nil)
		}
		if err != nil {
			return fmt.Errorf("week %d: %w", week+1, err)
		}
		if s.Version != SlotScheduleVersion || !s.Week.Equal(date) || s.Seed != inputSeed {
			return fmt.Errorf("unexpected cached week, version or seed at week %d", week+1)
		}
		if err := ValidateSchedule(m, s, history); err != nil {
			return fmt.Errorf("invalid standard schedule, week %d: %w", week+1, err)
		}
		for slot, r := range s.Races {
			if races == limit {
				break
			}
			r.Start = r.Start.In(jst)
			if r.Cancelled {
				return fmt.Errorf("cancelled R00 race")
			}
			in := EngineInput{RaceID: fmt.Sprintf("%s/%02d", date.Format("2006-01-02"), slot+1), Race: r,
				Course: courses[r.CourseID], EngineVersion: EngineVersion, ConfigVersion: EngineConfigVersion2,
				Seed: r3InputSeed(inputSeed, slot, 0, 1)}
			for _, entry := range r.Entries {
				h := horses[entry.HorseID]
				trainer := trainers[h.TrainerID]
				var prior *time.Time
				if last, ok := previous[h.ID]; ok {
					prior = &last
				}
				cond, err := DrawSlotCondition(r.Start, prior, trainer.Traits, r3InputSeed(inputSeed, slot, h.ID, 0))
				if err != nil {
					return fmt.Errorf("%s horse %d: %w", in.RaceID, h.ID, err)
				}
				in.Entries = append(in.Entries, EngineEntry{Horse: h, Trainer: trainer, Number: entry.Number, Condition: cond.Condition})
				previous[h.ID] = r.Start
			}
			if err := visit(in, week); err != nil {
				return err
			}
			races++
		}
		history = append(history, s)
		if len(history) > 8 {
			history = history[1:]
		}
	}
	if decoder != nil && limit == 520*14 {
		if err := decoder.Decode(&Schedule{}); err != io.EOF {
			return fmt.Errorf("extra or corrupt data in full schedule cache: %v", err)
		}
	}
	return nil
}
