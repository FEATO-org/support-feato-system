package infrastructure

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/FEATO-org/support-feato-system/usecase"
)

// WeeklyPage returns an immutable prepared message body for this job.
func (r *RacingDeliveryRepository) WeeklyPage(ctx context.Context, key string) (string, bool, error) {
	var content string
	err := r.db.QueryRowContext(ctx, `SELECT content FROM racing_weekly_delivery_pages WHERE job_key=?`, key).Scan(&content)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return content, err == nil, err
}

// PrepareWeeklyPages atomically freezes every page and creates one independent
// leased delivery job per additional page. A stale lease cannot publish pages.
func (r *RacingDeliveryRepository) PrepareWeeklyPages(ctx context.Context, j usecase.RacingDeliveryJob, pages []string) (string, error) {
	if len(pages) == 0 {
		return "", usecase.ErrFinanceState
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var key string
	err = tx.QueryRowContext(ctx, `SELECT job_key FROM racing_delivery_jobs WHERE job_key=? AND status='working' AND lease_token=? AND lease_until_us>TIMESTAMPDIFF(MICROSECOND,'1970-01-01 00:00:00',UTC_TIMESTAMP(6)) FOR UPDATE`, j.Key, j.Token).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", usecase.ErrDeliveryLease
	}
	if err != nil {
		return "", err
	}
	var existing string
	err = tx.QueryRowContext(ctx, `SELECT content FROM racing_weekly_delivery_pages WHERE job_key=?`, j.Key).Scan(&existing)
	if err == nil {
		return existing, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	for i, page := range pages {
		pageKey := j.Key
		if i > 0 {
			pageKey = fmt.Sprintf("%s:page:%d", j.Key, i+1)
		}
		if len(pageKey) > 128 {
			return "", usecase.ErrFinanceState
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO racing_weekly_delivery_pages(job_key,content) VALUES(?,?)`, pageKey, page); err != nil {
			return "", err
		}
		if i > 0 {
			_, err = tx.ExecContext(ctx, `INSERT INTO racing_delivery_jobs(job_key,kind,subject,destination,status,created_us,updated_us) VALUES(?,'weekly_page',?,?,'pending',?,?)`, pageKey, j.Subject, j.Destination, j.Created.UnixMicro(), j.Created.UnixMicro())
			if err != nil {
				return "", err
			}
		}
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return pages[0], nil
}
