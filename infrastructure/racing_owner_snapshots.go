package infrastructure

import (
	"time"

	"github.com/FEATO-org/support-feato-system/db/sqlc"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

// 発売と実発走の保存トランザクション内でのみ呼ぶ。予定時刻・結果確定時刻は使わない。
func (t *racingFinanceTx) freezeOwners(r usecase.FinanceRace) error {
	stage, at := "open", r.OpenedAt
	if r.State == usecase.Running {
		stage, at = "start", r.ActualStart
	}
	q := sqlc.New(t.tx)
	state, err := q.OwnerState(t.ctx)
	if err != nil {
		return err
	}
	if r.ID <= state.LegacyThrough {
		if stage == "start" {
			return nil
		}
		return racing.ErrOwnerIntegrity
	}
	if state.BoundUs <= 0 || at.UnixMicro() < state.BoundUs || !at.Equal(t.now) || r.Input == nil || len(r.Input.Entries) == 0 {
		return racing.ErrOwnerIntegrity
	}
	master, err := t.Master()
	if err != nil {
		return err
	}
	rows, err := currentOwnerRows(t.ctx, q, master)
	if err != nil {
		return err
	}
	owners := map[int]sqlc.CurrentOwnersRow{}
	for _, o := range rows {
		owners[int(o.HorseID)] = o
	}
	if stage == "start" {
		// 新契約で発売記録が欠けたら、現在の所有者で補修せず失敗させる。
		opened := r
		opened.ActualStart = time.Time{}
		if _, err := t.FrozenOwners(opened); err != nil {
			return err
		}
	}
	for _, entry := range r.Input.Entries {
		o, found := owners[entry.Horse.ID]
		if !found || o.ValidFromUs > at.UnixMicro() || o.UpdatedUs > at.UnixMicro() || !validOwnerLabel(int(o.OwnerID), o.DisplayName) {
			return racing.ErrOwnerIntegrity
		}
		if err = q.SaveOwnerSnapshot(t.ctx, sqlc.SaveOwnerSnapshotParams{
			RaceID: r.ID, Stage: stage, HorseID: o.HorseID, OwnerID: o.OwnerID, OwnershipID: o.OwnershipID, DisplayName: o.DisplayName, FrozenUs: at.UnixMicro(),
		}); err != nil {
			return err
		}
	}
	_, err = t.FrozenOwners(r)
	return err
}

func validOwnerLabel(id int, name string) bool {
	identity, err := racing.NormalizeOwnerIdentity(racing.OwnerIdentity{Name: name})
	return id > 0 && err == nil && identity.Name == name
}

func (t *racingFinanceTx) FrozenOwners(r usecase.FinanceRace) (usecase.RacingCardOwners, error) {
	var empty usecase.RacingCardOwners
	rows, err := sqlc.New(t.tx).RaceOwnerSnapshots(t.ctx, r.ID)
	if err != nil {
		return empty, err
	}
	if len(rows) == 0 || rows[0].BoundUs <= 0 || r.Input == nil {
		return empty, racing.ErrOwnerIntegrity
	}
	if r.ID <= rows[0].LegacyThrough {
		if rows[0].HorseID.Valid {
			return empty, racing.ErrOwnerIntegrity
		}
		return usecase.RacingCardOwners{Legacy: true}, nil
	}
	out := usecase.RacingCardOwners{Open: map[int]usecase.RacingOwnerRef{}, Start: map[int]usecase.RacingOwnerRef{}}
	periods := map[int]int64{}
	for _, row := range rows {
		id := int(row.HorseID.Int32)
		name := usecase.RacingOwnerRef{ID: int(row.OwnerID.Int32), Name: row.DisplayName.String}
		if !validOwnerLabel(name.ID, name.Name) || id <= 0 || row.OwnershipID.Int64 <= 0 {
			return empty, racing.ErrOwnerIntegrity
		}
		switch row.Stage.String {
		case "open":
			if row.FrozenUs.Int64 != financeMicros(r.OpenedAt) {
				return empty, racing.ErrOwnerIntegrity
			}
			periods[id] = row.OwnershipID.Int64
			out.Open[id] = name
		case "start":
			if row.FrozenUs.Int64 != financeMicros(r.ActualStart) || periods[id] != row.OwnershipID.Int64 {
				return empty, racing.ErrOwnerIntegrity
			}
			out.Start[id] = name
		default:
			return empty, racing.ErrOwnerIntegrity
		}
	}
	n := len(r.Input.Entries)
	if n == 0 || len(out.Open) != n || !r.ActualStart.IsZero() && len(out.Start) != n || r.ActualStart.IsZero() && len(out.Start) != 0 {
		return empty, racing.ErrOwnerIntegrity
	}
	for _, e := range r.Input.Entries {
		if out.Open[e.Horse.ID].ID == 0 || !r.ActualStart.IsZero() && out.Start[e.Horse.ID].ID == 0 {
			return empty, racing.ErrOwnerIntegrity
		}
	}
	return out, nil
}

// 各馬につき1クエリにはしない。対象競走では発売時点に存在しなかった値を読まない。
func (t *racingFinanceTx) ProfileOwners(id string, asOf time.Time) (map[int]usecase.RacingOwnerRef, error) {
	q := sqlc.New(t.tx)
	refs := map[int]usecase.RacingOwnerRef{}
	if id == "" {
		rows, err := q.CurrentOwners(t.ctx)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if !validOwnerLabel(int(r.OwnerID), r.DisplayName) {
				return nil, racing.ErrOwnerIntegrity
			}
			refs[int(r.HorseID)] = usecase.RacingOwnerRef{ID: int(r.OwnerID), Name: r.DisplayName}
		}
		return refs, nil
	}
	rows, err := q.ProfileOwnerSnapshots(t.ctx, id)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 || rows[0].BoundUs <= 0 {
		return nil, racing.ErrOwnerIntegrity
	}
	if id <= rows[0].LegacyThrough {
		if rows[0].HorseID.Valid {
			return nil, racing.ErrOwnerIntegrity
		}
		return nil, nil
	}
	for _, r := range rows {
		if !validOwnerLabel(int(r.OwnerID.Int32), r.DisplayName.String) || r.HorseID.Int32 <= 0 || r.FrozenUs.Int64 != asOf.UnixMicro() {
			return nil, racing.ErrOwnerIntegrity
		}
		refs[int(r.HorseID.Int32)] = usecase.RacingOwnerRef{ID: int(r.OwnerID.Int32), Name: r.DisplayName.String}
	}
	return refs, nil
}

func (t *racingFinanceTx) OwnerStarters() (map[string]map[int]int, error) {
	rows, err := sqlc.New(t.tx).OwnerStarters(t.ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]map[int]int{}
	for _, r := range rows {
		if out[r.RaceID] == nil {
			out[r.RaceID] = map[int]int{}
		}
		out[r.RaceID][int(r.HorseID)] = int(r.OwnerID)
	}
	return out, nil
}
