package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/domain/repository"
)

// RacingOperationsStatus contains only operational data suitable for diagnostics.
type RacingOperationsStatus struct {
	Active          bool
	Mode            RacingMode
	FirstSlot       int
	ActivatedAt     time.Time
	FaultReason     string
	FirstWeek       string
	DatabaseTime    time.Time
	LatestRace      PublicFinanceRace
	NextRaceID      string
	NextScheduled   time.Time
	NextCancelled   bool
	ScheduleMissing bool
	WeeklyPending   bool
	WeeklyDueAt     time.Time
	DailyPending    bool
}

type RacingOperationsStore interface {
	ActivateOperations(context.Context, string) error
	OperationsStatus(context.Context) (RacingOperationsStatus, error)
	ActualScheduleInput(context.Context, string) (racing.Master, []racing.Schedule, time.Time, error)
	ConfirmActualSchedule(context.Context, racing.Schedule, time.Time, []racing.Schedule) error
}

type RacingOperations struct {
	masterDataReady atomic.Bool
	store           RacingOperationsStore
	finance         *RacingFinance
}

// NewRacingOperations uses the same finance transaction path for ordinary runs and recovery.
func NewRacingOperations(store RacingOperationsStore, finance *RacingFinance) *RacingOperations {
	return &RacingOperations{store: store, finance: finance}
}

func (o *RacingOperations) Activate(ctx context.Context, week string) error {
	if _, err := financeWeek(week); err != nil {
		return err
	}
	return o.store.ActivateOperations(ctx, week)
}

func (o *RacingOperations) Status(ctx context.Context) (RacingOperationsStatus, error) {
	return o.store.OperationsStatus(ctx)
}

// Reconcile advances a bounded number of durable transitions. Call again after
// an error or the next poll. Database state is authoritative after every call.
func (o *RacingOperations) Reconcile(ctx context.Context, admissions bool) (status RacingOperationsStatus, err error) {
	defer func() {
		if errors.Is(err, ErrFinanceInvariant) {
			if store, ok := o.store.(interface{ LatchRacingFault(context.Context) error }); ok {
				err = errors.Join(err, store.LatchRacingFault(ctx))
			}
		}
	}()
	// サーバー起動とCLIの再照合で共通。初回失敗時は次のポーリングで再試行。
	if !o.masterDataReady.Load() {
		if err := prepareRacingMasterData(ctx, o.store); err != nil {
			return status, err
		}
		o.masterDataReady.Store(true)
	}
	return o.reconcile(ctx, admissions)
}

func (o *RacingOperations) reconcile(ctx context.Context, admissions bool) (RacingOperationsStatus, error) {
	for step := 0; step < 64; step++ {
		status, err := o.Status(ctx)
		if err != nil || !status.Active {
			return status, err
		}
		allowAdmissions := admissions && status.Mode != RacingSuspended
		if status.WeeklyPending {
			if status.DatabaseTime.Before(status.WeeklyDueAt) {
				if allowAdmissions && status.DailyPending && !status.DatabaseTime.Before(mustOperationsWeek(status.FirstWeek)) {
					return status, o.finance.DailyLoans(ctx, status.DatabaseTime.In(financeJST).Format(financeDate))
				}
				return status, nil
			}
			if err := o.finance.WeeklySettlement(ctx, status.LatestRace.ID[:10]); err != nil {
				if o.progressed(ctx, status) {
					continue
				}
				return status, err
			}
			continue
		}
		if status.ScheduleMissing {
			if err := o.confirmNextWeek(ctx, status.NextRaceID[:10]); err != nil {
				if o.progressed(ctx, status) {
					continue
				}
				return status, err
			}
			continue
		}
		current := status.LatestRace
		if current.ID == status.NextRaceID {
			switch current.State {
			case BettingOpen:
				if status.DatabaseTime.Before(current.Cutoff) {
					return status, o.daily(ctx, status, allowAdmissions)
				}
				_, err = o.finance.Close(ctx, current.ID)
			case BettingClosed:
				if status.DatabaseTime.Before(current.Scheduled) {
					return status, o.daily(ctx, status, allowAdmissions)
				}
				_, err = o.finance.Start(ctx, current.ID)
				if errors.Is(err, ErrRaceCannotStart) {
					_, err = o.finance.CancelUnstarted(ctx, current.ID, "recovery start constraints")
				}
			case Running:
				_, err = o.finance.ConfirmResult(ctx, current.ID)
			case ResultConfirmed, Cancelled:
				_, err = o.finance.SettleRace(ctx, current.ID)
			default:
				return status, ErrFinanceInvariant
			}
			if err != nil {
				if o.progressed(ctx, status) {
					continue
				}
				return status, err
			}
			continue
		}
		if status.NextCancelled || !status.DatabaseTime.Before(status.NextScheduled.Add(-5*time.Minute)) {
			_, err = o.finance.CancelUnstarted(ctx, status.NextRaceID, "unavailable before betting cutoff")
		} else if allowAdmissions {
			_, err = o.finance.Open(ctx, status.NextRaceID)
		} else {
			return status, nil
		}
		if err != nil {
			if o.progressed(ctx, status) {
				continue
			}
			return status, err
		}
	}
	return o.Status(ctx)
}

func mustOperationsWeek(week string) time.Time {
	date, _ := financeWeek(week)
	return date
}

// A competing worker may have completed the same transition after the status
// read. Re-read durable state before deciding whether an error still applies.
func (o *RacingOperations) progressed(ctx context.Context, before RacingOperationsStatus) bool {
	after, err := o.Status(ctx)
	return err == nil && (after.LatestRace.ID != before.LatestRace.ID || after.LatestRace.State != before.LatestRace.State ||
		after.NextRaceID != before.NextRaceID || after.WeeklyPending != before.WeeklyPending ||
		after.ScheduleMissing != before.ScheduleMissing || after.Mode != before.Mode)
}

func (o *RacingOperations) daily(ctx context.Context, status RacingOperationsStatus, admissions bool) error {
	first, err := financeWeek(status.FirstWeek)
	if err != nil {
		return err
	}
	if !admissions || !status.DailyPending || status.DatabaseTime.Before(first) || status.NextScheduled.Before(racing.WeekStart(status.DatabaseTime)) {
		return nil
	}
	return o.finance.DailyLoans(ctx, status.DatabaseTime.In(financeJST).Format(financeDate))
}

func (o *RacingOperations) confirmNextWeek(ctx context.Context, week string) error {
	date, err := financeWeek(week)
	if err != nil {
		return err
	}
	master, history, previous, err := o.store.ActualScheduleInput(ctx, week)
	if err != nil {
		return err
	}
	digest := sha256.Sum256([]byte(fmt.Sprintf("racing schedule:%d:%s", master.Seed, week)))
	seed := int64(binary.LittleEndian.Uint64(digest[:8]))
	schedule, err := racing.GenerateScheduleVersion(ctx, master, date, seed, history, racing.DefaultScheduleVersion(master.Version), nil)
	if err != nil {
		return err
	}
	err = o.store.ConfirmActualSchedule(ctx, schedule, previous, history)
	if errors.Is(err, repository.ErrRacingWeekExists) {
		return nil
	}
	return err
}
