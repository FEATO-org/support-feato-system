package usecase

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// RacingAsOf is the public boundary shared by a race's entrants. It deliberately
// does not contain a card: the target may already have a result when opened.
type RacingAsOf struct {
	RaceID, RaceName, Grade string
	AsOf, Scheduled         time.Time
	FourWeeks               RacingPeriod
	Provisional             bool
	MissingConfirmation     int
	Course                  RacingCourse
	CourseNames             map[int]string
}

type RacingHorseProfiles struct {
	RacingAsOf
	Horses []RacingProfile
}

func (b RacingHorseProfiles) Horse(id int) (RacingProfile, bool) {
	for _, h := range b.Horses {
		if h.ID == id {
			return h, true
		}
	}
	return RacingProfile{}, false
}

var ErrRacingOpeningUnknown = errors.New("race opening time unavailable")

// HorseProfiles returns current profiles in ID order or, with a race ID, only
// that field in saddlecloth order. One read-only snapshot, one history walk.
func (s *RacingRead) HorseProfiles(ctx context.Context, raceID string) (RacingHorseProfiles, error) {
	return s.horseProfiles(ctx, raceID, false)
}

// 現在の馬詳細だけ父母を追加。過去の発売時点を扱う経路や新聞の集計には混ぜない。
func (s *RacingRead) CurrentHorseProfiles(ctx context.Context) (RacingHorseProfiles, error) {
	return s.horseProfiles(ctx, "", true)
}

func (s *RacingRead) horseProfiles(ctx context.Context, raceID string, parents bool) (RacingHorseProfiles, error) {
	var batch RacingHorseProfiles
	err := s.store.View(ctx, func(tx RacingReadSnapshot) error {
		batch.RaceID, batch.AsOf = raceID, tx.Now()
		profiles, err := racingProfileBatch(tx, &batch.RacingAsOf, nil)
		if err != nil {
			return err
		}
		if err := profileOwnerNames(tx, batch.RacingAsOf, profiles); err != nil {
			return err
		}
		if parents {
			if err := profileParents(tx, profiles); err != nil {
				return err
			}
		}
		batch.Horses = sortedRacingHorses(profiles, raceID)
		return nil
	})
	if err != nil {
		return RacingHorseProfiles{}, err
	}
	return batch, nil
}

