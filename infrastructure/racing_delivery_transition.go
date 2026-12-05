package infrastructure

import (
	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/usecase"
	"time"
)

// SaveWeeklyRoleTransition records the financial decision in the same
// transaction as the corresponding account change and settlement receipt.
func (t *racingFinanceTx) SaveWeeklyRoleTransition(eventKey, week, user, kind string, before, after fgb.Role) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO racing_weekly_role_transitions
		(event_key,week_start,discord_id,before_desired,after_desired,before_weeks,after_weeks,kind,created_us)
		VALUES (?,?,?,?,?,?,?,?,?)`, eventKey, week, user, before.Desired, after.Desired, before.Consecutive, after.Consecutive, kind, t.now.UnixMicro())
	return err
}

func (t *racingFinanceTx) WeeklyRoleTransitions(week string) ([]usecase.RacingWeeklyRoleTransition, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT kind,CASE WHEN kind IN ('new','continued','escaped','leave') THEN discord_id ELSE '' END,before_desired,after_desired,before_weeks,after_weeks FROM racing_weekly_role_transitions WHERE week_start=? ORDER BY created_us,event_key`, week)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []usecase.RacingWeeklyRoleTransition
	for rows.Next() {
		var row usecase.RacingWeeklyRoleTransition
		if err := rows.Scan(&row.Kind, &row.User, &row.Before, &row.After, &row.BeforeWeeks, &row.AfterWeeks); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

func (t *racingFinanceTx) RacingWeekActivation(week string) (time.Time, error) {
	var started int64
	err := t.tx.QueryRowContext(t.ctx, "SELECT activated_us FROM racing_operations WHERE id=1 AND first_week=?", week).Scan(&started)
	return financeTime(started), financeRowError(err)
}
