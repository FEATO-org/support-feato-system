package infrastructure

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/FEATO-org/support-feato-system/usecase"
)

type RacingAdminJobRepository struct{ db *sql.DB }

func NewRacingAdminJobRepository(db *sql.DB) *RacingAdminJobRepository {
	return &RacingAdminJobRepository{db: db}
}

// AdminDeliverySummary contains operational queue counts and bounded notice details.
func (r *RacingDeliveryRepository) AdminDeliverySummary(ctx context.Context) (string, error) {
	d, err := r.Diagnostics(ctx)
	if err != nil {
		return "", err
	}
	message := "配送状況:"
	if len(d.NoticeDetails) > 0 {
		message += "\n通知詳細（最大4件）"
	}
	for _, detail := range d.NoticeDetails {
		previous := detail.PreviousRaceID
		if previous == "" {
			previous = "不明"
		}
		message += fmt.Sprintf("\n待機詳細 %s %s / 前競走 %s / 理由 %s / 照合 %s / 最短 %s / 締切 %s",
			detail.Kind, detail.RaceID, previous, detail.Reason, detail.Recovery,
			racingDiagnosticTime(detail.Earliest), racingDiagnosticTime(detail.Deadline))
		if !detail.PNLWaitUntil.IsZero() {
			message += " / 収支待機上限 " + racingDiagnosticTime(detail.PNLWaitUntil)
		}
	}
	for _, group := range d.Groups {
		message += fmt.Sprintf("\n%s / %s / %s: %d (期限切れ lease %d)", group.Kind, group.Status, group.Failure, group.Count, group.ExpiredLeases)
	}
	for _, key := range d.FailedMessageKeys {
		message += "\n失敗: " + key
	}
	rows, err := r.db.QueryContext(ctx, `SELECT status,last_error,COUNT(*) FROM racing_dm_delivery_jobs GROUP BY status,last_error ORDER BY status,last_error`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var status, failure string
		var count int64
		if err := rows.Scan(&status, &failure, &count); err != nil {
			return "", err
		}
		message += fmt.Sprintf("\n本人DM / %s / %s: %d", status, failure, count)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return message, nil
}

func racingDiagnosticTime(t time.Time) string {
	if t.IsZero() {
		return "不明"
	}
	return t.UTC().Format(time.RFC3339)
}

func (r *RacingAdminJobRepository) EnqueueAdminJob(ctx context.Context, j usecase.RacingAdminJob) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO racing_admin_jobs (interaction_id,guild_id,actor_id,kind,subject,seed,status,created_us,updated_us) VALUES (?,?,?,?,?,?,'pending',CAST(UNIX_TIMESTAMP(CURRENT_TIMESTAMP(6))*1000000 AS SIGNED),CAST(UNIX_TIMESTAMP(CURRENT_TIMESTAMP(6))*1000000 AS SIGNED))`, j.InteractionID, j.GuildID, j.ActorID, j.Kind, j.Subject, j.Seed)
	if !duplicateKey(err) {
		return err
	}
	var guild, actor, kind, subject string
	err = r.db.QueryRowContext(ctx, `SELECT guild_id,actor_id,kind,subject FROM racing_admin_jobs WHERE interaction_id=?`, j.InteractionID).Scan(&guild, &actor, &kind, &subject)
	if err != nil {
		return err
	}
	if guild != j.GuildID || actor != j.ActorID || kind != j.Kind || subject != j.Subject {
		return errors.New("administrative interaction conflict")
	}
	return nil
}
func (r *RacingAdminJobRepository) ClaimAdminJob(ctx context.Context) (j usecase.RacingAdminJob, ok bool, err error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return j, false, err
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, `SELECT interaction_id,guild_id,actor_id,kind,subject,seed FROM racing_admin_jobs WHERE status='pending' OR (status='running' AND lease_until_us < CAST(UNIX_TIMESTAMP(CURRENT_TIMESTAMP(6))*1000000 AS SIGNED)) ORDER BY created_us,interaction_id LIMIT 1 FOR UPDATE`).Scan(&j.InteractionID, &j.GuildID, &j.ActorID, &j.Kind, &j.Subject, &j.Seed)
	if errors.Is(err, sql.ErrNoRows) {
		return j, false, nil
	}
	if err != nil {
		return j, false, err
	}
	var token [16]byte
	if _, err = rand.Read(token[:]); err != nil {
		return j, false, err
	}
	j.LeaseToken = hex.EncodeToString(token[:])
	_, err = tx.ExecContext(ctx, `UPDATE racing_admin_jobs SET status='running',lease_token=?,lease_until_us=CAST(UNIX_TIMESTAMP(CURRENT_TIMESTAMP(6))*1000000 AS SIGNED)+?,updated_us=CAST(UNIX_TIMESTAMP(CURRENT_TIMESTAMP(6))*1000000 AS SIGNED) WHERE interaction_id=?`, j.LeaseToken, usecase.RacingAdminJobLease.Microseconds(), j.InteractionID)
	if err != nil {
		return j, false, err
	}
	if err = tx.Commit(); err != nil {
		return j, false, err
	}
	return j, true, nil
}
func (r *RacingAdminJobRepository) FinishAdminJob(ctx context.Context, j usecase.RacingAdminJob, result string, success bool) error {
	status := "failed"
	if success {
		status = "completed"
	}
	res, err := r.db.ExecContext(ctx, `UPDATE racing_admin_jobs SET status=?,result=?,lease_token='',lease_until_us=0,updated_us=CAST(UNIX_TIMESTAMP(CURRENT_TIMESTAMP(6))*1000000 AS SIGNED) WHERE interaction_id=? AND status='running' AND lease_token=? AND lease_until_us>CAST(UNIX_TIMESTAMP(CURRENT_TIMESTAMP(6))*1000000 AS SIGNED)`, status, result, j.InteractionID, j.LeaseToken)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("administrative job lease lost")
	}
	return nil
}
func (r *RacingAdminJobRepository) RecentAdminJobs(ctx context.Context, guild string) ([]usecase.RacingAdminJob, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT interaction_id,kind,subject,status,result FROM racing_admin_jobs WHERE guild_id=? ORDER BY created_us DESC, interaction_id DESC LIMIT 10`, guild)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []usecase.RacingAdminJob
	for rows.Next() {
		var j usecase.RacingAdminJob
		if err := rows.Scan(&j.InteractionID, &j.Kind, &j.Subject, &j.Status, &j.Result); err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

// AdminJob looks up an interaction before recomputing a time-dependent target.
func (r *RacingAdminJobRepository) AdminJob(ctx context.Context, interaction string) (usecase.RacingAdminJob, bool, error) {
	var j usecase.RacingAdminJob
	err := r.db.QueryRowContext(ctx, `SELECT interaction_id,guild_id,actor_id,kind,subject,status,result FROM racing_admin_jobs WHERE interaction_id=?`, interaction).Scan(&j.InteractionID, &j.GuildID, &j.ActorID, &j.Kind, &j.Subject, &j.Status, &j.Result)
	if errors.Is(err, sql.ErrNoRows) {
		return j, false, nil
	}
	return j, err == nil, err
}

func (r *RacingAdminJobRepository) SaveAdminConfirmation(ctx context.Context, c usecase.RacingAdminConfirmation) error {
	// Keep expired prompts bounded without deleting any still-valid confirmation.
	if _, err := r.db.ExecContext(ctx, `DELETE FROM racing_admin_confirmations WHERE expires_us<=CAST(UNIX_TIMESTAMP(CURRENT_TIMESTAMP(6))*1000000 AS SIGNED) LIMIT 100`); err != nil {
		return err
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO racing_admin_confirmations (token,guild_id,channel_id,actor_id,payload,expires_us) VALUES (?,?,?,?,?,CAST(UNIX_TIMESTAMP(CURRENT_TIMESTAMP(6))*1000000 AS SIGNED)+120000000)`, c.Token, c.GuildID, c.ChannelID, c.ActorID, c.Payload)
	return err
}
func (r *RacingAdminJobRepository) ClaimAdminConfirmation(ctx context.Context, token, guild, channel, actor, interaction string) (string, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var payload, used string
	err = tx.QueryRowContext(ctx, `SELECT payload,interaction_id FROM racing_admin_confirmations WHERE token=? AND guild_id=? AND channel_id=? AND actor_id=? AND expires_us>CAST(UNIX_TIMESTAMP(CURRENT_TIMESTAMP(6))*1000000 AS SIGNED) FOR UPDATE`, token, guild, channel, actor).Scan(&payload, &used)
	if err != nil {
		return "", err
	}
	if used != "" && used != interaction {
		return "", errors.New("confirmation already used")
	}
	if used == "" {
		if _, err = tx.ExecContext(ctx, `UPDATE racing_admin_confirmations SET interaction_id=? WHERE token=?`, interaction, token); err != nil {
			return "", err
		}
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return payload, nil
}