func sortedRacingHorses(profiles map[int]*RacingProfile, raceID string) []RacingProfile {
	var horses []RacingProfile
	for _, p := range profiles {
		horses = append(horses, *p)
	}
	slices.SortFunc(horses, func(a, b RacingProfile) int {
		if raceID != "" {
			return cmp.Compare(a.Target.Number, b.Target.Number)
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return horses
}

// 調教師・新聞で使う場合だけ厩舎の集計先も渡し、馬と同じ時点・同じ履歴走査で算出する。
func racingProfileBatch(tx RacingReadSnapshot, scope *RacingAsOf, trainers *racingTrainerBatch) (map[int]*RacingProfile, error) {
	profiles := map[int]*RacingProfile{}
	scope.CourseNames = map[int]string{}
	if scope.RaceID == "" {
		master, err := tx.Master()
		if err != nil {
			return nil, err
		}
		for _, c := range master.Courses {
			scope.CourseNames[c.ID] = c.Name
		}
		stables := map[int]racing.Trainer{}
		for _, t := range master.Trainers {
			stables[t.ID] = t
			if trainers != nil {
				trainers.register(t.ID, t.Name, publicTrainerType(t.Type))
			}
		}
		for _, h := range master.Horses {
			t := stables[h.TrainerID]
			profiles[h.ID] = &RacingProfile{ID: h.ID, Name: h.Name, Sex: h.Sex, Division: h.Division,
				TrainerID: h.TrainerID, Trainer: t.Name, TrainerType: publicTrainerType(t.Type)}
		}
	} else if err := racingTargetProfiles(tx, scope, profiles); err != nil {
		return nil, err
	} else if trainers != nil {
		for _, h := range profiles {
			trainers.register(h.TrainerID, h.Trainer, h.TrainerType)
		}
	}

	scope.FourWeeks = racingWeekPeriod(scope.AsOf)
	scope.FourWeeks.From = scope.FourWeeks.From.AddDate(0, 0, -21)
	err := walkRacingStarts(tx, scope, func(s RacingStart, gate racingGateObservation) {
		if p := profiles[s.HorseID]; p != nil {
			p.observe(scope.FourWeeks, s)
		}
		if trainers != nil {
			trainers.observe(scope.FourWeeks, s, gate)
		}
	})
	return profiles, err
}

// 発売後は保存した出走馬・担当者・予定発走だけを読む。今のマスターや
// 実発走（遅延を含む）、結果、購入者、精算・配送の進捗を予想に持ち込まない。
func racingTargetProfiles(tx RacingReadSnapshot, scope *RacingAsOf, profiles map[int]*RacingProfile) error {
	week, slot, err := splitFinanceRaceID(scope.RaceID)
	if err != nil {
		return err
	}
	r, err := tx.Race(scope.RaceID)
	switch {
	case errors.Is(err, ErrFinanceMissing):
		scope.Provisional = true
		r, err = racingUnopenedTarget(tx, week, slot)
		if err != nil {
			return err
		}
		if !r.Scheduled.After(scope.AsOf) {
			// A missing historical row is not an upcoming race: using now would leak later results.
			return ErrRacingOpeningUnknown
		}
	case err != nil:
		return err
	case r.PreActivationSkip || r.State == Cancelled || r.State == Refunded:
		return ErrRacingCancelled
	case r.OpenedAt.IsZero() || r.OpenedAt.After(scope.AsOf) || !r.OpenedAt.Before(r.Scheduled):
		return ErrRacingOpeningUnknown
	default:
		scope.AsOf = r.OpenedAt
	}
	in := r.Input
	if in == nil || in.RaceID != scope.RaceID || r.ID != scope.RaceID || r.Scheduled.IsZero() ||
		in.Race.Cancelled || in.Course.ID <= 0 || in.Course.ID != in.Race.CourseID || !racingFieldValid(in) {
		return ErrFinanceInvariant
	}
	scope.RaceName, scope.Grade, scope.Scheduled = in.Race.Name, in.Race.Grade, r.Scheduled
	scope.Course = publicRacingCourse(in.Course)
	if racing.SupportsMasterVersion(r.MasterVersion) {
		scope.Course.Surface = "芝"
	}
	scope.CourseNames[in.Course.ID] = in.Course.Name

	terms, _ := racingTerms(in, r.Conditions, r.Odds, r.Scheduled, scope.AsOf)
	for _, e := range in.Entries {
		h := e.Horse
		t := terms[h.ID]
		profiles[h.ID] = &RacingProfile{ID: h.ID, Name: h.Name, Sex: h.Sex, Division: h.Division,
			TrainerID: e.Trainer.ID, Trainer: e.Trainer.Name, TrainerType: publicTrainerType(e.Trainer.Type), Target: &t}
	}
	return nil
}

// 発売前は確定番組に紐づくマスターだけで暫定表示する。抽選・値付けはしない。
func racingUnopenedTarget(tx RacingReadSnapshot, week string, slot int) (FinanceRace, error) {
	schedule, err := tx.Schedule(week)
	if err != nil {
		return FinanceRace{}, err
	}
	if slot > len(schedule.Races) || schedule.Week.In(financeJST).Format(financeDate) != week {
		return FinanceRace{}, ErrFinanceMissing
	}
	race := schedule.Races[slot-1]
	if race.Cancelled {
		return FinanceRace{}, ErrRacingCancelled
	}
	reader, ok := tx.(interface {
		MasterForWeek(string) (racing.Master, error)
	})
	if !ok {
		return FinanceRace{}, ErrFinanceState
	}
	master, err := reader.MasterForWeek(week)
	if err != nil {
		return FinanceRace{}, err
	}
	in := &racing.EngineInput{RaceID: FinanceRaceID(week, slot), Race: race}
	for _, c := range master.Courses {
		if c.ID == race.CourseID {
			in.Course = c
		}
	}
	for _, e := range race.Entries {
		for _, h := range master.Horses {
			if h.ID != e.HorseID {
				continue
			}
			for _, t := range master.Trainers {
				if t.ID == h.TrainerID {
					in.Entries = append(in.Entries, racing.EngineEntry{Horse: h, Trainer: t, Number: e.Number})
				}
			}
		}
	}
	return FinanceRace{ID: in.RaceID, Scheduled: race.Start, MasterVersion: master.Version, Input: in}, nil
}
