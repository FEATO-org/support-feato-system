package infrastructure

import (
	"context"
	"time"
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
	return out, rows.Err()
}
