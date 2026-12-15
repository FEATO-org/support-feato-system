package usecase

import (
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// 通常開催と生成履歴の共通入力。発売設定、開催状態、口座、購入実績は持たない。
// 調子の乱数源と前走の参照元は呼び出し側で分け、履歴作成で本番の乱数を消費しない。
type racingFrozenInput struct {
	MasterVersion string
	Input         racing.EngineInput
	Conditions    []FinanceCondition
	Odds          racing.OddsSnapshot
}

func freezeRacingInput(master racing.Master, id string, planned racing.Race, engineSeed int64,
	previous map[int]time.Time, conditionSeed func(int) (int64, error)) (racingFrozenInput, error) {
	in := racing.EngineInput{
		RaceID: id, Race: planned, EngineVersion: racing.EngineVersion, ConfigVersion: racing.EngineConfigVersion2, Seed: engineSeed,
	}
	for _, c := range master.Courses {
		if c.ID == planned.CourseID {
			in.Course = c
			break
		}
	}
	horses := make(map[int]racing.Horse, len(master.Horses))
	for _, h := range master.Horses {
		horses[h.ID] = h
	}
	trainers := make(map[int]racing.Trainer, len(master.Trainers))
	for _, t := range master.Trainers {
		trainers[t.ID] = t
	}
	var conditions []FinanceCondition
	for _, e := range planned.Entries {
		h, ok := horses[e.HorseID]
		t, knownTrainer := trainers[h.TrainerID]
		if !ok || !knownTrainer {
			return racingFrozenInput{}, ErrFinanceInvariant
		}
		var prior *time.Time
		if value, exists := previous[h.ID]; exists {
			prior = &value
		}
		seed, err := conditionSeed(h.ID)
		if err != nil {
			return racingFrozenInput{}, err
		}
		snapshot, err := racing.DrawSlotCondition(planned.Start, prior, t.Traits, seed)
		if err != nil {
			return racingFrozenInput{}, err
		}
		in.Entries = append(in.Entries, racing.EngineEntry{Horse: h, Trainer: t, Number: e.Number, Condition: snapshot.Condition})
		conditions = append(conditions, FinanceCondition{HorseID: h.ID, PreviousStart: previous[h.ID], Seed: seed, Snapshot: snapshot})
	}
	odds, err := racing.CalculateOdds(in)
	if err != nil {
		return racingFrozenInput{}, err
	}
	return racingFrozenInput{MasterVersion: master.Version, Input: in, Conditions: conditions, Odds: odds}, nil
}
