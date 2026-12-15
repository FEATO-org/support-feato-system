package infrastructure

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	"github.com/FEATO-org/support-feato-system/db/sqlc"
	"github.com/FEATO-org/support-feato-system/usecase"
)

// ReconcileDM only schedules outcomes created while both operator and owner
// consent were enabled. A result subject to public delivery must be published.
func (r *RacingDeliveryRepository) ReconcileDM(ctx context.Context, guild string) error {
	if _, err := r.db.ExecContext(ctx, `INSERT IGNORE INTO racing_dm_control(id,enabled,updated_us) VALUES(1,1,0)`); err != nil {
		return err
	}
	_, err := r.db.ExecContext(ctx, `INSERT IGNORE INTO racing_dm_delivery_jobs(race_id,discord_id,status,created_us,updated_us)
		SELECT DISTINCT race.id,t.discord_id,'pending',TIMESTAMPDIFF(MICROSECOND,'1970-01-01 00:00:00',UTC_TIMESTAMP(6)),TIMESTAMPDIFF(MICROSECOND,'1970-01-01 00:00:00',UTC_TIMESTAMP(6))
		FROM racing_finance_races race JOIN racing_tickets t ON t.race_id=race.id AND t.ticket_state IN ('won','lost','refunded')
		JOIN racing_dm_settings p ON p.discord_id=t.discord_id AND p.enabled=1
		JOIN fgb_accounts a ON a.discord_id=t.discord_id AND a.joined=1 AND p.enabled_since_us>=a.joined_us
		JOIN racing_dm_control c ON c.id=1 AND c.enabled=1
		JOIN racing_settings s ON s.id=1 AND s.guild_id=?
		WHERE race.state IN ('Settled','Refunded') AND race.settled_us>0 AND race.result_ready_us>0
		AND race.result_ready_us>=p.enabled_since_us AND race.result_ready_us>=c.updated_us
		AND (EXISTS (SELECT 1 FROM racing_delivery_jobs result WHERE result.kind='result' AND result.subject=race.id AND result.published_us>0)
		OR (NOT EXISTS (SELECT 1 FROM racing_delivery_jobs result WHERE result.kind='result' AND result.subject=race.id)
		AND s.notifications=0 AND s.updated_us<=race.result_ready_us))`, guild)
	if err != nil {
		return err
	}
	// W5/YYYY-MM-DD は通常競走の YYYY-MM-DD/NN と重ならない。同じ本人DMの
	// リース・送信意図記録・送信不明時の手動照合を利用する。金融取引外。
	q := sqlc.New(r.db)
	recipients, err := q.Win5DMRecipients(ctx, sqlc.Win5DMRecipientsParams{GuildID: guild})
	if err != nil {
		return err
	}
	if len(recipients) == 0 {
		return nil
	}
	now, err := racingDatabaseTime(ctx, r.db)
	if err != nil {
		return err
	}
	for _, v := range recipients {
		if err = q.Win5QueueDM(ctx, sqlc.Win5QueueDMParams{RaceID: v.EventID, DiscordID: v.DiscordID, CreatedUs: financeMicros(now), UpdatedUs: financeMicros(now)}); err != nil {
			return err
		}
	}
	return nil
}

func (r *RacingDeliveryRepository) ClaimDM(ctx context.Context, lease time.Duration) (job usecase.RacingDMJob, ok bool, err error) {
	token := make([]byte, 16)
	if _, err = rand.Read(token); err != nil {
		return
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return job, false, err
	}
	defer tx.Rollback()
	now, err := financeDatabaseTime(ctx, tx)
	if err != nil {
		return job, false, err
	}
	err = tx.QueryRowContext(ctx, `SELECT race_id,discord_id,attempts,channel_id,message_id,send_uncertain FROM racing_dm_delivery_jobs
		WHERE (status='pending' AND due_us<=?) OR (status='working' AND lease_until_us<=?) ORDER BY created_us,race_id,discord_id LIMIT 1 FOR UPDATE`, now.UnixMicro(), now.UnixMicro()).Scan(&job.RaceID, &job.User, &job.Attempts, &job.Channel, &job.MessageID, &job.Uncertain)
	if errors.Is(err, sql.ErrNoRows) {
		return job, false, nil
	}
	if err != nil {
		return job, false, err
	}
	job.Token = hex.EncodeToString(token)
	job.Attempts++
	_, err = tx.ExecContext(ctx, `UPDATE racing_dm_delivery_jobs SET status='working',attempts=?,lease_token=?,lease_until_us=?,updated_us=? WHERE race_id=? AND discord_id=?`, job.Attempts, job.Token, now.Add(lease).UnixMicro(), now.UnixMicro(), job.RaceID, job.User)
	if err != nil {
		return job, false, err
	}
	if err = tx.Commit(); err != nil {
		return job, false, err
	}
	return job, true, nil
}

