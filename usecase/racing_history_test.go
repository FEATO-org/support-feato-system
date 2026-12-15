package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

func historyTestBasis(t *testing.T, version string) RacingHistoryBasis {
	t.Helper()
	master, err := racing.GenerateMasterVersion(7301, version)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(master)
	if err != nil {
		t.Fatal(err)
	}
	return RacingHistoryBasis{Master: master, MasterDigest: RacingHistoryDigest(raw),
		Now:      time.Date(2026, 12, 16, 12, 0, 0, 0, financeJST),
		Boundary: RacingHistoryBoundary{ManagedWeek: "2026-12-14", ManagedSlot: 6, FirstSchedule: "2026-12-07"}}
}

func TestHistoryBoundaries(t *testing.T) {
	b := historyTestBasis(t, racing.DefaultMasterVersion)
	req := RacingHistoryRequest{Weeks: 1}
	first, before, err := b.HistoryWindow(req)
	if err != nil || first.Format(financeDate) != "2026-11-30" || before.Format(financeDate) != "2026-12-07" {
		t.Fatal("did not respect preconfirmed programs", err)
	}
	b.Boundary.FirstStart = first.Add(-time.Minute)
	if _, end, err := b.HistoryWindow(req); err != nil || !end.Equal(first.AddDate(0, 0, -7)) {
		t.Fatal("earlier actual start not respected", err)
	}
	for _, bad := range []RacingHistoryRequest{{Weeks: 1, Before: "2026-12-14"}, {Weeks: 1, Before: "2026-11-24"},
		{Weeks: 1, Before: "2026-12-21"}, {Weeks: 1, Before: "bad"}, {Weeks: -1}, {Weeks: MaxRacingHistoryWeeks + 1}, {}} {
		if _, _, err = b.HistoryWindow(bad); err == nil {
			t.Fatalf("accepted unsafe period: %+v", bad)
		}
	}
	b.Boundary = RacingHistoryBoundary{}
	if _, _, err = b.HistoryWindow(req); err == nil {
		t.Fatal("no initial boundary silently inferred")
	}
	req.Before = "2026-12-21"
	if _, _, err = b.HistoryWindow(req); err == nil {
		t.Fatal("future date accepted")
	}
	req.Before = "2026-12-14"
	if _, _, err = b.HistoryWindow(req); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = PlanRacingHistory(ctx, b, req); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel not propagated: %v", err)
	}
}

func TestHistoryDeterministicReplay(t *testing.T) {
	for _, weeks := range []int{1, 13, 52, 104} {
		t.Run(fmt.Sprint(weeks), func(t *testing.T) {
			b := historyTestBasis(t, racing.DefaultMasterVersion)
			req := RacingHistoryRequest{Weeks: weeks, Seed: 20261201}
			start := time.Now()
			plan, err := PlanRacingHistory(t.Context(), b, req)
			if err != nil {
				t.Fatal(err)
			}
			r := plan.Report
			t.Logf("%d weeks, %d races, %d cancelled, %d starts; generation %s", weeks, r.Races, r.Cancelled, r.Starts, time.Since(start))
			again, err := PlanRacingHistory(t.Context(), b, req)
			if err != nil || !reflect.DeepEqual(plan, again) {
				t.Fatal("non-deterministic program/input/output", err)
			}
			raw, _ := json.Marshal(b.Master)
			if r.MasterDigest != RacingHistoryDigest(raw) || r.Slots != 14*weeks || len(plan.Races) != r.Races || r.Slots != r.Races+r.Cancelled ||
				r.Versions.Schedule != racing.DefaultScheduleVersion(b.Master.Version) || !r.ResultsValidated || !r.ScheduleValidated ||
				r.Samples.ByWeather["unknown"].Starts != r.Starts || r.Samples.ByWeather["unknown"].Wins != r.Races ||
				len(r.Samples.ByHorse) != len(b.Master.Horses) || r.Overlap != "none" || r.Action != "dry-run" {
				t.Fatal("incorrect manifest or sample totals")
			}
			replayHistoryPlan(t, b.Master, plan)
		})
	}
}

