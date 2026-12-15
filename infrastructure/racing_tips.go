package infrastructure

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/FEATO-org/support-feato-system/db/sqlc"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

func tipsSettings(row sqlc.RacingTipsSetting) usecase.RacingTipSettings {
	if row.ID == 0 {
		return usecase.RacingTipSettings{Mode: usecase.TipsOff, Previous: usecase.TipsOff, Cycle: 1}
	}
	return usecase.RacingTipSettings{
		Mode: row.PostMode, Previous: row.PreviousMode, Since: financeTime(row.EnabledSinceUs),
		Changed: financeTime(row.ChangedUs), Cycle: row.CycleID,
	}
}

func saveTipsSettings(ctx context.Context, q *sqlc.Queries, s usecase.RacingTipSettings) error {
	return q.SaveRacingTipsSettings(ctx, sqlc.SaveRacingTipsSettingsParams{
		PostMode: s.Mode, PreviousMode: s.Previous, EnabledSinceUs: financeMicros(s.Since),
		ChangedUs: financeMicros(s.Changed), CycleID: s.Cycle,
	})
}

// モードだけを別表に書く。一般通知の開始日時や巡回番号を上書きしない。
func (r *RacingFinanceRepository) SetRacingTips(ctx context.Context, mode string, actor usecase.RacingAdminActor) error {
	if !usecase.ValidTipMode(mode) {
		return usecase.ErrFinanceState
	}
	return r.Transact(ctx, func(generic usecase.RacingFinanceTx) error {
		t := generic.(*racingFinanceTx)
		_, replay, err := t.validateAdmin(actor, "tips_setting", false)
		if err != nil {
			return err
		}
		q := sqlc.New(t.tx)
		if replay {
			raw, err := q.ReadRacingTipsAudit(ctx, sql.NullString{String: actor.InteractionID, Valid: true})
			if err != nil {
				return err
			}
			var saved usecase.RacingTipSettings
			if json.Unmarshal([]byte(raw), &saved) != nil || saved.Mode != mode {
				return usecase.ErrFinanceConflict
			}
			return nil
		}
		row, err := q.LockRacingTipsSettings(ctx)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		before := tipsSettings(row)
		after := before.Set(mode, t.now)
		if err := saveTipsSettings(ctx, q, after); err != nil {
			return err
		}
		return t.recordManagement(actor, "tips_setting", before, after)
	})
}

// マスターと今週の確定番組、当日の発売済み入力から公開仕様の版のみを読む。
// 未発売なら番組だけで裏付けられる項目に限定。seed・個体情報は取得しない。
func readTipCatalog(ctx context.Context, q *sqlc.Queries, slot time.Time) (usecase.RacingTipRules, int, []usecase.RacingTip, error) {
	var rules usecase.RacingTipRules
	week, err := q.RacingTipsSchedule(ctx, racing.WeekStart(slot).Format(time.DateOnly))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return rules, 0, nil, err
	}
	if err == nil {
		rules.Master, rules.Schedule = week.MasterVersion, week.ScheduleVersion
		raw, err := q.RacingTipsApplied(ctx, sqlc.RacingTipsAppliedParams{StartUs: slot.UnixMicro(),
			EndUs: slot.Add(15 * time.Hour).UnixMicro(), ScheduleVersion: week.ScheduleVersion,
			MasterVersion: sql.NullString{String: week.MasterVersion, Valid: true}})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return rules, 0, nil, err
		}
		if err == nil {
			versions, ok := raw.([]byte)
			if !ok || json.Unmarshal(versions, &rules) != nil {
				return rules, 0, nil, usecase.ErrRacingTips
			}
		}
	}
	registered, active, err := usecase.RacingTipCatalog(rules)
	return rules, registered, active, err
}

// ジョブの published_us が投稿済みの唯一の証拠。旧巡回でも不明な送信は保留する。
func tipsHistory(ctx context.Context, q *sqlc.Queries, cycle int64) (usecase.RacingTipHistory, error) {
	h := usecase.RacingTipHistory{Posted: map[int]bool{}, Held: map[int]bool{}}
	rows, err := q.RacingTipsProgress(ctx, cycle)
	if err != nil {
		return h, err
	}
	for _, row := range rows {
		if row.SendUncertain {
			h.Held[int(row.TipNumber)] = true
		} else if row.PublishedUs > 0 && row.CycleID == cycle {
			h.Posted[int(row.TipNumber)] = true
		}
	}
	last, err := q.RacingTipsLast(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return h, err
	}
	h.Last, h.LastAt = int(last.TipNumber), financeTime(last.PublishedUs)
	return h, nil
}

func (r *RacingFinanceRepository) RacingTipsStatus(ctx context.Context, guild string) (out usecase.RacingTipStatus, err error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	settings, err := loadRacingSettings(ctx, tx)
	if err != nil {
		return out, err
	}
	if !validManagementID(guild) || settings.GuildID != guild {
		return out, usecase.ErrFinanceState
	}
	now, err := r.clock(ctx, tx)
	if err != nil {
		return out, err
	}
	slot := usecase.RacingTipSlot(now)
	q := sqlc.New(tx)
	row, err := q.ReadRacingTipsSettings(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	s := tipsSettings(row)
	out.Mode, out.Cycle, out.Next = s.Mode, s.Cycle, slot
	if !now.Before(slot) {
		out.Next = slot.AddDate(0, 0, 1)
	}
	_, total, active, err := readTipCatalog(ctx, q, slot)
	if err != nil {
		return out, err
	}
	history, err := tipsHistory(ctx, q, s.Cycle)
	if err != nil {
		return out, err
	}
	out.Registered, out.Active, out.Last, out.LastAt = total, len(active), history.Last, history.LastAt
	out.Held = len(history.Held)
	for _, tip := range active {
		if history.Posted[tip.Number] {
			out.Posted++
		}
	}
	today, err := q.RacingTipsToday(ctx, usecase.RacingTipKey(slot))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		out.Today = "未作成"
	case err != nil:
		return out, err
	default:
		out.Today = fmt.Sprintf("No.%03d %s", today.TipNumber, today.Status)
		if today.LastError != "" {
			out.Today += " / " + today.LastError
		}
	}
	return out, nil
}