func (r *RacingDeliveryRepository) DMEligible(ctx context.Context, j usecase.RacingDMJob, guild string) (bool, error) {
	if _, err := usecase.Win5Week(j.RaceID); err == nil {
		rows, err := sqlc.New(r.db).Win5DMRecipients(ctx, sqlc.Win5DMRecipientsParams{GuildID: guild, RequestedID: j.RaceID, OwnerID: j.User})
		return len(rows) == 1 && rows[0].EventID == j.RaceID && rows[0].DiscordID == j.User, err
	}
	var valid bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM racing_finance_races race
		JOIN racing_dm_settings p ON p.discord_id=? AND p.enabled=1
		JOIN fgb_accounts a ON a.discord_id=p.discord_id AND a.joined=1 AND p.enabled_since_us>=a.joined_us
		JOIN racing_dm_control c ON c.id=1 AND c.enabled=1
		JOIN racing_settings s ON s.id=1 AND s.guild_id=?
		WHERE race.id=? AND race.state IN ('Settled','Refunded') AND race.result_ready_us>0 AND race.result_ready_us>=p.enabled_since_us AND race.result_ready_us>=c.updated_us
		AND (EXISTS (SELECT 1 FROM racing_delivery_jobs result WHERE result.kind='result' AND result.subject=race.id AND result.published_us>0)
		OR (NOT EXISTS (SELECT 1 FROM racing_delivery_jobs result WHERE result.kind='result' AND result.subject=race.id)
		AND s.notifications=0 AND s.updated_us<=race.result_ready_us)))`, j.User, guild, j.RaceID).Scan(&valid)
	return valid, err
}

func (r *RacingDeliveryRepository) CheckpointDM(ctx context.Context, j usecase.RacingDMJob) error {
	res, err := r.db.ExecContext(ctx, `UPDATE racing_dm_delivery_jobs SET channel_id=?,message_id=?,send_uncertain=?,updated_us=TIMESTAMPDIFF(MICROSECOND,'1970-01-01 00:00:00',UTC_TIMESTAMP(6)) WHERE race_id=? AND discord_id=? AND status='working' AND lease_token=? AND lease_until_us>TIMESTAMPDIFF(MICROSECOND,'1970-01-01 00:00:00',UTC_TIMESTAMP(6))`, j.Channel, j.MessageID, j.Uncertain, j.RaceID, j.User, j.Token)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return usecase.ErrDeliveryLease
	}
	return nil
}

func (r *RacingDeliveryRepository) FinishDM(ctx context.Context, j usecase.RacingDMJob, failure string, retry time.Duration) error {
	status := "done"
	if failure != "" {
		status = "pending"
	}
	if failure == "uncertain" || failure == "permanent" || failure == "permission" {
		status = "failed"
	}
	res, err := r.db.ExecContext(ctx, `UPDATE racing_dm_delivery_jobs SET status=?,due_us=TIMESTAMPDIFF(MICROSECOND,'1970-01-01 00:00:00',UTC_TIMESTAMP(6))+?,lease_token='',lease_until_us=0,last_error=?,updated_us=TIMESTAMPDIFF(MICROSECOND,'1970-01-01 00:00:00',UTC_TIMESTAMP(6)) WHERE race_id=? AND discord_id=? AND status='working' AND lease_token=? AND lease_until_us>TIMESTAMPDIFF(MICROSECOND,'1970-01-01 00:00:00',UTC_TIMESTAMP(6))`, status, retry.Microseconds(), failure, j.RaceID, j.User, j.Token)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return usecase.ErrDeliveryLease
	}
	return nil
}
