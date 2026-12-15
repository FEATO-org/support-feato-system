package infrastructure

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/domain/repository"
)

// 隔離DB専用。試験版は実番組の確認入口では拒否し、旧版の空名称を補記しない。
func TestRacingCalendarIsolationMariaDB(t *testing.T) {
	db := p5Database(t, "SFS_RACING_CALENDAR_TEST_DSN")
	ctx := t.Context()
	store := NewRacingRepository(db)
	master, err := racing.GenerateMasterVersion(7301, racing.V9MasterVersion)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Initialize(ctx, master); err != nil {
		t.Fatal(err)
	}
	week := racing.WeekStart(time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC))
	first, err := racing.GenerateScheduleVersion(ctx, master, week, 10, nil, racing.SlotScheduleVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Confirm(ctx, first, time.Time{}); err != nil {
		t.Fatal(err)
	}
	next, err := racing.GenerateScheduleVersion(ctx, master, week.AddDate(0, 0, 7), 11, []racing.Schedule{first}, racing.SlotScheduleVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"test-91-A", "test-91-B"} {
		trial := next
		trial.Version = v
		if err := store.Confirm(ctx, trial, week); err == nil {
			t.Fatal("preview version persisted")
		}
	}
	assertRacingConcurrentInsert(t, repository.ErrRacingWeekExists, func() error {
		return NewRacingRepository(db).Confirm(ctx, next, week)
	})
	stored, err := NewRacingRepository(db).RecentSchedules(ctx)
	if err != nil {
		t.Fatal(err)
	}
	original, err := json.Marshal([]racing.Schedule{first, next})
	if err != nil {
		t.Fatal(err)
	}
	actual, err := json.Marshal(stored)
	if err != nil || !bytes.Equal(actual, original) {
		t.Fatal("changed historical schedule")
	}
}
