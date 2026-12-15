package infrastructure

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/FEATO-org/support-feato-system/db/sqlc"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/domain/repository"
	"github.com/FEATO-org/support-feato-system/usecase"
)

func (r *RacingFinanceRepository) PrepareRacingOwners(ctx context.Context) error {
	return (&RacingRepository{db: r.db, clock: r.clock}).PrepareRacingOwners(ctx)
}

// 管理ロック→マスター→DB時刻の順序を発売と揃える。未初期化ならFRAだけを確保する。
func (r *RacingRepository) PrepareRacingOwners(ctx context.Context) error {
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
	if err = r.prepareOwners(ctx, tx, master); err != nil {
		return err
	}
	return tx.Commit()
}

// 旧DBと初期登録は同じ境界で一度だけ所有期間を作る。
// 空テーブルだけを根拠に欠損した新版の所有期間をFRAで作り直さない。
func (r *RacingRepository) prepareOwners(ctx context.Context, tx *sql.Tx, master racing.Master) error {
	now, err := r.clock(ctx, tx)
	if err != nil {
		return err
	}
	t := &racingFinanceTx{ctx: ctx, tx: tx, now: now}
	q := sqlc.New(tx)
	state, err := q.OwnerState(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		dirty, err := q.OwnerBootstrapDirty(ctx)
		if err != nil {
			return err
		}
		if !dirty.Valid || dirty.Bool {
			return racing.ErrOwnerIntegrity
		}
		// 競走IDは年月日/2桁枠の単調増加。導入時に既に発売・発走済みの枠も旧契約で完了する。
		legacy, err := q.OwnerLegacyBoundary(ctx)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if len(master.Horses) == 0 && legacy != "" {
			return racing.ErrOwnerIntegrity
		}
		if err = q.CreateOwnerState(ctx, legacy); err != nil {
			return err
		}
		if err = q.CreateRacingOwner(ctx, sqlc.CreateRacingOwnerParams{OwnerID: racing.FRAOwnerID, Kind: racing.OwnerSystem, DisplayName: "FRA", CreatedUs: now.UnixMicro(), UpdatedUs: now.UnixMicro()}); err != nil {
			return err
		}
		if err = t.recordManagement(usecase.RacingAdminActor{}, "owner-init", nil, map[string]any{"legacy_through": legacy, "owner": "FRA"}); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if len(master.Horses) != 0 && state.BoundUs == 0 {
		dirty, err := q.OwnerBindingDirty(ctx)
		if err != nil {
			return err
		}
		if !dirty.Valid || dirty.Bool || state.Revision > 1 {
			return racing.ErrOwnerIntegrity
		}
		if err = ownerAffected(q.BindOwnerState(ctx, now.UnixMicro())); err != nil {
			return err
		}
		for _, h := range master.Horses {
			if err = q.BeginOwnership(ctx, sqlc.BeginOwnershipParams{HorseID: int32(h.ID), OwnerID: racing.FRAOwnerID, ValidFromUs: now.UnixMicro()}); err != nil {
				return err
			}
		}
		if err = t.recordManagement(usecase.RacingAdminActor{}, "owner-bind", nil, map[string]any{"count": len(master.Horses), "owner_id": racing.FRAOwnerID}); err != nil {
			return err
		}
	}
	if _, _, err = t.OwnerDirectory(master); err != nil {
		return err
	}
	if err = t.verifyOwnershipHistory(master); err != nil {
		return err
	}
	gap, err := q.OwnerSnapshotGap(ctx)
	if err != nil {
		return err
	}
	if gap {
		return racing.ErrOwnerIntegrity
	}
	return nil
}

func ownerAffected(rows int64, err error) error {
	if err != nil {
		return err
	}
	if rows != 1 {
		return racing.ErrOwnerIntegrity
	}
	return nil
}

// JSONマスターに物理FKを張れないため、有効なID集合との完全一致を確認する。
func currentOwnerRows(ctx context.Context, q *sqlc.Queries, master racing.Master) ([]sqlc.CurrentOwnersRow, error) {
	rows, err := q.CurrentOwners(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) != len(master.Horses) {
		return nil, racing.ErrOwnerIntegrity
	}
	ids := make(map[int]bool, len(master.Horses))
	for _, h := range master.Horses {
		ids[h.ID] = true
	}
	for _, row := range rows {
		if !ids[int(row.HorseID)] || row.OwnershipID <= 0 || row.ValidFromUs <= 0 || !validOwnerLabel(int(row.OwnerID), row.DisplayName) {
			return nil, racing.ErrOwnerIntegrity
		}
		delete(ids, int(row.HorseID))
	}
	return rows, nil
}

func (t *racingFinanceTx) verifyOwnershipHistory(master racing.Master) error {
	q := sqlc.New(t.tx)
	state, err := q.OwnerState(t.ctx)
	if err != nil {
		return err
	}
	history, err := q.OwnerHistory(t.ctx)
	if err != nil {
		return err
	}
	next := make(map[int32]int64, len(master.Horses))
	for _, h := range master.Horses {
		next[int32(h.ID)] = state.BoundUs
	}
	for _, p := range history {
		if p.ValidFromUs != next[p.HorseID] || p.ValidFromUs <= 0 || p.ValidToUs != 0 && p.ValidToUs <= p.ValidFromUs ||
			(p.ValidToUs == 0) != p.Active.Valid || p.Active.Valid && p.Active.Int16 != 1 {
			return racing.ErrOwnerIntegrity
		}
		next[p.HorseID] = p.ValidToUs
	}
	for _, expected := range next {
		if expected != 0 {
			return racing.ErrOwnerIntegrity
		}
	}
	return nil
}

func (t *racingFinanceTx) OwnerDirectory(master racing.Master) (racing.OwnerBook, string, error) {
	var b racing.OwnerBook
	q := sqlc.New(t.tx)
	state, err := q.OwnerState(t.ctx)
	if errors.Is(err, sql.ErrNoRows) {
		if len(master.Horses) != 0 {
			return b, "", racing.ErrOwnerIntegrity
		}
		dirty, e := q.OwnerBootstrapDirty(t.ctx)
		if e != nil {
			return b, "", e
		}
		if dirty.Valid && !dirty.Bool {
			return b, "", nil
		}
		return b, "", racing.ErrOwnerIntegrity
	}
	if err != nil {
		return b, "", err
	}
	b.Revision, b.NextID = state.Revision, int(state.NextOwnerID)
	owners, err := q.ListRacingOwners(t.ctx)
	if err != nil {
		return b, "", err
	}
	if (state.BoundUs == 0) != (len(master.Horses) == 0) || len(owners)+1 != b.NextID || len(owners) == 0 || state.BoundUs == 0 && (state.Revision != 1 || b.NextID != 2) {
		return b, "", racing.ErrOwnerIntegrity
	}
	used := map[string]bool{}
	for i, o := range owners {
		v := racing.OwnerIdentity{Name: o.DisplayName, Crown: o.Crown, Placement: o.Placement}
		normalized, err := racing.NormalizeOwnerIdentity(v)
		key := strings.ToLower(v.Name)
		if err != nil || v != normalized || used[key] || int(o.OwnerID) != i+1 ||
			i == 0 && o.Kind != racing.OwnerSystem || i > 0 && (o.Kind != racing.OwnerNPC || key == "fra") {
			return b, "", racing.ErrOwnerIntegrity
		}
		used[key] = true
		b.Owners = append(b.Owners, racing.Owner{ID: int(o.OwnerID), OwnerIdentity: v, Kind: o.Kind, Revision: o.Revision})
	}
	rows, err := currentOwnerRows(t.ctx, q, master)
	if err != nil {
		return b, "", err
	}
	names := map[int]string{}
	for _, h := range master.Horses {
		names[h.ID] = h.Name
	}
	for _, r := range rows {
		b.Horses = append(b.Horses, racing.OwnedHorse{ID: int(r.HorseID), Name: names[int(r.HorseID)], OwnerID: int(r.OwnerID), OwnershipID: r.OwnershipID, SinceUS: r.ValidFromUs})
	}
	return b, state.LegacyThrough, nil
}

func (t *racingFinanceTx) ownerBook() (racing.OwnerBook, error) {
	var b racing.OwnerBook
	master, err := t.Master()
	if err != nil {
		return b, err
	}
	b, _, err = t.OwnerDirectory(master)
	if err != nil {
		return b, err
	}
	if err = t.verifyOwnershipHistory(master); err != nil {
		return b, err
	}
	rows, err := sqlc.New(t.tx).OwnerRaceLocks(t.ctx)
	if err != nil {
		return b, err
	}
	horses := map[int]*racing.OwnedHorse{}
	for i := range b.Horses {
		horses[b.Horses[i].ID] = &b.Horses[i]
	}
	for _, row := range rows {
		var frozen financeFrozen
		if !row.Frozen.Valid || json.Unmarshal([]byte(row.Frozen.String), &frozen) != nil || frozen.Input == nil ||
			frozen.Input.RaceID != row.ID || len(frozen.Input.Entries) == 0 || len(frozen.Input.Entries) != len(frozen.Input.Race.Entries) {
			return b, racing.ErrOwnerIntegrity
		}
		// 欠損した出走馬だけをロック対象外にしてしまわないよう、凍結番組とIDを照合する。
		expected := map[int]int{}
		for _, e := range frozen.Input.Race.Entries {
			expected[e.HorseID] = e.Number
		}
		for _, e := range frozen.Input.Entries {
			h := horses[e.Horse.ID]
			if h == nil || h.LockedRace != "" || e.Number <= 0 || expected[e.Horse.ID] != e.Number {
				return b, racing.ErrOwnerIntegrity
			}
			h.LockedRace = row.ID
		}
	}
	return b, nil
}

// 管理UIの照会とプレビューは通常の読取専用スナップショットを使う。
// 管理ロックのupsert、確認トークン保存、台帳更新は行わない。
func (r *RacingFinanceRepository) RacingOwners(ctx context.Context, records bool) (usecase.RacingOwnerList, error) {
	return usecase.NewRacingRead(&RacingReadRepository{db: r.db, clock: r.clock}).RacingOwners(ctx, records)
}

func (r *RacingFinanceRepository) PreviewOwnerChange(ctx context.Context, req racing.OwnerRequest, actor usecase.RacingAdminActor) (out usecase.RacingOwnerConfirmation, err error) {
	reader := &RacingReadRepository{db: r.db, clock: r.clock}
	err = reader.View(ctx, func(snapshot usecase.RacingReadSnapshot) error {
		t := snapshot.(*racingFinanceTx)
		settings, replay, e := t.validateAdmin(actor, "owner-change", false)
		if e != nil {
			return e
		}
		if replay {
			return usecase.ErrFinanceConflict
		}
		book, e := t.ownerBook()
		if e != nil {
			return e
		}
		out, e = usecase.PlanRacingOwners(book, req, actor, settings, t.now)
		return e
	})
	return
}

func (r *RacingFinanceRepository) ApplyOwnerChange(ctx context.Context, c usecase.RacingOwnerConfirmation, actor usecase.RacingAdminActor) error {
	if actor.UserID != c.Actor.UserID || actor.GuildID != c.Actor.GuildID {
		return usecase.ErrFinanceState
	}
	return r.Transact(ctx, func(tx usecase.RacingFinanceTx) error {
		t := tx.(*racingFinanceTx)
		q := sqlc.New(t.tx)
		settings, replay, err := t.validateAdmin(actor, "owner-change", false)
		if err != nil {
			return err
		}
		if replay {
			raw, err := q.OwnerChangeReceipt(ctx, sql.NullString{String: actor.InteractionID, Valid: true})
			if err != nil {
				return err
			}
			var saved struct{ Digest string }
			if json.Unmarshal([]byte(raw), &saved) != nil || saved.Digest != c.Digest() {
				return usecase.ErrFinanceConflict
			}
			return nil
		}
		book, err := t.ownerBook()
		if err != nil {
			return err
		}
		if err = c.Recheck(book, actor, settings, t.now); err != nil {
			return err
		}
		p, now := c.Plan, t.now.UnixMicro()
		if len(p.Changes) == 0 && len(p.Moves) == 0 {
			return racing.ErrOwnerInput
		}
		if err = ownerAffected(q.AdvanceOwnerState(ctx, sqlc.AdvanceOwnerStateParams{NextOwnerID: int32(p.NextID), Revision: p.Revision})); err != nil {
			return err
		}
		for _, o := range p.Changes {
			if o.ID >= book.NextID {
				err = q.CreateRacingOwner(ctx, sqlc.CreateRacingOwnerParams{OwnerID: int32(o.ID), Kind: o.Kind, DisplayName: o.Name, Crown: o.Crown, Placement: o.Placement, CreatedUs: now, UpdatedUs: now})
			} else {
				err = ownerAffected(q.EditRacingOwner(ctx, sqlc.EditRacingOwnerParams{OwnerID: int32(o.ID), Revision: o.Revision - 1, DisplayName: o.Name, Crown: o.Crown, Placement: o.Placement, UpdatedUs: now}))
			}
			if err != nil {
				return err
			}
		}
		for _, m := range p.Moves {
			h := m.Horse
			if now <= h.SinceUS {
				return racing.ErrOwnerIntegrity
			}
			if err = ownerAffected(q.CloseOwnership(ctx, sqlc.CloseOwnershipParams{HorseID: int32(h.ID), OwnerID: int32(h.OwnerID), OwnershipID: h.OwnershipID, ValidToUs: now})); err != nil {
				return err
			}
			if err = q.BeginOwnership(ctx, sqlc.BeginOwnershipParams{HorseID: int32(h.ID), OwnerID: int32(m.To), ValidFromUs: now}); err != nil {
				return err
			}
		}
		// 操作理由・確認元・確定時刻・差分・独立seedを監査。再送は同一payloadのみ成功とする。
		return t.recordManagement(actor, "owner-change", map[string]any{"revision": book.Revision, "owners": p.Before},
			map[string]any{"Digest": c.Digest(), "request": c.Request, "plan": p, "from": c.Actor.InteractionID, "revision": book.Revision + 1})
	})
}
