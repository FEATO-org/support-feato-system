package infrastructure

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/FEATO-org/support-feato-system/db/sqlc"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

// 履歴CLI専用。金融取引の Transact は障害ラッチ等も書けるため経由しない。
type RacingHistoryRepository struct {
	db    *sql.DB
	clock func(context.Context, *sql.Tx) (time.Time, error)
}

func NewRacingHistoryRepository(db *sql.DB) *RacingHistoryRepository {
	return &RacingHistoryRepository{db: db, clock: financeDatabaseTime}
}

var errHistoryCorrupt = errors.New("inconsistent generated racing history")
var errHistoryTime = errors.New("history publication must follow all prior race openings; check database time")

func (r *RacingHistoryRepository) Status(ctx context.Context) ([]usecase.RacingHistoryReceipt, error) {
	return racingHistoryReceipts(ctx, sqlc.New(r.db))
}

func racingHistoryReceipts(ctx context.Context, q *sqlc.Queries) ([]usecase.RacingHistoryReceipt, error) {
	rows, err := q.RacingHistoryBatches(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]usecase.RacingHistoryReceipt, 0, len(rows))
	for _, saved := range rows {
		var m usecase.RacingHistoryManifest
		if err = json.Unmarshal([]byte(saved.Manifest), &m); err != nil {
			return nil, errHistoryCorrupt
		}
		digest, err := m.Digest(saved.GenerationSeed)
		if err != nil || digest != saved.ID || m.FirstWeek != saved.FirstWeekKey || m.BeforeWeek != saved.BeforeWeekKey ||
			saved.GeneratedUs <= 0 || saved.ImportedUs < saved.GeneratedUs {
			return nil, errHistoryCorrupt
		}
		out = append(out, usecase.RacingHistoryReceipt{RacingHistoryManifest: m, PlanDigest: saved.ID,
			GeneratedAt: financeTime(saved.GeneratedUs), ImportedAt: financeTime(saved.ImportedUs)})
	}
	return out, nil
}

// 最古の確定週、運用開始週・枠、競走週・予定時刻・実発走を別々に固定する。
// 既存競走の非公開入力・結果、口座や通知ジョブは読み込まない。
func historyBoundary(ctx context.Context, q *sqlc.Queries) (b usecase.RacingHistoryBoundary, err error) {
	m, err := q.RacingHistoryManagement(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return b, err
	}
	b.ManagedWeek, b.ManagedSlot = m.FirstWeek, int(m.FirstSlot)
	b.FirstSchedule, err = q.RacingHistoryFirstSchedule(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return b, err
	}
	race, err := q.RacingHistoryFirstRace(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return b, err
	}
	if err == nil && race.ScheduledUs == 0 {
		return b, errors.New("missing normal race time")
	}
	b.FirstRaceWeek, b.FirstScheduled = race.FirstWeek, financeTime(race.ScheduledUs)
	actual, err := q.RacingHistoryFirstStart(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return b, err
	}
	b.FirstStart = financeTime(actual)
	return b, nil
}

func (r *RacingHistoryRepository) basis(ctx context.Context, tx *sql.Tx, req usecase.RacingHistoryRequest) (b usecase.RacingHistoryBasis, raw string, err error) {
	q := sqlc.New(tx)
	b.Now, err = r.clock(ctx, tx)
	if err != nil {
		return b, "", err
	}
	row, err := q.RacingHistoryMaster(ctx)
	b.Master, err = decodeRacingMaster(row.Snapshot, err)
	if err != nil {
		return b, "", err
	}
	if b.Master.Version != row.GenerationVersion || b.Master.Seed != row.GenerationSeed {
		return b, "", errors.New("racing master and generation metadata disagree")
	}
	b.MasterDigest = usecase.RacingHistoryDigest([]byte(row.Snapshot))
	b.Boundary, err = historyBoundary(ctx, q)
	if err != nil {
		return b, "", err
	}
	first, _, err := b.HistoryWindow(req)
	if err != nil {
		return b, "", err
	}
	b.Batches, err = racingHistoryReceipts(ctx, q)
	if err != nil {
		return b, "", err
	}
	weeks, err := q.RacingHistoryPriorWeeks(ctx, first.Format(racingDate))
	if err != nil {
		return b, "", err
	}
	for _, saved := range weeks {
		var schedule racing.Schedule
		if json.Unmarshal([]byte(saved.Snapshot), &schedule) != nil || schedule.Week.In(usecase.RacingJST()).Format(racingDate) != saved.WeekKey {
			return b, "", errHistoryCorrupt
		}
		b.Previous = append(b.Previous, schedule)
	}
	return b, row.Snapshot, nil
}

