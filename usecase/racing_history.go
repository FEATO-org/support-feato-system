package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// 管理CLI用。乱数と入力本体は一般向けの照会・JSONレポートには含めない。
const (
	historyAlgorithm      = "sfs/racing/history/v1"
	MaxRacingHistoryWeeks = 520
)

var (
	ErrHistoryChanged = errors.New("history plan changed; run a new dry-run and review the plan digest")
	ErrHistoryOverlap = errors.New("history period overlaps a published batch or would change its prior starts")
)

type RacingHistoryRequest struct {
	Weeks      int
	Before     string
	Seed       int64
	Apply      bool
	PlanDigest string
}

type RacingHistoryBoundary struct {
	ManagedWeek, FirstSchedule, FirstRaceWeek string
	ManagedSlot                               int
	FirstScheduled, FirstStart                time.Time
}

type RacingHistoryBasis struct {
	Now          time.Time
	Master       racing.Master
	MasterDigest string
	Boundary     RacingHistoryBoundary
	Previous     []racing.Schedule
	Batches      []RacingHistoryReceipt
}

type RacingHistoryVersions struct {
	Algorithm, Master, Schedule, Condition, Engine, Config, Odds string
}

type RacingHistoryManifest struct {
	FirstWeek, BeforeWeek                                   string
	Boundary                                                RacingHistoryBoundary
	Versions                                                RacingHistoryVersions
	MasterDigest, PreviousDigest, InputDigest, ResultDigest string
	Weeks, Slots, Races, Cancelled, Starts                  int
}

type RacingHistoryReceipt struct {
	RacingHistoryManifest
	PlanDigest              string
	GeneratedAt, ImportedAt time.Time `json:",omitzero"`
}

type RacingHistoryReport struct {
	RacingHistoryReceipt
	Action, Overlap                     string
	ScheduleValidated, ResultsValidated bool
	Samples                             RacingHistorySamples `json:",omitzero"`
}

// 保存用の値だけを持ち、発売・金融の状態遷移を実行する手段は持たない。
type RacingHistoryPlan struct {
	Report RacingHistoryReport
	Weeks  []RacingHistoryWeekRow `json:"-"`
	Races  []RacingHistoryRaceRow `json:"-"`
}

type RacingHistoryWeekRow struct {
	Week, Snapshot string
}

type RacingHistoryRaceRow struct {
	ID, Week                                  string
	Slot                                      int
	Start                                     time.Time
	Frozen, Result, InputDigest, ResultDigest string
}

// 管理開始が週途中でもその週を丸ごと除外する。予定と実発走を別に検査し、
// 運用開始前の確定済み番組も飛び越さない。DB時刻は計画のハッシュには入れない。
func (b RacingHistoryBasis) HistoryWindow(req RacingHistoryRequest) (first, before time.Time, err error) {
	if req.Weeks < 1 || req.Weeks > MaxRacingHistoryWeeks {
		return first, before, fmt.Errorf("-weeks must be 1..%d", MaxRacingHistoryWeeks)
	}
	bound := b.Boundary
	var earliest time.Time
	for _, key := range []string{bound.ManagedWeek, bound.FirstSchedule, bound.FirstRaceWeek} {
		if key == "" {
			continue
		}
		date, e := financeWeek(key)
		if e != nil {
			return first, before, errors.New("invalid normal racing boundary")
		}
		if earliest.IsZero() || date.Before(earliest) {
			earliest = date
		}
	}
	for _, start := range []time.Time{bound.FirstScheduled, bound.FirstStart} {
		if !start.IsZero() && (earliest.IsZero() || start.Before(earliest)) {
			earliest = racing.WeekStart(start)
		}
	}
	before = earliest
	if req.Before != "" {
		before, err = financeWeek(req.Before)
	}
	if err != nil || before.IsZero() || before.After(b.Now) {
		return first, before, errors.New("supply -before with a non-future JST Monday YYYY-MM-DD")
	}
	if !earliest.IsZero() && before.After(earliest) {
		return first, before, errors.New("history must precede all normal schedules, races and managed weeks")
	}
	first = before.AddDate(0, 0, -7*req.Weeks)
	if first.Year() < 1000 {
		return first, before, errors.New("history period out of database range")
	}
	return first, before, nil
}

