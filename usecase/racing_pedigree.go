package usecase

import (
	"context"
	"errors"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/domain/repository"
)

// 現在の公開登録情報のみ。競走の内部入力・管理者・変更理由・revision を含めない。
type RacingPedigreeRef struct {
	ID          racing.PedigreeID
	RaceHorseID int
	Name, Sex   string
}

type RacingParents struct {
	ID        racing.PedigreeID
	Sire, Dam RacingPedigreeRef
}

type RacingSibling struct {
	Horse    RacingPedigreeRef
	Relation string
}

type RacingPedigree struct {
	Initialized bool
	Subject     RacingPedigreeRef
	Ancestors   [14]RacingPedigreeRef // 父・母、父父・父母・母父・母母、曾祖父母の順
	Offspring   []RacingPedigreeRef
	Siblings    []RacingSibling
	Directory   []RacingPedigreeRef // 一覧要求時だけ
}

type pedigreeSource interface {
	PedigreeBook() (racing.PedigreeBook, error)
	CurrentParents() (map[int]RacingParents, error)
}

func pedigreeRef(h racing.PedigreeHorse) RacingPedigreeRef {
	return RacingPedigreeRef{ID: h.ID, RaceHorseID: h.RaceHorseID, Name: h.Name, Sex: h.Sex}
}

// 片親共通で他方が不明なだけでは半兄弟と断定しない。
func siblingRelation(h, v racing.PedigreeHorse) string {
	sire := h.SireID != 0 && h.SireID == v.SireID
	dam := h.DamID != 0 && h.DamID == v.DamID
	switch {
	case h.ID == v.ID || !sire && !dam:
		return ""
	case sire && dam:
		return "全兄弟"
	case h.SireID == 0 || h.DamID == 0 || v.SireID == 0 || v.DamID == 0:
		return "片親共通（他方不明）"
	default:
		return "半兄弟"
	}
}

// 同じ祖先は複数の枠に出し、不明な枝は空のまま2枠ずつ展開する。
// 新規親は祖先未登録なので、先頭2枠だけ差し替えれば保存前の確認にも使える。
func pedigreeAncestors(b racing.PedigreeBook, parents [2]racing.PedigreeHorse) [14]RacingPedigreeRef {
	out := [14]RacingPedigreeRef{pedigreeRef(parents[0]), pedigreeRef(parents[1])}
	for i := range 6 {
		parent := b.Horse(out[i].ID)
		out[2*i+2] = pedigreeRef(b.Horse(parent.SireID))
		out[2*i+3] = pedigreeRef(b.Horse(parent.DamID))
	}
	return out
}

// 0,0 は一覧。個体指定は血統IDまたは競走馬IDの一方のみ。
func (s *RacingRead) Pedigree(ctx context.Context, id racing.PedigreeID, horseID int) (RacingPedigree, error) {
	var out RacingPedigree
	if id < 0 || horseID < 0 || id != 0 && horseID != 0 {
		return out, ErrFinanceState
	}
	err := s.store.View(ctx, func(tx RacingReadSnapshot) error {
		reader, ok := tx.(pedigreeSource)
		if !ok {
			return ErrFinanceState
		}
		book, err := reader.PedigreeBook()
		if errors.Is(err, repository.ErrRacingMasterMissing) {
			return nil
		}
		if err != nil {
			return err
		}
		out.Initialized = true
		if id == 0 && horseID == 0 {
			for _, h := range book.Horses {
				out.Directory = append(out.Directory, pedigreeRef(h))
			}
			return nil
		}
		if horseID > 0 {
			for _, h := range book.Horses {
				if h.RaceHorseID == horseID {
					id = h.ID
					break
				}
			}
		}
		h := book.Horse(id)
		if h.ID == 0 {
			return ErrFinanceMissing
		}
		out.Subject = pedigreeRef(h)
		out.Ancestors = pedigreeAncestors(book, [2]racing.PedigreeHorse{book.Horse(h.SireID), book.Horse(h.DamID)})
		for _, v := range book.Horses {
			if v.SireID == id || v.DamID == id {
				out.Offspring = append(out.Offspring, pedigreeRef(v))
			}
			if kind := siblingRelation(h, v); kind != "" {
				out.Siblings = append(out.Siblings, RacingSibling{Horse: pedigreeRef(v), Relation: kind})
			}
		}
		return nil
	})
	if err != nil {
		return RacingPedigree{}, err
	}
	return out, nil
}

