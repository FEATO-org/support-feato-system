package usecase

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/domain/repository"
)

const masterScreenWeeks = 52

type Racing struct {
	repo repository.Racing
}

type RacingInitialization struct {
	RequestedSeed int64
	Attempt       int
	Screen        RacingMetrics
	Master        racing.Master
}

func NewRacing(repo repository.Racing) *Racing {
	return &Racing{repo: repo}
}

// InitializeRacing screens candidates before any database operation that could
// modify the master. The selected seed can also reproduce the master directly.
func (r *Racing) Initialize(ctx context.Context, seed int64, dryRun bool) (RacingInitialization, error) {
	if !dryRun {
		_, err := r.repo.Master(ctx)
		if err == nil {
			return RacingInitialization{}, repository.ErrRacingMasterExists
		}
		if !errors.Is(err, repository.ErrRacingMasterMissing) {
			return RacingInitialization{}, err
		}
	}
	initialization, err := ScreenRacingMaster(ctx, seed)
	if err != nil || dryRun {
		return initialization, err
	}
	return initialization, r.repo.Initialize(ctx, initialization.Master)
}

func ScreenRacingMaster(ctx context.Context, seed int64) (RacingInitialization, error) {
	random := rand.New(rand.NewSource(seed))
	candidateSeed := seed
	var lastErr error
	for attempt := 1; attempt <= 100; attempt++ {
		if err := ctx.Err(); err != nil {
			return RacingInitialization{}, err
		}
		master, err := racing.GenerateMaster(candidateSeed)
		if err == nil {
			metrics := newRacingMetrics()
			err = simulateRacingSeasons(ctx, master, candidateSeed, masterScreenWeeks, &metrics)
			if err == nil && metrics.FullWeeks == masterScreenWeeks && metrics.EligibilityViolations == 0 && metrics.RestViolations == 0 &&
				metrics.FourWeekRuns == masterScreenWeeks-3 && metrics.AllHorsesRan == metrics.FourWeekRuns {
				return RacingInitialization{
					RequestedSeed: seed, Attempt: attempt, Screen: metrics, Master: master,
				}, nil
			}
			if err == nil {
				err = fmt.Errorf("52-week screening: %d full weeks, %d invalid weeks, %d/%d four-week windows with every horse running",
					metrics.FullWeeks, metrics.InvalidWeeks, metrics.AllHorsesRan, metrics.FourWeekRuns)
			}
		}
		lastErr = err
		candidateSeed = random.Int63()
	}
	return RacingInitialization{}, fmt.Errorf("no racing master passed screening within 100 attempts: %w", lastErr)
}

func (r *Racing) ConfirmWeek(ctx context.Context, date time.Time, seed int64, dryRun bool) (racing.Schedule, error) {
	return r.ConfirmWeekVersion(ctx, date, seed, dryRun, racing.ScheduleVersion)
}

// ConfirmWeekVersion plans or confirms the next week using an explicit supported version.
func (r *Racing) ConfirmWeekVersion(ctx context.Context, date time.Time, seed int64, dryRun bool, version string) (racing.Schedule, error) {
	week := racing.WeekStart(date)
	if !date.Equal(week) {
		return racing.Schedule{}, errors.New("racing week must start on Monday at 00:00 JST")
	}
	master, err := r.repo.Master(ctx)
	if err != nil {
		return racing.Schedule{}, err
	}
	history, err := r.repo.RecentSchedules(ctx)
	if err != nil {
		return racing.Schedule{}, err
	}
	var previous time.Time
	if len(history) != 0 {
		previous = history[len(history)-1].Week
		for _, scheduled := range history {
			if week.Equal(scheduled.Week) {
				return racing.Schedule{}, repository.ErrRacingWeekExists
			}
		}
		if !week.Equal(previous.AddDate(0, 0, 7)) {
			return racing.Schedule{}, repository.ErrRacingNonconsecutiveWeek
		}
	}
	schedule, err := racing.GenerateScheduleVersion(ctx, master, week, seed, history, version, nil)
	if err != nil {
		return racing.Schedule{}, err
	}
	if err := racing.ValidateSchedule(master, schedule, history); err != nil {
		return racing.Schedule{}, fmt.Errorf("verify racing week before confirmation: %w", err)
	}
	if dryRun {
		return schedule, nil
	}
	return schedule, r.repo.Confirm(ctx, schedule, previous)
}