// 対象期間が同じでも先行履歴が新たに公開されたら、間隔と番組選定が変わり得る。
func (b RacingHistoryBasis) manifest(req RacingHistoryRequest) (RacingHistoryManifest, error) {
	first, before, err := b.HistoryWindow(req)
	if err != nil {
		return RacingHistoryManifest{}, err
	}
	prior, err := json.Marshal(b.Previous)
	if err != nil {
		return RacingHistoryManifest{}, err
	}
	return RacingHistoryManifest{
		FirstWeek: first.Format(financeDate), BeforeWeek: before.Format(financeDate), Weeks: req.Weeks,
		Boundary: b.Boundary, MasterDigest: b.MasterDigest, PreviousDigest: RacingHistoryDigest(prior),
		Versions: RacingHistoryVersions{Algorithm: historyAlgorithm, Master: b.Master.Version,
			Schedule: racing.DefaultScheduleVersion(b.Master.Version), Condition: racing.ConditionVersion,
			Engine: racing.EngineVersion, Config: racing.EngineConfigVersion2, Odds: racing.OddsVersion},
	}, nil
}

func RacingHistoryDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// 不変の入力にだけ結び付け、生成・投入時刻や出力整形には依存させない。
func (m RacingHistoryManifest) Digest(seed int64) (string, error) {
	data, err := json.Marshal(struct {
		Seed     int64
		Manifest RacingHistoryManifest
	}{seed, m})
	if err != nil {
		return "", err
	}
	return RacingHistoryDigest(data), nil
}

func historySeed(seed int64, purpose, key string, horse int) int64 {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s/%d/%s/%s/%d", historyAlgorithm, seed, purpose, key, horse)))
	return int64(binary.BigEndian.Uint64(sum[:8]))
}

// 週・競走は古い順に一度だけ生成する。既存履歴からは成立した出走だけを継承し、
// 通常開催の戦績、発売状態、乱数列には触れない。
func PlanRacingHistory(ctx context.Context, b RacingHistoryBasis, req RacingHistoryRequest) (RacingHistoryPlan, error) {
	var plan RacingHistoryPlan
	if err := racing.ValidateMaster(b.Master); err != nil {
		return plan, err
	}
	manifest, err := b.manifest(req)
	if err != nil {
		return plan, err
	}
	week, _ := financeWeek(manifest.FirstWeek)
	previous := make(map[int]time.Time)
	var history []racing.Schedule
	for _, saved := range b.Previous {
		if !saved.Week.Before(week) || !saved.Week.Equal(racing.WeekStart(saved.Week)) ||
			len(history) > 0 && !saved.Week.After(history[len(history)-1].Week) {
			return plan, errors.New("invalid predecessor week in generated history")
		}
		history = appendRacingSchedule(history, saved)
		for _, race := range saved.Races {
			if !race.Cancelled {
				for _, e := range race.Entries {
					previous[e.HorseID] = race.Start
				}
			}
		}
	}
	samples := newHistorySamples(b.Master)
	inputs, results := sha256.New(), sha256.New()
	for i := 0; i < req.Weeks; i, week = i+1, week.AddDate(0, 0, 7) {
		key := week.Format(financeDate)
		schedule, err := racing.GenerateScheduleVersion(ctx, b.Master, week, historySeed(req.Seed, "week", key, 0), history, manifest.Versions.Schedule, nil)
		if err != nil {
			return plan, fmt.Errorf("generate history week %s: %w", key, err)
		}
		if err = racing.ValidateSchedule(b.Master, schedule, history); err != nil {
			return plan, fmt.Errorf("validate history week %s: %w", key, err)
		}
		snapshot, err := json.Marshal(schedule)
		if err != nil {
			return plan, err
		}
		fmt.Fprintln(inputs, RacingHistoryDigest(snapshot))
		plan.Weeks = append(plan.Weeks, RacingHistoryWeekRow{Week: key, Snapshot: string(snapshot)})
		history = appendRacingSchedule(history, schedule)
		manifest.Slots += len(schedule.Races)
		for slot, race := range schedule.Races {
			if err := ctx.Err(); err != nil {
				return plan, err
			}
			if race.Cancelled {
				manifest.Cancelled++
				continue
			}
			row, err := generateHistoryRace(b.Master, key, slot+1, race, req.Seed, previous, &samples)
			if err != nil {
				return plan, fmt.Errorf("history %s slot %d: %w", key, slot+1, err)
			}
			plan.Races = append(plan.Races, row)
			fmt.Fprintln(inputs, row.InputDigest)
			fmt.Fprintln(results, row.ResultDigest)
			manifest.Races++
			manifest.Starts += len(race.Entries)
			for _, e := range race.Entries {
				previous[e.HorseID] = race.Start
			}
		}
	}
	manifest.InputDigest = hex.EncodeToString(inputs.Sum(nil))
	manifest.ResultDigest = hex.EncodeToString(results.Sum(nil))
	digest, err := manifest.Digest(req.Seed)
	if err != nil {
		return plan, err
	}
	plan.Report = RacingHistoryReport{
		RacingHistoryReceipt: RacingHistoryReceipt{RacingHistoryManifest: manifest, PlanDigest: digest},
		Action:               "dry-run", Samples: samples, ScheduleValidated: true, ResultsValidated: true,
	}
	err = plan.Report.CheckWindow(b, req)
	return plan, err
}

