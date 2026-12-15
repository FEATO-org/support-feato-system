package infrastructure

import (
	"context"
	"errors"
	"time"

	"github.com/FEATO-org/support-feato-system/usecase"
)

type RacingDeliverySummary struct {
	Kind, Status, Failure string
	Count, ExpiredLeases  int64
	NextDue, OldestChange time.Time
	MaxAttempts           int
}

type RacingDeliveryDiagnostic struct {
	Groups            []RacingDeliverySummary
	FailedMessageKeys []string
	NoticeDetails     []RacingNoticeDiagnostic
}

type RacingNoticeDiagnostic struct {
	Kind, RaceID, PreviousRaceID, Reason, Recovery string
	Earliest, Deadline, PNLWaitUntil               time.Time
}

func (r *RacingDeliveryRepository) Diagnostics(ctx context.Context) (RacingDeliveryDiagnostic, error) {
	out := RacingDeliveryDiagnostic{Groups: []RacingDeliverySummary{}, FailedMessageKeys: []string{}}
	rows, err := r.db.QueryContext(ctx, `SELECT kind,status,CASE WHEN kind='result' AND status='done' AND published_us=0 AND last_error='' THEN 'unproven' ELSE last_error END AS failure,COUNT(*),
		SUM(status='working' AND lease_until_us<=TIMESTAMPDIFF(MICROSECOND,'1970-01-01 00:00:00',UTC_TIMESTAMP(6))),
		MIN(CASE WHEN status='working' THEN lease_until_us ELSE due_us END), MIN(updated_us), MAX(attempts)
		FROM racing_delivery_jobs GROUP BY kind,status,failure ORDER BY kind,status,failure`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var item RacingDeliverySummary
		var due, change int64
		if err := rows.Scan(&item.Kind, &item.Status, &item.Failure, &item.Count, &item.ExpiredLeases, &due, &change, &item.MaxAttempts); err != nil {
			return out, err
		}
		item.NextDue, item.OldestChange = financeTime(due), financeTime(change)
		out.Groups = append(out.Groups, item)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	rows, err = r.db.QueryContext(ctx, `SELECT job_key FROM racing_delivery_jobs WHERE status='failed' AND kind IN ('open','reminder','close','result','weekly','weekly_page','race_pnl','race_pnl_page') ORDER BY updated_us,job_key LIMIT 50`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return out, err
		}
		out.FailedMessageKeys = append(out.FailedMessageKeys, key)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	if err := rows.Close(); err != nil {
		return out, err
	}
	out.NoticeDetails, err = r.noticeDiagnostics(ctx)
	return out, err
}

func (r *RacingDeliveryRepository) noticeDiagnostics(ctx context.Context) ([]RacingNoticeDiagnostic, error) {
	now, err := racingDatabaseTime(ctx, r.db)
	if err != nil {
		return nil, err
	}
	rows, err := r.db.QueryContext(ctx, `SELECT j.job_key,j.kind,j.subject,j.destination,j.created_us,j.due_us,r.scheduled_us,COALESCE(s.guild_id,'')
		FROM racing_delivery_jobs j JOIN racing_finance_races r ON r.id=j.subject
		LEFT JOIN racing_settings s ON s.id=1
		WHERE j.kind IN ('open','reminder') AND j.status='pending'
		ORDER BY (r.scheduled_us-300000000>?) DESC,r.scheduled_us,j.kind LIMIT 4`, now.UnixMicro())
	if err != nil {
		return nil, err
	}
	type pendingNotice struct {
		job            usecase.RacingDeliveryJob
		due, scheduled int64
		guild          string
	}
	var pending []pendingNotice
	for rows.Next() {
		var item pendingNotice
		var created int64
		if err := rows.Scan(&item.job.Key, &item.job.Kind, &item.job.Subject, &item.job.Destination, &created, &item.due, &item.scheduled, &item.guild); err != nil {
			rows.Close()
			return nil, err
		}
		item.job.Created = financeTime(created)
		pending = append(pending, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	var details []RacingNoticeDiagnostic
	for _, item := range pending {
		detail := racingNoticeDetail{deadline: item.scheduled - 5*racingMicrosPerMinute, recovery: "not_applicable"}
		_, err := r.raceNoticeGateDetail(ctx, r.db, item.job, item.guild, now.UnixMicro(), &detail)
		switch {
		case errors.Is(err, usecase.ErrDeliveryDeadline):
			detail.reason = "deadline"
		case errors.Is(err, usecase.ErrDeliveryOutOfScope):
			detail.reason = "out_of_scope"
		case errors.Is(err, usecase.ErrDeliveryWaiting):
		case err != nil:
			return nil, err
		case now.UnixMicro() < item.due:
			detail.reason, detail.earliest = "before_due", item.due
		default:
			detail.reason, detail.earliest = "ready", now.UnixMicro()
		}
		if detail.recovery == "message_verification_needed" {
			resultKey := "result:" + detail.previous + ":" + item.job.Destination
			_, candidate, err := readLegacyResultCandidate(ctx, r.db, item.guild, item.job.Destination, resultKey, item.job.Key, false)
			if err != nil {
				return nil, err
			}
			if !candidate {
				detail.recovery = "not_eligible_for_verification"
			}
		}
		if detail.earliest > 0 && item.due > detail.earliest {
			detail.earliest = item.due
		}
		details = append(details, RacingNoticeDiagnostic{Kind: item.job.Kind, RaceID: item.job.Subject,
			PreviousRaceID: detail.previous, Reason: detail.reason, Recovery: detail.recovery,
			Earliest: financeTime(detail.earliest), Deadline: financeTime(detail.deadline), PNLWaitUntil: financeTime(detail.pnlUntil)})
	}
	return details, nil
}
