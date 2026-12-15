package infrastructure

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/FEATO-org/support-feato-system/db/sqlc"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

// 管理ロックとマスター行を取得済みの取引専用。導入痕跡のある欠損は
// 再発番で上書きしない。未初期化環境ではマスター生成まで空のままとする。
func (r *RacingRepository) preparePedigree(ctx context.Context, tx *sql.Tx, master racing.Master) error {
	q := sqlc.New(tx)
	state, err := q.PedigreeState(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		dirty, err := q.PedigreeBootstrapDirty(ctx)
		if err != nil {
			return err
		}
		if !dirty.Valid || dirty.Bool {
			return racing.ErrPedigreeIntegrity
		}
		if len(master.Horses) == 0 {
			return nil
		}
		if err = q.StartPedigree(ctx); err != nil {
			return err
		}
		state = sqlc.RacingPedigreeState{ID: 1, Revision: 1, NextID: 1}
	} else if err != nil {
		return err
	} else if state.Revision < 2 || state.NextID < 2 {
		// 導入印だけの状態は、同一取引で全頭登録した正規データではない。
		return racing.ErrPedigreeIntegrity
	}
	book, err := loadPedigree(ctx, q, state)
	if err != nil {
		return err
	}
	added, err := book.Resolve(master, true)
	if err != nil || len(added) == 0 {
		return err
	}
	now, err := r.clock(ctx, tx)
	if err != nil {
		return err
	}
	t := &racingFinanceTx{ctx: ctx, tx: tx, now: now}
	if err = t.writePedigree(state.Revision, int(state.NextID), added, racing.PedigreeHorse{}); err != nil {
		return err
	}
	// 競走馬名や性別は監査にも複製せず、追加したID対応だけを残す。
	links := make(map[int]racing.PedigreeID, len(added))
	for _, h := range added {
		links[h.RaceHorseID] = h.ID
	}
	return t.recordManagement(usecase.RacingAdminActor{}, "pedigree-bind", nil, map[string]any{"links": links, "revision": state.Revision + 1})
}

func loadPedigree(ctx context.Context, q *sqlc.Queries, state sqlc.RacingPedigreeState) (racing.PedigreeBook, error) {
	var b racing.PedigreeBook
	rows, err := q.AllPedigreeHorses(ctx)
	if err != nil {
		return b, err
	}
	if len(rows) > racing.MaxPedigreeHorses || len(rows)+1 != int(state.NextID) {
		return b, racing.ErrPedigreeIntegrity
	}
	b.Revision = state.Revision
	b.Horses = make([]racing.PedigreeHorse, 0, len(rows))
	for _, row := range rows {
		if row.RaceHorseID.Valid == row.PedigreeName.Valid || row.RaceHorseID.Valid == row.PedigreeSex.Valid ||
			row.RaceHorseID.Valid && row.RaceHorseID.Int32 < 1 || row.SireID.Valid && row.SireID.Int32 < 1 || row.DamID.Valid && row.DamID.Int32 < 1 ||
			row.CreatedUs <= 0 || row.UpdatedUs < row.CreatedUs {
			return b, racing.ErrPedigreeIntegrity
		}
		b.Horses = append(b.Horses, racing.PedigreeHorse{
			ID: racing.PedigreeID(row.PedigreeHorseID), RaceHorseID: int(row.RaceHorseID.Int32), Name: row.PedigreeName.String, Sex: row.PedigreeSex.String,
			SireID: racing.PedigreeID(row.SireID.Int32), DamID: racing.PedigreeID(row.DamID.Int32), Revision: row.Revision,
		})
	}
	return b, nil
}

func (t *racingFinanceTx) PedigreeBook() (racing.PedigreeBook, error) {
	var b racing.PedigreeBook
	master, err := t.Master()
	if err != nil {
		return b, err
	}
	q := sqlc.New(t.tx)
	state, err := q.PedigreeState(t.ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return b, racing.ErrPedigreeIntegrity
	}
	if err != nil {
		return b, err
	}
	if state.Revision < 2 || state.NextID < 2 {
		return b, racing.ErrPedigreeIntegrity
	}
	b, err = loadPedigree(t.ctx, q, state)
	if err != nil {
		return b, err
	}
	_, err = b.Resolve(master, false)
	return b, err
}

func (t *racingFinanceTx) CurrentParents() (map[int]usecase.RacingParents, error) {
	rows, err := sqlc.New(t.tx).CurrentPedigreeParents(t.ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int]usecase.RacingParents, len(rows))
	for _, row := range rows {
		out[int(row.RaceHorseID.Int32)] = usecase.RacingParents{
			ID:   racing.PedigreeID(row.PedigreeHorseID),
			Sire: usecase.RacingPedigreeRef{ID: racing.PedigreeID(row.SireID.Int32), RaceHorseID: int(row.SireRaceID.Int32), Name: row.SireName.String, Sex: row.SireSex.String},
			Dam:  usecase.RacingPedigreeRef{ID: racing.PedigreeID(row.DamID.Int32), RaceHorseID: int(row.DamRaceID.Int32), Name: row.DamName.String, Sex: row.DamSex.String},
		}
	}
	return out, nil
}

