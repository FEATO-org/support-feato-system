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
	var batch RacingHorseProfiles
	err := s.store.View(ctx, func(tx RacingReadSnapshot) error {
		batch.RaceID, batch.AsOf = raceID, tx.Now()
		profiles, err := racingProfileBatch(tx, &batch.RacingAsOf, false)
		if err != nil {
			return err
		}
		for _, p := range profiles {
			batch.Horses = append(batch.Horses, *p)
		}
		slices.SortFunc(batch.Horses, func(a, b RacingProfile) int {
			if raceID != "" {
				return cmp.Compare(a.Target.Number, b.Target.Number)
			}
			return cmp.Compare(a.ID, b.ID)
		})
		return nil
	})
	if err != nil {
		return RacingHorseProfiles{}, err
	}
	return batch, nil
}

func racingProfileBatch(tx RacingReadSnapshot, scope *RacingAsOf, trainer bool) (map[int]*RacingProfile, error) {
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
		trainers := map[int]string{}
		for _, t := range master.Trainers {
			trainers[t.ID] = t.Name
			if trainer {
				profiles[t.ID] = &RacingProfile{ID: t.ID, Name: t.Name}
			}
		}
		for _, h := range master.Horses {
			if trainer {
				if t := profiles[h.TrainerID]; t != nil {
					t.Horses = append(t.Horses, h.Name)
				}
			} else {
				profiles[h.ID] = &RacingProfile{ID: h.ID, Name: h.Name, Sex: h.Sex, Division: h.Division,
					TrainerID: h.TrainerID, Trainer: trainers[h.TrainerID]}
			}
		}
	} else if err := racingTargetProfiles(tx, scope, profiles); err != nil {
		return nil, err
	}

	scope.FourWeeks = racingWeekPeriod(scope.AsOf)
	scope.FourWeeks.From = scope.FourWeeks.From.AddDate(0, 0, -21)
	err := walkRacingStarts(tx, scope, func(s RacingStart) {
		id := s.HorseID
		if trainer {
			id = s.TrainerID
		}
		if p := profiles[id]; p != nil {
			p.observe(scope.FourWeeks, s)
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
			TrainerID: e.Trainer.ID, Trainer: e.Trainer.Name, Target: &t}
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
