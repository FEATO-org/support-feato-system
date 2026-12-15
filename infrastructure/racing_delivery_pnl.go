package infrastructure

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/FEATO-org/support-feato-system/usecase"
)

func (r *RacingDeliveryRepository) reconcileRacePNL(ctx context.Context, tx *sql.Tx, channel string, now int64) error {
	_, err := tx.ExecContext(ctx, `INSERT IGNORE INTO racing_delivery_jobs(job_key,kind,subject,destination,status,created_us,updated_us)
		SELECT CONCAT('race_pnl:',r.id), 'race_pnl',r.id,?,'pending',?,?
		FROM racing_finance_races r JOIN racing_pnl_settings p ON p.id=1 AND p.enabled=1 AND p.enabled_since_us>0
		JOIN racing_settings s ON s.id=1 AND s.notifications=1 AND s.channel_id=?
		JOIN racing_delivery_jobs j ON j.kind='result' AND j.subject=r.id AND j.destination=s.channel_id AND j.published_us>0
		WHERE r.state IN ('Settled','Refunded') AND r.settled_us>0 AND r.opened_us>=p.enabled_since_us
		AND r.opened_us>0 AND r.pre_activation_skip=0 AND j.created_us>=COALESCE(NULLIF(s.notification_since_us,0),s.updated_us)
		AND NOT EXISTS (SELECT 1 FROM racing_delivery_jobs old WHERE old.kind='race_pnl' AND old.subject=r.id)`,
		channel, now, now, channel)
	return err
}

// racePNLPending returns true only for an eligible report whose complete set of
// frozen pages has not been successfully checkpointed.
func (r *RacingDeliveryRepository) racePNLPending(ctx context.Context, q racingDeliveryQuery, raceID, channel string, now int64) (bool, error) {
	var pending bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM racing_finance_races r JOIN racing_pnl_settings p ON p.id=1 AND p.enabled=1 AND p.enabled_since_us>0
		JOIN racing_settings s ON s.id=1 AND s.notifications=1 AND s.channel_id=?
		JOIN racing_delivery_jobs result ON result.kind='result' AND result.subject=r.id AND result.destination=s.channel_id AND result.published_us>0
		WHERE r.id=? AND r.state IN ('Settled','Refunded') AND r.opened_us>0 AND r.opened_us>=p.enabled_since_us
		AND r.pre_activation_skip=0 AND result.created_us>=COALESCE(NULLIF(s.notification_since_us,0),s.updated_us)
		AND NOT EXISTS (
			SELECT 1 FROM racing_delivery_jobs root JOIN racing_pnl_delivery_pages firstpage ON firstpage.job_key=root.job_key
			WHERE root.kind='race_pnl' AND root.subject=r.id AND root.destination=s.channel_id
			AND firstpage.page_no=1 AND firstpage.page_count=(SELECT COUNT(*) FROM racing_pnl_delivery_pages allpages WHERE allpages.root_key=root.job_key)
			AND NOT EXISTS (SELECT 1 FROM racing_pnl_delivery_pages page LEFT JOIN racing_delivery_jobs job ON job.job_key=page.job_key
				WHERE page.root_key=root.job_key AND (job.published_us IS NULL OR job.published_us=0))))`, channel, raceID).Scan(&pending)
	return pending, err
}

// racePNLEligible is checked immediately before Discord I/O. Page n waits for
// the prior page's successful checkpoint, including after a process restart.
func (r *RacingDeliveryRepository) racePNLEligible(ctx context.Context, j usecase.RacingDeliveryJob, guild string) (bool, error) {
	var eligible bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM racing_finance_races race JOIN racing_pnl_settings p ON p.id=1 AND p.enabled=1 AND p.enabled_since_us>0
		JOIN racing_settings s ON s.id=1 AND s.notifications=1 AND s.guild_id=? AND s.channel_id=?
		JOIN racing_delivery_jobs result ON result.kind='result' AND result.subject=race.id AND result.destination=s.channel_id AND result.published_us>0
		WHERE race.id=? AND race.state IN ('Settled','Refunded') AND race.opened_us>0 AND race.opened_us>=p.enabled_since_us
		AND race.pre_activation_skip=0 AND result.created_us>=COALESCE(NULLIF(s.notification_since_us,0),s.updated_us)
		AND (?='race_pnl' OR EXISTS (SELECT 1 FROM racing_pnl_delivery_pages currentpage
			JOIN racing_pnl_delivery_pages prev ON prev.root_key=currentpage.root_key AND prev.page_no=currentpage.page_no-1
			JOIN racing_delivery_jobs prevjob ON prevjob.job_key=prev.job_key AND prevjob.published_us>0
			WHERE currentpage.job_key=?)))`, guild, j.Destination, j.Subject, j.Kind, j.Key).Scan(&eligible)
	return eligible, err
}