// 保存形式から通常の検証・調子抽選・固定評価・エンジンを再生し、全着順、
// 着差、イベントとフェーズを含む完全一致を確認する。実開催の再生ではない。
func replayHistoryPlan(t *testing.T, master racing.Master, plan RacingHistoryPlan) {
	t.Helper()
	var history []racing.Schedule
	var i, starts int
	last := map[int]time.Time{}
	seen := map[string]bool{}
	for _, w := range plan.Weeks {
		var schedule racing.Schedule
		if json.Unmarshal([]byte(w.Snapshot), &schedule) != nil || racing.ValidateSchedule(master, schedule, history) != nil {
			t.Fatalf("invalid schedule %s", w.Week)
		}
		history = appendRacingSchedule(history, schedule)
		for slot, planned := range schedule.Races {
			if planned.Cancelled {
				continue
			}
			row := plan.Races[i]
			i++
			if row.ID != RacingHistoryIDPrefix+FinanceRaceID(w.Week, slot+1) || seen[row.ID] ||
				!planned.Start.Equal(row.Start) || row.Week != w.Week || row.Slot != slot+1 ||
				row.InputDigest != RacingHistoryDigest([]byte(row.Frozen)) || row.ResultDigest != RacingHistoryDigest([]byte(row.Result)) {
				t.Fatalf("inconsistent slot %s", row.ID)
			}
			seen[row.ID] = true
			var f racingFrozenInput
			if json.Unmarshal([]byte(row.Frozen), &f) != nil || !reflect.DeepEqual(planned, f.Input.Race) ||
				f.MasterVersion != master.Version || f.Input.RaceID != row.ID || f.Odds.Standard != nil {
				t.Fatalf("invalid frozen input %s", row.ID)
			}
			for n, c := range f.Conditions {
				e := f.Input.Entries[n]
				prev := last[e.Horse.ID]
				var prior *time.Time
				if !prev.IsZero() {
					prior = &prev
					if racing.NextRaceSlot(prev).Equal(row.Start) || prev.In(financeJST).Format(financeDate) == row.Start.In(financeJST).Format(financeDate) {
						t.Fatal("cross-week rest violation", row.ID)
					}
				}
				snapshot, err := racing.DrawSlotCondition(row.Start, prior, e.Trainer.Traits, c.Seed)
				if err != nil || snapshot != c.Snapshot || snapshot.Condition != e.Condition || c.HorseID != e.Horse.ID || !c.PreviousStart.Equal(prev) {
					t.Fatal("wrong previous actual start or redraw", row.ID, err)
				}
				last[e.Horse.ID] = row.Start
				starts++
			}
			odds, err := racing.CalculateOdds(f.Input)
			if err != nil || !reflect.DeepEqual(odds, f.Odds) {
				t.Fatal("incorrect frozen evaluation", row.ID, err)
			}
			result, err := racing.RunRace(f.Input)
			raw, encodeErr := json.Marshal(result)
			if err != nil || encodeErr != nil || string(raw) != row.Result || len(result.Phases) != 5 || len(result.Finish) != len(planned.Entries) {
				t.Fatal("replay differs", row.ID, err)
			}
		}
	}
	if len(plan.Races) != i || starts != plan.Report.Starts {
		t.Fatal("incomplete batch")
	}
}

func TestHistoryPriorAndApproval(t *testing.T) {
	b := historyTestBasis(t, racing.LegacyMasterVersion)
	req := RacingHistoryRequest{Weeks: 2, Seed: -22}
	whole, err := PlanRacingHistory(t.Context(), b, req)
	if err != nil {
		t.Fatal(err)
	}
	if whole.Report.Versions.Schedule != racing.LegacyScheduleVersion {
		t.Fatal("legacy version lost")
	}
	older := whole.Weeks[0]
	var prev racing.Schedule
	if err = json.Unmarshal([]byte(older.Snapshot), &prev); err != nil {
		t.Fatal(err)
	}
	req.Weeks = 1
	b.Previous = []racing.Schedule{prev}
	later, err := PlanRacingHistory(t.Context(), b, req)
	if err != nil || later.Weeks[0] != whole.Weeks[1] || !reflect.DeepEqual(later.Races, whole.Races[len(whole.Races)-len(later.Races):]) {
		t.Fatal("prior-batch continuity lost", err)
	}
	for _, change := range []func(*RacingHistoryBasis){
		func(b *RacingHistoryBasis) { b.MasterDigest = strings.Repeat("a", 64) },
		func(b *RacingHistoryBasis) { b.Boundary.ManagedSlot++ },
		func(b *RacingHistoryBasis) { b.Previous = nil },
	} {
		changed := b
		change(&changed)
		if err = later.Report.CheckWindow(changed, req); !errors.Is(err, ErrHistoryChanged) {
			t.Fatal("accepted stale plan", err)
		}
	}
	b.Batches = []RacingHistoryReceipt{whole.Report.RacingHistoryReceipt}
	if err = later.Report.CheckWindow(b, req); !errors.Is(err, ErrHistoryOverlap) {
		t.Fatal("accepted partial overlap", err)
	}
	// 空標本や極端な勝率を理由に抽選をやり直したり、0走を0%にしない。
	s := newHistorySamples(b.Master)
	for range 20 {
		addHistorySample(s.ByHorse, 1, true)
	}
	if s.ByHorse[1].Wins != 20 || *s.ByHorse[1].WinRate != 1 || s.ByHorse[2].WinRate != nil || s.ByGoing["heavy"].Starts != 0 {
		t.Fatal("biased samples were normalized")
	}
}