// ID予約、親の新規登録、対象馬の更新、監査は呼出元の単一取引で成立させる。
func (t *racingFinanceTx) writePedigree(revision int64, nextID int, created []racing.PedigreeHorse, edit racing.PedigreeHorse) error {
	q := sqlc.New(t.tx)
	now := t.now.UnixMicro()
	one := func(n int64, err error) error {
		if err != nil {
			return err
		}
		if n != 1 {
			return usecase.ErrRacingConfirmationChanged
		}
		return nil
	}
	id := func(v racing.PedigreeID) sql.NullInt32 { return sql.NullInt32{Int32: int32(v), Valid: v != 0} }
	if err := one(q.AdvancePedigree(t.ctx, sqlc.AdvancePedigreeParams{Revision: revision, NextID: int32(nextID + len(created))})); err != nil {
		return err
	}
	for _, h := range created {
		err := q.CreatePedigreeHorse(t.ctx, sqlc.CreatePedigreeHorseParams{
			PedigreeHorseID: int32(h.ID), RaceHorseID: sql.NullInt32{Int32: int32(h.RaceHorseID), Valid: h.RaceHorseID != 0},
			PedigreeName: sql.NullString{String: h.Name, Valid: h.RaceHorseID == 0}, PedigreeSex: sql.NullString{String: h.Sex, Valid: h.RaceHorseID == 0},
			SireID: id(h.SireID), DamID: id(h.DamID), CreatedUs: now, UpdatedUs: now,
		})
		if err != nil {
			return err
		}
	}
	if edit.ID == 0 {
		return nil
	}
	return one(q.UpdatePedigreeHorse(t.ctx, sqlc.UpdatePedigreeHorseParams{
		PedigreeHorseID: int32(edit.ID), Revision: edit.Revision - 1, PedigreeName: sql.NullString{String: edit.Name, Valid: edit.RaceHorseID == 0},
		SireID: id(edit.SireID), DamID: id(edit.DamID), UpdatedUs: now,
	}))
}

func (r *RacingFinanceRepository) Pedigree(ctx context.Context, id racing.PedigreeID, horseID int) (usecase.RacingPedigree, error) {
	return usecase.NewRacingRead(&RacingReadRepository{db: r.db, clock: r.clock}).Pedigree(ctx, id, horseID)
}

const pedigreeChange = "pedigree-change"

func (r *RacingFinanceRepository) PreviewPedigreeChange(ctx context.Context, req racing.PedigreeRequest, actor usecase.RacingAdminActor) (out usecase.RacingPedigreeConfirmation, err error) {
	reader := &RacingReadRepository{db: r.db, clock: r.clock}
	err = reader.View(ctx, func(snapshot usecase.RacingReadSnapshot) error {
		t := snapshot.(*racingFinanceTx)
		settings, replay, e := t.validateAdmin(actor, pedigreeChange, false)
		if e != nil {
			return e
		}
		if replay {
			return usecase.ErrFinanceConflict
		}
		used, e := sqlc.New(t.tx).PedigreePreviewUsed(ctx, actor.InteractionID)
		if e != nil {
			return e
		}
		if used {
			return usecase.ErrFinanceConflict
		}
		b, e := t.PedigreeBook()
		if e != nil {
			return e
		}
		out, e = usecase.PlanRacingPedigree(b, req, actor, settings, t.now)
		return e
	})
	return
}

func (r *RacingFinanceRepository) ApplyPedigreeChange(ctx context.Context, c usecase.RacingPedigreeConfirmation, actor usecase.RacingAdminActor) error {
	if actor.UserID != c.Actor.UserID || actor.GuildID != c.Actor.GuildID || actor.InteractionID == c.Actor.InteractionID {
		return usecase.ErrFinanceState
	}
	// 通常管理操作と同じロック順。別々の個体の同時編集で循環が成立するのを防ぐ。
	return r.Transact(ctx, func(generic usecase.RacingFinanceTx) error {
		t := generic.(*racingFinanceTx)
		q := sqlc.New(t.tx)
		settings, replay, err := t.validateAdmin(actor, pedigreeChange, false)
		if err != nil {
			return err
		}
		if replay {
			raw, err := q.PedigreeChangeReceipt(ctx, sql.NullString{String: actor.InteractionID, Valid: true})
			if err != nil {
				return err
			}
			var saved struct{ Digest string }
			if json.Unmarshal([]byte(raw), &saved) != nil || saved.Digest != c.Digest() {
				return usecase.ErrFinanceConflict
			}
			return nil
		}
		used, err := q.PedigreePreviewUsed(ctx, c.Actor.InteractionID)
		if err != nil {
			return err
		}
		if used {
			return usecase.ErrFinanceConflict
		}
		b, err := t.PedigreeBook()
		if err != nil {
			return err
		}
		if err = c.Recheck(b, actor, settings, t.now); err != nil {
			return err
		}
		var edit racing.PedigreeHorse
		if c.Plan.Before.ID != 0 {
			edit = c.Plan.After
		}
		if err = t.writePedigree(b.Revision, len(b.Horses)+1, c.Plan.Created, edit); err != nil {
			return err
		}
		return t.recordManagement(actor, pedigreeChange,
			map[string]any{"revision": b.Revision, "horse": c.Plan.Before, "parents": c.Plan.OldParents},
			map[string]any{"Digest": c.Digest(), "from": c.Actor.InteractionID, "revision": b.Revision + 1, "reason": c.Request.Reason,
				"horse": c.Plan.After, "parents": c.Plan.NewParents, "created": c.Plan.Created})
	})
}
