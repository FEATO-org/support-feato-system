package usecase

import (
	"errors"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

type RacingMode string

const (
	RacingUnconfigured RacingMode = "UNCONFIGURED"
	RacingConfigured   RacingMode = "CONFIGURED"
	RacingReady        RacingMode = "READY"
	RacingActive       RacingMode = "ACTIVE"
	RacingSuspended    RacingMode = "SUSPENDED"
	RacingFaulted      RacingMode = "FAULTED"
)

type RacingSettings struct {
	GuildID, ChannelID, RoleID   string
	Notifications, RoleSync      bool
	Revision                     int64
	UpdatedAt, NotificationSince time.Time
}

type RacingAdminActor struct {
	GuildID, UserID, InteractionID string
}

type RacingActivation struct {
	Week                 string
	Slot, Skipped, Races int
}

type RacingPermission struct {
	Mode                     RacingMode
	FirstWeek                string
	ActivatedAt, LoanStartAt time.Time
}

func (p RacingPermission) CanJoin() bool {
	return p.Mode == RacingReady || p.Mode == RacingActive
}

func (p RacingPermission) CanCollect() bool {
	return p.Mode == RacingActive || p.Mode == RacingSuspended
}

func (p RacingPermission) CanLend(midnight time.Time) bool {
	return p.Mode == RacingActive && !midnight.Before(p.LoanStartAt)
}

func racingPermission(tx RacingFinanceTx) (RacingPermission, error) {
	if policy, ok := tx.(interface {
		RacingPermission() (RacingPermission, error)
	}); ok {
		return policy.RacingPermission()
	}
	return RacingPermission{Mode: RacingActive}, nil
}

func requireRaceProcessing(tx RacingFinanceTx) error {
	p, err := racingPermission(tx)
	if err != nil {
		return err
	}
	if !p.CanCollect() {
		return ErrFinanceState
	}
	return nil
}

func RacingLoanStart(activated, weekStart, resumed time.Time) time.Time {
	first := activated
	if weekStart.After(first) {
		first = weekStart
	}
	if resumed.After(first) {
		first = resumed
	}
	day := first.In(financeJST)
	midnight := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, financeJST)
	if first.After(midnight) {
		midnight = midnight.AddDate(0, 0, 1)
	}
	return midnight
}

// RacingFirstScheduleWeek identifies the first candidate week, before accounting
// for slots cancelled in a confirmed program.
func RacingFirstScheduleWeek(now time.Time) time.Time {
	week := racing.WeekStart(now)
	if !now.Before(week.AddDate(0, 0, 6).Add(20*time.Hour + 55*time.Minute)) {
		return week.AddDate(0, 0, 7)
	}
	return week
}

func RacingActivationForSchedule(now time.Time, schedule racing.Schedule) (RacingActivation, error) {
	if len(schedule.Races) != 14 || !schedule.Week.Equal(racing.WeekStart(schedule.Week)) {
		return RacingActivation{}, ErrFinanceInvariant
	}
	out := RacingActivation{Week: schedule.Week.In(financeJST).Format(financeDate)}
	for i, race := range schedule.Races {
		if race.Cancelled || !now.Before(race.Start.Add(-5*time.Minute)) {
			continue
		}
		if out.Slot == 0 {
			out.Slot, out.Skipped = i+1, i
		}
		out.Races++
	}
	if out.Slot == 0 {
		return out, ErrBettingClosed
	}
	return out, nil
}

var ErrRacingConfirmationChanged = errors.New("racing activation changed since confirmation")
