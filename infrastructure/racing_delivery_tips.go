package infrastructure

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/FEATO-org/support-feato-system/db/sqlc"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

type racingTipGate struct {
	slot                 time.Time
	guild, channel, mode string
}

func readTipGate(ctx context.Context, q *sqlc.Queries, settings usecase.RacingTipSettings, now time.Time) (racingTipGate, error) {
	slot := usecase.RacingTipSlot(now)
	g := racingTipGate{slot: slot, mode: settings.At(slot)}
	if g.mode == usecase.TipsOff || now.Before(slot) || !now.Before(slot.Add(usecase.RacingTipWindow)) {
		return g, nil
	}
	row, err := q.RacingTipsGate(ctx, racing.WeekStart(slot).Format(time.DateOnly))
	if errors.Is(err, sql.ErrNoRows) {
		return g, nil
	}
	if err != nil {
		return g, err
	}
	since := row.NotificationSinceUs
	if since == 0 {
		since = row.UpdatedUs
	}
	// resume は受付再開の DB 時刻を loans_not_before_us に保存し、初回は 0。
	if since > 0 && row.ActivatedUs > 0 && max(since, row.ActivatedUs, row.LoansNotBeforeUs) < slot.UnixMicro() {
		g.guild, g.channel = row.GuildID, row.ChannelID
	}
	return g, nil
}

func (g racingTipGate) check(now time.Time, scheduled int64, guild, channel string) error {
	start := financeTime(scheduled)
	if !now.Before(start.Add(usecase.RacingTipWindow)) {
		return usecase.ErrDeliveryDeadline
	}
	if now.Before(start) || g.slot.UnixMicro() != scheduled || !validManagementID(guild) || !validManagementID(channel) ||
		g.guild != guild || g.channel != channel || g.mode == usecase.TipsOff {
		return usecase.ErrDeliveryOutOfScope
	}
	return nil
}