func (r *RacingDeliveryRepository) RacePNLEligible(ctx context.Context, j usecase.RacingDeliveryJob, guild string) (bool, error) {
	return r.racePNLEligible(ctx, j, guild)
}

// RacePNLCountsAnnounced は初回の承認境界を管理監査から復元する。
// 旧設定がONでも自動で公開範囲を広げず、再確認しても既存の収支報告を止めない。
func (r *RacingDeliveryRepository) RacePNLCountsAnnounced(ctx context.Context, raceID, guild string) (bool, error) {
	var announced bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM racing_finance_races race
		JOIN racing_pnl_settings p ON p.id=1 AND p.enabled=1 AND p.enabled_since_us>0
		JOIN racing_management_audit a ON a.operation=? AND a.guild_id=?
			AND a.created_us>=p.enabled_since_us AND a.created_us<race.opened_us
		WHERE race.id=?)`, pnlCountsApproval, guild, raceID).Scan(&announced)
	return announced, err
}

func racePNLPageReady(ctx context.Context, q racingDeliveryQuery, key string) (bool, error) {
	var ready bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM racing_pnl_delivery_pages page
		JOIN racing_pnl_delivery_pages previous ON previous.root_key=page.root_key AND previous.page_no=page.page_no-1
		JOIN racing_delivery_jobs job ON job.job_key=previous.job_key AND job.published_us>0
		WHERE page.job_key=?)`, key).Scan(&ready)
	return ready, err
}

func (r *RacingDeliveryRepository) RacePNLPage(ctx context.Context, key string) (string, bool, error) {
	var content string
	err := r.db.QueryRowContext(ctx, `SELECT content FROM racing_pnl_delivery_pages WHERE job_key=?`, key).Scan(&content)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return content, err == nil, err
}

// PrepareRacePNLPages freezes the rendered identities and values under the
// root lease in the same transaction that creates all subsequent jobs.
func (r *RacingDeliveryRepository) PrepareRacePNLPages(ctx context.Context, j usecase.RacingDeliveryJob, pages []string) (string, error) {
	if j.Kind != "race_pnl" || len(pages) == 0 {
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
	err = tx.QueryRowContext(ctx, `SELECT content FROM racing_pnl_delivery_pages WHERE job_key=?`, j.Key).Scan(&existing)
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
		if _, err = tx.ExecContext(ctx, `INSERT INTO racing_pnl_delivery_pages(job_key,root_key,page_no,page_count,content) VALUES(?,?,?,?,?)`, pageKey, j.Key, i+1, len(pages), page); err != nil {
			return "", err
		}
		if i > 0 {
			_, err = tx.ExecContext(ctx, `INSERT INTO racing_delivery_jobs(job_key,kind,subject,destination,status,last_error,created_us,updated_us) VALUES(?,'race_pnl_page',?,?,'pending','dependency_wait',?,?)`, pageKey, j.Subject, j.Destination, j.Created.UnixMicro(), j.Created.UnixMicro())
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