func (r *RacingHistoryRepository) Generate(ctx context.Context, req usecase.RacingHistoryRequest) (usecase.RacingHistoryReport, error) {
	var empty usecase.RacingHistoryReport
	if req.Apply != (req.PlanDigest != "") {
		return empty, errors.New("supply both -apply and -plan-digest for publication")
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return empty, err
	}
	defer tx.Rollback()
	b, _, err := r.basis(ctx, tx, req)
	if err != nil {
		return empty, err
	}
	if err = tx.Commit(); err != nil {
		return empty, err
	}
	// 応答が届かないまま通常開催やマスター編集が進んでも、公開済みの同一計画は
	// 当時の受領記録で応答する。現在の入力で再生成せず、別シード等は拒否する。
	if req.Apply {
		for _, saved := range b.Batches {
			if saved.PlanDigest != req.PlanDigest {
				continue
			}
			digest, err := saved.Digest(req.Seed)
			if err != nil || digest != saved.PlanDigest || saved.Weeks != req.Weeks ||
				req.Before != "" && saved.BeforeWeek != req.Before {
				return empty, usecase.ErrHistoryChanged
			}
			return usecase.RacingHistoryReport{RacingHistoryReceipt: saved, Action: "already-published",
				Overlap: "same-plan", ScheduleValidated: true, ResultsValidated: true}, nil
		}
	}
	// 重い編成・検証中には管理ロックも読み取りスナップショットも保持しない。
	plan, err := usecase.PlanRacingHistory(ctx, b, req)
	if err != nil || !req.Apply {
		return plan.Report, err
	}
	if plan.Report.PlanDigest != req.PlanDigest {
		return empty, usecase.ErrHistoryChanged
	}
	return r.publish(ctx, req, plan)
}

func (r *RacingHistoryRepository) publish(ctx context.Context, req usecase.RacingHistoryRequest, plan usecase.RacingHistoryPlan) (usecase.RacingHistoryReport, error) {
	var empty usecase.RacingHistoryReport
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return empty, err
	}
	defer tx.Rollback()
	q := sqlc.New(tx)
	// 通常の管理→マスターのロック順を維持する。旧DBに管理用の行が
	// まだなければ作らず、通常開催も必ず取得するマスターロックで直列化する。
	if _, err = q.LockHistoryManagement(ctx); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return empty, err
	}
	if _, err = q.LockRacingMaster(ctx); err != nil {
		return empty, err
	}
	b, raw, err := r.basis(ctx, tx, req)
	if err != nil {
		return empty, err
	}
	report := plan.Report
	if err = report.CheckWindow(b, req); err != nil {
		return empty, err
	}
	if report.Overlap == "same-plan" {
		report.Action = "already-published"
		return report, nil
	}
	manifest, err := json.Marshal(report.RacingHistoryManifest)
	if err != nil {
		return empty, err
	}
	if err = q.CreateRacingHistoryBatch(ctx, sqlc.CreateRacingHistoryBatchParams{
		ID: report.PlanDigest, FirstWeekKey: report.FirstWeek, BeforeWeekKey: report.BeforeWeek,
		GenerationSeed: req.Seed, MasterSnapshot: raw, Manifest: string(manifest), GeneratedUs: b.Now.UnixMicro(),
	}); err != nil {
		return empty, err
	}
	for _, week := range plan.Weeks {
		if err = q.CreateRacingHistoryWeek(ctx, sqlc.CreateRacingHistoryWeekParams{
			WeekKey: week.Week, BatchID: report.PlanDigest, Snapshot: week.Snapshot,
		}); err != nil {
			return empty, err
		}
	}
	for _, race := range plan.Races {
		if err = q.CreateRacingHistoryRace(ctx, sqlc.CreateRacingHistoryRaceParams{
			ID: race.ID, WeekKey: race.Week, Slot: int16(race.Slot), StartedUs: race.Start.UnixMicro(),
			Frozen: race.Frozen, Result: race.Result, InputDigest: race.InputDigest, ResultDigest: race.ResultDigest,
		}); err != nil {
			return empty, err
		}
	}
	// 同じロック下で発売時刻と順序付ける。仮想開催日や生成開始時刻を公開境界にしない。
	imported, err := r.clock(ctx, tx)
	if err != nil {
		return empty, err
	}
	// as-of は同時刻を含むので、DB時計の逆行・同一マイクロ秒でも既発売の新聞を変えない。
	latest, err := q.RacingHistoryLatestOpening(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return empty, err
	}
	if imported.Before(b.Now) || imported.UnixMicro() <= latest {
		return empty, errHistoryTime
	}
	n, err := q.PublishRacingHistoryBatch(ctx, sqlc.PublishRacingHistoryBatchParams{ID: report.PlanDigest, ImportedUs: imported.UnixMicro()})
	if err != nil {
		return empty, err
	}
	if n != 1 {
		return empty, errHistoryCorrupt
	}
	if err = tx.Commit(); err != nil {
		return empty, err
	}
	report.GeneratedAt, report.ImportedAt = b.Now, imported
	report.Action = "published"
	return report, nil
}
