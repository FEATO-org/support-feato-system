package repository

import (
	"context"
	"errors"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

var (
	ErrRacingMasterExists       = errors.New("racing master is already initialized")
	ErrRacingMasterMissing      = errors.New("racing master is not initialized")
	ErrRacingWeekExists         = errors.New("racing week is already confirmed")
	ErrRacingHistoryChanged     = errors.New("racing history changed during generation")
	ErrRacingNonconsecutiveWeek = errors.New("racing weeks must be confirmed in chronological order without gaps")
)

// Racing stores immutable masters and complete weekly snapshots.
type Racing interface {
	Initialize(context.Context, racing.Master) error
	Master(context.Context) (racing.Master, error)
	// RecentSchedules returns the latest eight confirmed weeks in chronological order.
	RecentSchedules(context.Context) ([]racing.Schedule, error)
	// Confirm compares the latest week with previous (zero for first publication).
	Confirm(ctx context.Context, schedule racing.Schedule, previous time.Time) error
}
