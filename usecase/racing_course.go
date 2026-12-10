package usecase

import (
	"context"
	"errors"
	"reflect"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// RacingCourse contains only public, structural information.
type RacingCourse struct {
	ID                       int
	Name, Direction, Surface string
	Straight                 int
	Corner, Slope            string
	Distances                []int
}

type RacingCourseContext struct {
	Course   RacingCourse
	RaceID   string
	Distance int
	Going    string
	// Frozen identifies a course saved with the race's own engine input.
	Frozen             bool
	DiffersFromCurrent bool
}

func publicRacingCourse(c racing.Course) RacingCourse {
	return RacingCourse{ID: c.ID, Name: c.Name, Direction: c.Direction, Straight: c.Straight, Corner: c.Corner, Slope: c.Slope, Distances: append([]int(nil), c.Distances...)}
}

// Courses uses the installed current master without walking racing history.
func (s *RacingRead) Courses(ctx context.Context) (out []RacingCourse, err error) {
	err = s.store.View(ctx, func(tx RacingReadSnapshot) error {
		master, err := tx.Master()
		if err != nil {
			return err
		}
		for _, c := range master.Courses {
			projected := publicRacingCourse(c)
			if racing.SupportsMasterVersion(master.Version) {
				projected.Surface = "芝"
			}
			out = append(out, projected)
		}
		return nil
	})
	return
}

func (s *RacingRead) CourseForRace(ctx context.Context, id string) (out RacingCourseContext, err error) {
	week, slot, err := splitFinanceRaceID(id)
	if err != nil {
		return out, err
	}
	err = s.store.View(ctx, func(tx RacingReadSnapshot) error {
		schedule, err := tx.Schedule(week)
		if err != nil {
			return err
		}
		if slot < 1 || slot > len(schedule.Races) {
			return ErrFinanceMissing
		}
		scheduled := schedule.Races[slot-1]
		race, err := tx.Race(id)
		if err != nil && !errors.Is(err, ErrFinanceMissing) {
			return err
		}
		var course racing.Course
		if err == nil && race.Input != nil {
			course = race.Input.Course
			if course.ID <= 0 || course.ID != race.Input.Race.CourseID || race.Input.RaceID != "" && race.Input.RaceID != id {
				return ErrFinanceInvariant
			}
			out.Distance, out.Going, out.Frozen = race.Input.Race.Distance, race.Input.Race.Going, true
			if racing.SupportsMasterVersion(race.MasterVersion) {
				out.Course.Surface = "芝"
			}
		} else {
			// The schedule links its master. Older unfrozen races have no
			// course snapshot, so the caller explicitly reports that limitation.
			reader, ok := tx.(interface {
				MasterForWeek(string) (racing.Master, error)
			})
			if !ok {
				return ErrFinanceState
			}
			master, err := reader.MasterForWeek(week)
			if err != nil {
				return err
			}
			for _, c := range master.Courses {
				if c.ID == scheduled.CourseID {
					course = c
					break
				}
			}
			out.Distance, out.Going = scheduled.Distance, scheduled.Going
			if racing.SupportsMasterVersion(master.Version) {
				out.Course.Surface = "芝"
			}
		}
		if course.ID <= 0 {
			return ErrFinanceMissing
		}
		surface := out.Course.Surface
		out.Course, out.RaceID = publicRacingCourse(course), id
		out.Course.Surface = surface
		current, err := tx.Master()
		if err != nil {
			return err
		}
		found := false
		for _, c := range current.Courses {
			if c.ID == course.ID {
				found = true
				comparison := publicRacingCourse(c)
				comparison.Surface = out.Course.Surface
				out.DiffersFromCurrent = !reflect.DeepEqual(out.Course, comparison)
				break
			}
		}
		if !found {
			out.DiffersFromCurrent = true
		}
		return nil
	})
	return
}