// 全競走馬の父母だけを一括で取得し、同一スナップショットの競走馬一覧で名称を解決。
// ここでは全血統・産駒・兄弟も過去時点の名義も読まない。
func profileParents(tx RacingReadSnapshot, profiles map[int]*RacingProfile) error {
	reader, ok := tx.(pedigreeSource)
	if !ok {
		return ErrFinanceState
	}
	rows, err := reader.CurrentParents()
	if err != nil {
		return err
	}
	if len(rows) != len(profiles) {
		return racing.ErrPedigreeIntegrity
	}
	for id, p := range profiles {
		parents := rows[id]
		if parents.ID < 1 {
			return racing.ErrPedigreeIntegrity
		}
		for i, ref := range []*RacingPedigreeRef{&parents.Sire, &parents.Dam} {
			if ref.ID == 0 {
				continue
			}
			if ref.RaceHorseID != 0 {
				parent := profiles[ref.RaceHorseID]
				if parent == nil || rows[ref.RaceHorseID].ID != ref.ID {
					return racing.ErrPedigreeIntegrity
				}
				ref.Name, ref.Sex = parent.Name, parent.Sex
			}
			name, err := racing.NormalizePedigreeName(ref.Name)
			if err != nil || name != ref.Name || ref.Sex != [2]string{"male", "female"}[i] || ref.ID == parents.ID {
				return racing.ErrPedigreeIntegrity
			}
		}
		p.Parents = parents
	}
	return nil
}

type RacingPedigreeConfirmation struct {
	Actor               RacingAdminActor
	SettingsRevision    int64
	IssuedUS, ExpiresUS int64
	Request             racing.PedigreeRequest
	Plan                racing.PedigreePlan
	StateHash           string
	Ancestors           [14]RacingPedigreeRef
}

func PlanRacingPedigree(b racing.PedigreeBook, r racing.PedigreeRequest, a RacingAdminActor, settings RacingSettings, at time.Time) (RacingPedigreeConfirmation, error) {
	if !snowflake(a.GuildID) || !snowflake(a.UserID) || !snowflake(a.InteractionID) || settings.GuildID != a.GuildID {
		return RacingPedigreeConfirmation{}, ErrFinanceState
	}
	plan, err := racing.PlanPedigree(b, r)
	if err != nil {
		return RacingPedigreeConfirmation{}, err
	}
	return RacingPedigreeConfirmation{
		Actor: a, SettingsRevision: settings.Revision, IssuedUS: at.UnixMicro(), ExpiresUS: at.Add(2 * time.Minute).UnixMicro(),
		Request: r, Plan: plan, StateHash: masterChangeDigest(b), Ancestors: pedigreeAncestors(b, plan.NewParents),
	}, nil
}

func (c RacingPedigreeConfirmation) Digest() string { return masterChangeDigest(c) }

// 管理ロック下で、別の枝の変更・競走馬の改名・以前の確認内容の改変も検出する。
func (c RacingPedigreeConfirmation) Recheck(b racing.PedigreeBook, a RacingAdminActor, settings RacingSettings, now time.Time) error {
	if a.GuildID != c.Actor.GuildID || a.UserID != c.Actor.UserID || now.UnixMicro() < c.IssuedUS || now.UnixMicro() >= c.ExpiresUS ||
		settings.Revision != c.SettingsRevision || b.Revision != c.Plan.Revision {
		return ErrRacingConfirmationChanged
	}
	fresh, err := PlanRacingPedigree(b, c.Request, c.Actor, settings, time.UnixMicro(c.IssuedUS))
	if err != nil || fresh.Digest() != c.Digest() {
		return ErrRacingConfirmationChanged
	}
	return nil
}
