package usecase

import (
	"strings"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// RacingHistorySource is optional on the same read snapshot. This is a source
// of completed observations only, not a finance or scheduling repository.
// A batch becomes visible at its actual, atomic import time, not its virtual date.
type RacingHistorySource interface {
	WalkRacingHistory(func(RacingHistoryRace) error) error
}

const RacingHistoryIDPrefix = "history:"

// RacingHistoryRace is private input to the projector, never a Discord DTO.
type RacingHistoryRace struct {
	ID                string
	Start, ImportedAt time.Time
	Input             *racing.EngineInput  `json:"-"`
	Conditions        []FinanceCondition   `json:"-"`
	Odds              *racing.OddsSnapshot `json:"-"`
	Result            *racing.EngineResult `json:"-"`
}

func validHistoryID(id string) bool {
	suffix, ok := strings.CutPrefix(id, RacingHistoryIDPrefix)
	if !ok || suffix == "" || len(id) > 80 {
		return false
	}
	for _, c := range suffix {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune(":-_/.", c)) {
			return false
		}
	}
	return true
}

func walkRacingStarts(tx RacingReadSnapshot, scope *RacingAsOf, visit func(RacingStart, racingGateObservation)) error {
	seen := map[string]bool{}
	occupied := map[int64]bool{}
	latestCourse := map[int]time.Time{}
	observe := func(row RacingHistoryRace, generated, scheduledOnly bool) {
		if seen[row.ID] || row.Input == nil || row.Input.RaceID != row.ID || row.Input.Race.Cancelled ||
			!racingFieldValid(row.Input) {
			return
		}
		if _, err := racingFinishOrder(row.ID, row.Input, row.Result); err != nil {
			return // 一部の着順だけを採用せず、矛盾した競走全体を除外する。
		}
		seen[row.ID] = true
		c := row.Input.Course
		if row.Start.After(latestCourse[c.ID]) && c.Name != "" && c.ID != scope.Course.ID {
			latestCourse[c.ID], scope.CourseNames[c.ID] = row.Start, c.Name
		}
		terms, places := racingTerms(row.Input, row.Conditions, row.Odds, row.Start, row.Start)
		if generated {
			places = 0 // 仮想の評価・単勝倍率があっても発売実績にはならない。
		}
		styles := observedRacingStyles(row.Result)
		gates := observedRacingGates(row.Result)
		for _, f := range row.Result.Finish {
			for _, e := range row.Input.Entries {
				if e.Horse.ID != f.HorseID {
					continue
				}
				t := terms[f.HorseID]
				if scheduledOnly {
					t.Rest, t.Interval = "", 0
				}
				visit(RacingStart{
					RacingTerms: t, RaceID: row.ID, Name: row.Input.Race.Name, ScheduledOnly: scheduledOnly,
					HorseID: f.HorseID, Horse: e.Horse.Name, HorseDivision: e.Horse.Division,
					TrainerID: e.Trainer.ID, Trainer: e.Trainer.Name, Start: row.Start,
					Rank: f.Rank, Field: len(row.Result.Finish), Grade: row.Input.Race.Grade, Gap: f.GapDisplay,
					PlaceCutoff: places, ObservedStyle: styles[f.HorseID], Generated: generated,
				}, gates[f.HorseID])
				break
			}
		}
	}
	// WalkRaces の上限は予定時刻に対して排他的。実発走と結果確定は別に照合する。
	err := tx.WalkRaces(RacingPeriod{To: scope.AsOf.Add(time.Microsecond)}, func(r FinanceRace) error {
		occupied[r.Scheduled.UnixMicro()] = true
		at := r.ActualStart
		if at.IsZero() && scope.RaceID == "" {
			at = r.Scheduled
		}
		if r.ID == scope.RaceID || r.PreActivationSkip || r.State != ResultConfirmed && r.State != Settled ||
			at.IsZero() || at.After(scope.AsOf) || at.Before(r.Scheduled) ||
			r.ResultID != "result:"+r.ID || strings.HasPrefix(r.ID, RacingHistoryIDPrefix) {
			return nil
		}
		occupied[at.UnixMicro()] = true
		if r.ResultReadyAt.IsZero() {
			// 旧記録は現在の一般プロフィールには残す。発売時点に見えていたかは推定しない。
			if scope.RaceID != "" {
				scope.MissingConfirmation++
				return nil
			}
		} else if r.ResultReadyAt.After(scope.AsOf) || r.ResultReadyAt.Before(at) {
			return nil
		}
		observe(RacingHistoryRace{ID: r.ID, Start: at, Input: r.Input,
			Conditions: r.Conditions, Odds: r.Odds, Result: r.Result}, false, r.ActualStart.IsZero())
		return nil
	})
	if err != nil {
		return err
	}
	history, ok := tx.(RacingHistorySource)
	if !ok {
		return nil
	}
	visitHistory := func(h RacingHistoryRace) error {
		if seen[h.ID] || !validHistoryID(h.ID) || h.Start.IsZero() || h.ImportedAt.IsZero() ||
			h.Start.After(h.ImportedAt) || h.ImportedAt.After(scope.AsOf) || occupied[h.Start.UnixMicro()] {
			return nil
		}
		observe(h, true, false)
		if seen[h.ID] {
			occupied[h.Start.UnixMicro()] = true
		}
		return nil
	}
	if reader, ok := history.(interface {
		WalkRacingHistoryAsOf(time.Time, func(RacingHistoryRace) error) error
	}); ok {
		return reader.WalkRacingHistoryAsOf(scope.AsOf, visitHistory)
	}
	return history.WalkRacingHistory(visitHistory)
}