// 既存通知のコミット後、巡回行をロックして当日選択とスナップショットを一括確定する。
// 設定未作成（既存導入先を含む）は off なので履歴・金融データに触れない。
func (r *RacingDeliveryRepository) reconcileTips(ctx context.Context, channel, guild string, messages bool) error {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	q := sqlc.New(tx)
	row, err := q.LockRacingTipsSettings(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	settings := tipsSettings(row)
	now, err := financeDatabaseTime(ctx, tx)
	if err != nil {
		return err
	}
	gate, err := readTipGate(ctx, q, settings, now)
	if err != nil {
		return err
	}
	if err := resolveUnleasedTips(ctx, q, gate, now); err != nil {
		return err
	}
	if !messages || gate.check(now, gate.slot.UnixMicro(), guild, channel) != nil {
		return tx.Commit()
	}
	key := usecase.RacingTipKey(gate.slot)
	if _, err := q.RacingTipsToday(ctx, key); err == nil {
		return tx.Commit()
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err := ticketSchemaReady(ctx, tx); err != nil {
		if errors.Is(err, usecase.ErrFinanceState) {
			return tx.Commit()
		}
		return err
	}
	_, _, active, err := readTipCatalog(ctx, q, gate.slot)
	if err != nil {
		return err
	}
	history, err := tipsHistory(ctx, q, settings.Cycle)
	if err != nil {
		return err
	}
	tip, next := history.Pick(gate.mode, active)
	if tip.Number == 0 {
		return tx.Commit()
	}
	payload, err := json.Marshal(tip.Message())
	if err != nil {
		return err
	}
	now, err = financeDatabaseTime(ctx, tx)
	if err != nil {
		return err
	}
	if gate.check(now, gate.slot.UnixMicro(), guild, channel) != nil {
		return tx.Commit()
	}
	if next {
		settings.Cycle++
		if err := saveTipsSettings(ctx, q, settings); err != nil {
			return err
		}
	}
	err = q.InsertRacingTipJob(ctx, sqlc.InsertRacingTipJobParams{
		JobKey: key, Subject: gate.slot.Format(time.DateOnly), Destination: channel,
		DueUs: gate.slot.UnixMicro(), CreatedUs: now.UnixMicro(), UpdatedUs: now.UnixMicro(),
	})
	if err != nil {
		return err
	}
	err = q.FreezeRacingTip(ctx, sqlc.FreezeRacingTipParams{
		JobKey: key, GuildID: guild, ScheduledUs: gate.slot.UnixMicro(), CycleID: settings.Cycle,
		TipNumber: int32(tip.Number), BodyVersion: int32(tip.Version), Payload: string(payload),
	})
	if err != nil {
		return err
	}
	return tx.Commit()
}

// 通知先変更や全体停止後は、旧宛先の Claim がなくても失効・不明を記録できる。
// 有効な lease と、既存メッセージの照合だけを待つ行には触れない。
func resolveUnleasedTips(ctx context.Context, q *sqlc.Queries, gate racingTipGate, now time.Time) error {
	rows, err := q.RacingTipsUnfinished(ctx, now.UnixMicro())
	if err != nil {
		return err
	}
	for _, row := range rows {
		change := sqlc.ResolveRacingTipParams{Status: "done", JobKey: row.JobKey, UpdatedUs: now.UnixMicro()}
		switch {
		case row.PublishedUs > 0:
		case row.SendUncertain && row.MessageID != "":
			continue
		case row.SendUncertain:
			change.Status, change.LastError = "failed", "uncertain"
		default:
			change.LastError = racingNoticeDisposition(gate.check(now, row.ScheduledUs, row.GuildID, row.Destination))
			if change.LastError == "" {
				continue
			}
		}
		if err := q.ResolveRacingTip(ctx, change); err != nil {
			return err
		}
	}
	return nil
}

// BeginRacingTip は新規送信直前の唯一の許可境界。管理操作と直列化し、lease と
// 仕様・DB時刻を再確認して send-intent を永続化する。Discord I/O 中はロックしない。
// 既存 ID がある不明送信は照合専用で、期限後・停止後でも POST には戻さない。
func (r *RacingDeliveryRepository) BeginRacingTip(ctx context.Context, j usecase.RacingDeliveryJob, guild string) (out usecase.RacingTipDelivery, err error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	q := sqlc.New(tx)
	if !j.SendUncertain {
		if err := ticketSchemaReady(ctx, tx); err != nil {
			if errors.Is(err, usecase.ErrFinanceState) {
				return out, usecase.ErrDeliveryOutOfScope
			}
			return out, err
		}
		if err := lockRacingManagement(ctx, tx); err != nil {
			return out, err
		}
	}
	row, err := q.LockRacingTip(ctx, j.Key)
	if err != nil {
		return out, err
	}
	now, err := financeDatabaseTime(ctx, tx)
	if err != nil {
		return out, err
	}
	if row.Status != "working" || row.LeaseToken != j.Token || j.Token == "" || row.LeaseUntilUs <= now.UnixMicro() ||
		row.PublishedUs != 0 || row.SendUncertain != j.SendUncertain || row.MessageID != j.MessageID {
		return out, usecase.ErrDeliveryLease
	}
	out.Slot = financeTime(row.ScheduledUs)
	if row.GuildID != guild || row.Destination != j.Destination || j.Key != usecase.RacingTipKey(out.Slot) ||
		json.Unmarshal([]byte(row.Payload), &out.Message) != nil || !out.Message.Valid(int(row.TipNumber)) {
		return out, usecase.ErrRacingTips
	}
	if j.SendUncertain {
		if !validManagementID(j.MessageID) {
			return out, usecase.ErrFinanceState
		}
		return out, tx.Commit()
	}
	if j.MessageID != "" {
		return out, usecase.ErrFinanceState
	}
	settings, err := q.ReadRacingTipsSettings(ctx)
	if err != nil {
		return out, err
	}
	gate, err := readTipGate(ctx, q, tipsSettings(settings), now)
	if err != nil {
		return out, err
	}
	if err := gate.check(now, row.ScheduledUs, guild, row.Destination); err != nil {
		return out, err
	}
	rules, _, active, err := readTipCatalog(ctx, q, gate.slot)
	if err != nil {
		return out, err
	}
	// 本文は再生成しない。旧版の依存が失効した、または番号自体が停止された場合だけ見送る。
	if !rules.Allows(out.Message.Requires) || !slices.ContainsFunc(active, func(t usecase.RacingTip) bool { return t.Number == int(row.TipNumber) }) {
		return out, usecase.ErrDeliveryOutOfScope
	}
	now, err = financeDatabaseTime(ctx, tx)
	if err != nil {
		return out, err
	}
	deadline := out.Slot.Add(usecase.RacingTipWindow)
	if err := gate.check(now, row.ScheduledUs, guild, row.Destination); err != nil {
		return out, err
	}
	n, err := q.ArmRacingTip(ctx, sqlc.ArmRacingTipParams{
		JobKey: j.Key, LeaseToken: j.Token, UpdatedUs: now.UnixMicro(), NowUs: now.UnixMicro(), DeadlineUs: deadline.UnixMicro(),
	})
	if err != nil {
		return out, err
	}
	if n != 1 {
		return out, usecase.ErrDeliveryLease
	}
	out.Remaining = deadline.Sub(now)
	return out, tx.Commit()
}

func (r *RacingDeliveryRepository) checkpointTip(ctx context.Context, j usecase.RacingDeliveryJob) error {
	if j.ResultPublished || j.SendUncertain || j.NoticePublished != (j.MessageID != "") ||
		j.NoticePublished && !validManagementID(j.MessageID) {
		return usecase.ErrFinanceState
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	q := sqlc.New(tx)
	row, err := q.LockRacingTip(ctx, j.Key)
	if err != nil {
		return err
	}
	if row.MessageID != "" && (row.MessageID != j.MessageID || j.PublishedAt.IsZero()) {
		return usecase.ErrFinanceState
	}
	now, err := financeDatabaseTime(ctx, tx)
	if err != nil {
		return err
	}
	var published int64
	if j.NoticePublished {
		published = now.UnixMicro()
		if row.MessageID != "" {
			published = j.PublishedAt.UnixMicro()
		}
	}
	n, err := q.CheckpointRacingTip(ctx, sqlc.CheckpointRacingTipParams{
		MessageID: j.MessageID, PublishedUs: published, UpdatedUs: now.UnixMicro(), JobKey: j.Key,
		LeaseToken: j.Token, NowUs: now.UnixMicro(),
	})
	if err != nil {
		return err
	}
	if n != 1 {
		return usecase.ErrDeliveryLease
	}
	return tx.Commit()
}

// 管理コマンドと保守 CLI の共通処理。ID 指定は読取照合のみ。不在を確認した場合も
// 再送可否は元の定時・宛先で判定し、期限後なら保留だけを解除する。
func retryTip(ctx context.Context, tx *sql.Tx, key, guild, messageID string, absent bool) error {
	q := sqlc.New(tx)
	row, err := q.LockRacingTip(ctx, key)
	if err != nil {
		return err
	}
	if guild != "" && guild != row.GuildID || row.PublishedUs != 0 || row.Status != "failed" ||
		row.SendUncertain && messageID == "" && !absent || messageID != "" && (!row.SendUncertain || !validManagementID(messageID)) {
		return usecase.ErrFinanceState
	}
	now, err := financeDatabaseTime(ctx, tx)
	if err != nil {
		return err
	}
	change := sqlc.RetryRacingTipParams{JobKey: key, Status: "pending", LastError: "manual_retry",
		MessageID: messageID, SendUncertain: messageID != "", UpdatedUs: now.UnixMicro()}
	if messageID == "" {
		settings, err := q.ReadRacingTipsSettings(ctx)
		if err != nil {
			return err
		}
		gate, err := readTipGate(ctx, q, tipsSettings(settings), now)
		if err != nil {
			return err
		}
		if err := gate.check(now, row.ScheduledUs, row.GuildID, row.Destination); err != nil {
			if !row.SendUncertain {
				return err
			}
			change.Status, change.LastError = "done", racingNoticeDisposition(err)
		}
	}
	n, err := q.RetryRacingTip(ctx, change)
	if err != nil {
		return err
	}
	if n != 1 {
		return usecase.ErrFinanceState
	}
	return nil
}