func generateHistoryRace(master racing.Master, week string, slot int, race racing.Race, seed int64,
	previous map[int]time.Time, samples *RacingHistorySamples) (RacingHistoryRaceRow, error) {
	id := RacingHistoryIDPrefix + FinanceRaceID(week, slot)
	row := RacingHistoryRaceRow{ID: id, Week: week, Slot: slot, Start: race.Start}
	frozen, err := freezeRacingInput(master, id, race, historySeed(seed, "engine", id, 0), previous, func(horse int) (int64, error) {
		return historySeed(seed, "condition", id, horse), nil
	})
	if err != nil {
		return row, err
	}
	result, err := racing.RunRace(frozen.Input)
	if err != nil {
		return row, err
	}
	ids, err := racingFinishOrder(id, &frozen.Input, &result)
	if err != nil {
		return row, err
	}
	if err = frozen.Odds.ValidateStandardOdds(ids); err != nil {
		return row, err
	}
	inputJSON, err := json.Marshal(frozen)
	if err != nil {
		return row, err
	}
	resultJSON, err := json.Marshal(result)
	if err != nil {
		return row, err
	}
	row.Frozen, row.Result = string(inputJSON), string(resultJSON)
	row.InputDigest, row.ResultDigest = RacingHistoryDigest(inputJSON), RacingHistoryDigest(resultJSON)
	samples.observe(frozen.Input, result)
	return row, nil
}

// 計画作成時と公開ロック取得後の双方で検査する。既存の後続バッチへ過去を
// 差し込むとその前走を改変するため、分割時にも古い順にのみ追加できる。
func (r *RacingHistoryReport) CheckWindow(b RacingHistoryBasis, req RacingHistoryRequest) error {
	basis, err := b.manifest(req)
	if err != nil {
		return err
	}
	if basis.Boundary != r.Boundary || basis.MasterDigest != r.MasterDigest || basis.Versions != r.Versions ||
		basis.FirstWeek != r.FirstWeek || basis.BeforeWeek != r.BeforeWeek || basis.PreviousDigest != r.PreviousDigest {
		return ErrHistoryChanged
	}
	r.Overlap = "none"
	for _, batch := range b.Batches {
		if batch.PlanDigest == r.PlanDigest {
			r.Overlap = "same-plan"
			r.GeneratedAt, r.ImportedAt = batch.GeneratedAt, batch.ImportedAt
			return nil
		}
		if batch.BeforeWeek <= r.FirstWeek {
			continue
		}
		r.Overlap = "conflict"
		if batch.FirstWeek >= r.BeforeWeek {
			r.Overlap = "precedes-published-history"
		}
		return ErrHistoryOverlap
	}
	return nil
}
