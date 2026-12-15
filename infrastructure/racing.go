package infrastructure

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/FEATO-org/support-feato-system/db/sqlc"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/domain/repository"
	"github.com/go-sql-driver/mysql"
)

const racingDate = "2006-01-02"

type RacingRepository struct {
	db    *sql.DB
	clock func(context.Context, *sql.Tx) (time.Time, error)
}

func NewRacingRepository(db *sql.DB) *RacingRepository {
	return &RacingRepository{db: db, clock: financeDatabaseTime}
}

var _ repository.Racing = (*RacingRepository)(nil)

func (r *RacingRepository) Initialize(ctx context.Context, master racing.Master) error {
	if err := racing.ValidateMaster(master); err != nil {
		return err
	}
	snapshot, err := json.Marshal(master)
	if err != nil {
		return fmt.Errorf("encode racing master: %w", err)
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockRacingManagement(ctx, tx); err != nil {
		return err
	}
	err = sqlc.New(tx).CreateRacingMaster(ctx, sqlc.CreateRacingMasterParams{
		GenerationVersion: master.Version,
		GenerationSeed:    master.Seed,
		Snapshot:          string(snapshot),
	})
	if duplicateKey(err) {
		return repository.ErrRacingMasterExists
	}
	if err != nil {
		return fmt.Errorf("insert racing master: %w", err)
	}
	if err = r.prepareMasterData(ctx, tx, master); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *RacingFinanceRepository) PrepareRacingMasterData(ctx context.Context) error {
	return (&RacingRepository{db: r.db, clock: r.clock}).PrepareRacingMasterData(ctx)
}

// 管理ロック→マスター→DB時刻の順序を発売と揃える。未初期化でも動作する。
func (r *RacingRepository) PrepareRacingMasterData(ctx context.Context) error {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = lockRacingManagement(ctx, tx); err != nil {
		return err
	}
	master, err := decodeRacingMaster(sqlc.New(tx).LockRacingMaster(ctx))
	if err != nil && !errors.Is(err, repository.ErrRacingMasterMissing) {
		return err
	}
	if err = r.prepareMasterData(ctx, tx, master); err != nil {
		return err
	}
	return tx.Commit()
}

// 競走馬登録と同じ取引で連携する。名義と血統では互いの情報を参照しない。
func (r *RacingRepository) prepareMasterData(ctx context.Context, tx *sql.Tx, master racing.Master) error {
	if err := r.prepareOwners(ctx, tx, master); err != nil {
		return err
	}
	return r.preparePedigree(ctx, tx, master)
}

func (r *RacingRepository) Master(ctx context.Context) (racing.Master, error) {
	raw, err := sqlc.New(r.db).ReadRacingMaster(ctx)
	return decodeRacingMaster(raw, err)
}

func decodeRacingMaster(snapshot string, err error) (racing.Master, error) {
	var master racing.Master
	if errors.Is(err, sql.ErrNoRows) {
		return master, repository.ErrRacingMasterMissing
	}
	if err != nil {
		return master, fmt.Errorf("read racing master: %w", err)
	}
	if err := json.Unmarshal([]byte(snapshot), &master); err != nil {
		return master, fmt.Errorf("decode racing master: %w", err)
	}
	return master, racing.ValidateMaster(master)
}

func (r *RacingRepository) RecentSchedules(ctx context.Context) ([]racing.Schedule, error) {
	return recentSchedules(ctx, sqlc.New(r.db))
}

func recentSchedules(ctx context.Context, queries *sqlc.Queries) ([]racing.Schedule, error) {
	rows, err := queries.RecentRacingSchedules(ctx)
	if err != nil {
		return nil, fmt.Errorf("read racing history: %w", err)
	}
	history := make([]racing.Schedule, 0, len(rows))
	for _, snapshot := range rows {
		var schedule racing.Schedule
		if err := json.Unmarshal([]byte(snapshot), &schedule); err != nil {
			return nil, fmt.Errorf("decode racing history: %w", err)
		}
		history = append(history, schedule)
	}
	slices.Reverse(history)
	return history, nil
}

func (r *RacingRepository) Confirm(ctx context.Context, schedule racing.Schedule, previous time.Time) error {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return fmt.Errorf("begin racing confirmation: %w", err)
	}
	defer tx.Rollback()
	if err := lockRacingManagement(ctx, tx); err != nil {
		return err
	}

	// Lock the singleton before checking latest week, including on a fresh database
	// where there are no schedule rows to lock.
	queries := sqlc.New(tx)
	raw, err := queries.LockRacingMaster(ctx)
	master, err := decodeRacingMaster(raw, err)
	if err != nil {
		return err
	}
	if _, err = currentOwnerRows(ctx, queries, master); err != nil {
		return err
	}
	history, err := recentSchedules(ctx, queries)
	if err != nil {
		return err
	}
	var latest time.Time
	if len(history) > 0 {
		latest = history[len(history)-1].Week
	}
	weekKey := racing.WeekStart(schedule.Week).Format(racingDate)
	if !latest.IsZero() && !schedule.Week.After(latest) {
		_, err := queries.ReadRacingWeek(ctx, weekKey)
		switch {
		case err == nil:
			return repository.ErrRacingWeekExists
		case errors.Is(err, sql.ErrNoRows):
			return repository.ErrRacingNonconsecutiveWeek
		default:
			return fmt.Errorf("read racing week: %w", err)
		}
	}
	if !latest.Equal(previous) {
		return repository.ErrRacingHistoryChanged
	}
	if !latest.IsZero() && !schedule.Week.Equal(latest.AddDate(0, 0, 7)) {
		return repository.ErrRacingNonconsecutiveWeek
	}
	if err := racing.ValidateSchedule(master, schedule, history); err != nil {
		return fmt.Errorf("validate racing week at confirmation: %w", err)
	}
	snapshot, err := json.Marshal(schedule)
	if err != nil {
		return fmt.Errorf("encode racing week: %w", err)
	}
	err = queries.CreateRacingSchedule(ctx, sqlc.CreateRacingScheduleParams{
		WeekKey:           weekKey,
		GenerationVersion: schedule.Version,
		GenerationSeed:    schedule.Seed,
		Snapshot:          string(snapshot),
	})
	if duplicateKey(err) {
		return repository.ErrRacingWeekExists
	}
	if err != nil {
		return fmt.Errorf("insert racing week: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("confirm racing week: %w", err)
	}
	return nil
}

func duplicateKey(err error) bool {
	var dbErr *mysql.MySQLError
	return errors.As(err, &dbErr) && dbErr.Number == 1062
}