// Horse IDs, numbers and any saved schedule entries must form a bijection.
func racingFieldValid(in *racing.EngineInput) bool {
	n := len(in.Entries)
	if in.Course.ID != in.Race.CourseID {
		return false
	}
	if n < 4 || n > 8 || len(in.Race.Entries) != 0 && len(in.Race.Entries) != n {
		return false
	}
	numbers := map[int]int{}
	var used [9]bool
	for _, e := range in.Entries {
		if e.Horse.ID < 1 || numbers[e.Horse.ID] != 0 || e.Number < 1 || e.Number > n || used[e.Number] ||
			e.Horse.TrainerID != 0 && e.Trainer.ID != 0 && e.Horse.TrainerID != e.Trainer.ID {
			return false
		}
		used[e.Number], numbers[e.Horse.ID] = true, e.Number
	}
	for _, e := range in.Race.Entries {
		if e.Number <= 0 || numbers[e.HorseID] != e.Number {
			return false
		}
		delete(numbers, e.HorseID)
	}
	return true
}

// 版1の設定1/2はともに early のスナップショットで実際の脚質が確定する。
// start（第一脚質）や位置・イベントからは補完しない。
func observedRacingStyles(result *racing.EngineResult) map[int]*int {
	if result.EngineVersion != racing.EngineVersion ||
		result.ConfigVersion != racing.EngineConfigVersion && result.ConfigVersion != racing.EngineConfigVersion2 {
		return nil
	}
	var out map[int]*int
	for _, phase := range result.Phases {
		if phase.Name != "early" {
			continue
		}
		if out != nil {
			return nil
		}
		out = map[int]*int{}
		for _, h := range phase.Horses {
			if _, duplicate := out[h.HorseID]; duplicate || h.Style < 0 || h.Style > 3 {
				out[h.HorseID] = nil
				continue
			}
			style := h.Style
			out[h.HorseID] = &style
		}
	}
	return out
}

func racingTerms(in *racing.EngineInput, conditions []FinanceCondition, odds *racing.OddsSnapshot, start, asOf time.Time) (map[int]RacingTerms, int) {
	saved := map[int]FinanceCondition{}
	for _, c := range conditions {
		if _, duplicate := saved[c.HorseID]; duplicate {
			saved[c.HorseID] = FinanceCondition{}
		} else {
			saved[c.HorseID] = c
		}
	}
	out := make(map[int]RacingTerms, len(in.Entries))
	ids := make([]int, 0, len(in.Entries))
	for _, e := range in.Entries {
		id := e.Horse.ID
		ids = append(ids, id)
		t := RacingTerms{Number: e.Number, RaceDivision: in.Race.Division, Distance: in.Race.Distance,
			Course: in.Course.Name, CourseID: in.Course.ID, Direction: in.Course.Direction, Going: in.Race.Going}
		// Weather stays unknown until a versioned observation exists.
		if c := saved[id]; c.HorseID == id {
			t.Comment = c.Snapshot.Public().Comment
			if t.Comment != "" {
				t.CommentVersion = c.Snapshot.Version
			}
			t.Rest, t.Interval = racingRest(start, asOf, c)
		}
		out[id] = t
	}
	// Validate the saved contract (including its version); never reprice or replay.
	if odds == nil || odds.RaceID != in.RaceID || odds.ValidateStandardOdds(ids) != nil {
		return out, 0
	}
	public := odds.Public()
	for _, price := range public.Entries {
		t := out[price.HorseID]
		t.Evaluation, t.OddsTenths, t.OddsRank = price.Rank, price.Tenths, 1
		for _, other := range public.Entries {
			if other.Tenths < price.Tenths {
				t.OddsRank++ // 同倍率は同順位。次の順位は同数分飛ばす (1,1,3)。
			}
		}
		out[price.HorseID] = t
	}
	if odds.Standard != nil {
		for _, rule := range odds.Standard.Rules {
			if rule.Kind == racing.TicketPlace {
				return out, rule.Places
			}
		}
	}
	return out, 0
}

func racingRest(start, asOf time.Time, c FinanceCondition) (racing.RestInterval, time.Duration) {
	prev := c.PreviousStart
	if c.PreviousStartUnknown || c.Snapshot.Version != racing.ConditionVersion || prev.After(asOf) || !start.After(prev) {
		return "", 0
	}
	if prev.IsZero() {
		return racing.RestDebut, 0
	}
	elapsed := start.Sub(prev)
	if elapsed < 24*time.Hour {
		// DrawSlotCondition handles a lawful delayed start across JST dates.
		if prev.In(financeJST).Format(financeDate) == start.In(financeJST).Format(financeDate) {
			return "", 0
		}
		return racing.RestShort, elapsed
	}
	rest, err := racing.ClassifyRest(start, &prev)
	if err != nil {
		return "", 0
	}
	return rest, elapsed
}
