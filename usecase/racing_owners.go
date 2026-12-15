package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/domain/repository"
)

// 公開範囲は馬主の固定IDと表示情報だけ。期間ID、Discord ID、内部評価は渡さない。
type RacingOwnerRef struct {
	ID   int
	Name string
}

type RacingCardOwners struct {
	Current, Legacy bool
	Open, Start     map[int]RacingOwnerRef
}

type RacingOwnedHorse struct {
	ID, Division, TrainerID int
	Name, Trainer           string
}

type RacingOwnerProfile struct {
	RacingOwnerRef
	Kind, Crown, Placement   string
	Horses                   []RacingOwnedHorse
	Starts, Wins, GradedWins int
}

type RacingOwnerList struct {
	Initialized bool
	Owners      []RacingOwnerProfile
}

type ownerSource interface {
	OwnerDirectory(racing.Master) (racing.OwnerBook, string, error)
	OwnerStarters() (map[string]map[int]int, error)
	ProfileOwners(string, time.Time) (map[int]RacingOwnerRef, error)
	FrozenOwners(FinanceRace) (RacingCardOwners, error)
}

// 戦績が必要な詳細表示でも発走名義を一括取得し、全履歴は1回のみ走査する。
func (s *RacingRead) RacingOwners(ctx context.Context, withRecord bool) (RacingOwnerList, error) {
	var out RacingOwnerList
	err := s.store.View(ctx, func(tx RacingReadSnapshot) error {
		source, ok := tx.(ownerSource)
		if !ok {
			return ErrFinanceState
		}
		master, err := tx.Master()
		if err != nil && !errors.Is(err, repository.ErrRacingMasterMissing) {
			return err
		}
		book, legacy, err := source.OwnerDirectory(master)
		if err != nil {
			return err
		}
		out.Initialized = len(master.Horses) > 0
		index := map[int]int{}
		for _, o := range book.Owners {
			index[o.ID] = len(out.Owners)
			out.Owners = append(out.Owners, RacingOwnerProfile{RacingOwnerRef: RacingOwnerRef{ID: o.ID, Name: o.Name}, Kind: o.Kind, Crown: o.Crown, Placement: o.Placement})
		}
		trainers := map[int]string{}
		for _, tr := range master.Trainers {
			trainers[tr.ID] = tr.Name
		}
		horses := map[int]RacingOwnedHorse{}
		for _, h := range master.Horses {
			horses[h.ID] = RacingOwnedHorse{ID: h.ID, Name: h.Name, Division: h.Division, TrainerID: h.TrainerID, Trainer: trainers[h.TrainerID]}
		}
		for _, h := range book.Horses {
			p := &out.Owners[index[h.OwnerID]]
			p.Horses = append(p.Horses, horses[h.ID])
		}
		if !withRecord || !out.Initialized {
			return nil
		}
		historical, err := source.OwnerStarters()
		if err != nil {
			return err
		}
		records := make([]RacingRecord, len(out.Owners))
		scope := RacingAsOf{AsOf: tx.Now(), CourseNames: map[int]string{}}
		missing := false
		if err = walkRacingStarts(tx, &scope, func(start RacingStart, _ racingGateObservation) {
			if start.Generated || start.RaceID <= legacy {
				return
			}
			i, ok := index[historical[start.RaceID][start.HorseID]]
			if !ok {
				missing = true
				return
			}
			records[i].observe(start)
		}); err != nil {
			return err
		}
		if missing {
			return racing.ErrOwnerIntegrity
		}
		for i, r := range records {
			p := &out.Owners[i]
			p.Starts, p.Wins = r.Starts, r.Wins
			for _, n := range r.Grades {
				p.GradedWins += n
			}
		}
		return nil
	})
	if err != nil {
		return RacingOwnerList{}, err
	}
	return out, nil
}

// 予想画面では発売後の実発走名義や現在の情報を取り込まない。
func profileOwnerNames(tx RacingReadSnapshot, scope RacingAsOf, profiles map[int]*RacingProfile) error {
	reader, ok := tx.(ownerSource)
	if !ok {
		return nil
	} // 馬主を持たないシミュレーション等の読み取り元
	raceID := scope.RaceID
	if scope.Provisional {
		raceID = ""
	}
	refs, err := reader.ProfileOwners(raceID, scope.AsOf)
	if err != nil {
		return err
	}
	if refs == nil && raceID != "" {
		return nil
	} // 導入前の競走
	if !scope.Provisional && len(refs) != len(profiles) {
		return racing.ErrOwnerIntegrity
	}
	for id, p := range profiles {
		ref, found := refs[id]
		if !found {
			return racing.ErrOwnerIntegrity
		}
		p.Owner = ref
	}
	return nil
}

func cardOwnerNames(tx RacingReadSnapshot, card *PublicRacingCard, stored FinanceRace) error {
	source, ok := tx.(ownerSource)
	if !ok {
		return nil
	}
	if stored.Input != nil {
		frozen, err := source.FrozenOwners(stored)
		if err != nil {
			return err
		}
		card.Owners = frozen
		return nil
	}
	// 取消・過去の未発売枠に現在値を当てはめない。
	if card.Cancelled || !card.Scheduled.After(tx.Now()) {
		return nil
	}
	refs, err := source.ProfileOwners("", tx.Now())
	if err != nil {
		return err
	}
	card.Owners = RacingCardOwners{Current: true, Open: make(map[int]RacingOwnerRef, len(card.Entries))}
	for _, e := range card.Entries {
		if refs[e.HorseID].ID == 0 {
			return racing.ErrOwnerIntegrity
		}
		card.Owners.Open[e.HorseID] = refs[e.HorseID]
	}
	return nil
}

type RacingOwnerConfirmation struct {
	Actor               RacingAdminActor
	SettingsRevision    int64
	IssuedUS, ExpiresUS int64
	Request             racing.OwnerRequest
	Plan                racing.OwnerPlan
	StateHash           string
}

func ownerDigest(v any) string {
	b, _ := json.Marshal(v) // 所有情報の整数・文字列・真偽値だけを対象とする。
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func PlanRacingOwners(book racing.OwnerBook, req racing.OwnerRequest, actor RacingAdminActor, settings RacingSettings, at time.Time) (RacingOwnerConfirmation, error) {
	if !snowflake(actor.GuildID) || !snowflake(actor.UserID) || !snowflake(actor.InteractionID) || settings.GuildID != actor.GuildID {
		return RacingOwnerConfirmation{}, ErrFinanceState
	}
	plan, err := racing.PlanOwners(book, req)
	if err != nil {
		return RacingOwnerConfirmation{}, err
	}
	return RacingOwnerConfirmation{
		Actor: actor, SettingsRevision: settings.Revision, Request: req, Plan: plan, StateHash: ownerDigest(book),
		IssuedUS: at.UnixMicro(), ExpiresUS: at.Add(2 * time.Minute).UnixMicro(),
	}, nil
}

func (c RacingOwnerConfirmation) Digest() string { return ownerDigest(c) }

// 表示済みの内容、ロック対象、編集者、導入先、権限設定の変更をまとめて検出する。
func (c RacingOwnerConfirmation) Recheck(book racing.OwnerBook, actor RacingAdminActor, settings RacingSettings, now time.Time) error {
	if actor.GuildID != c.Actor.GuildID || actor.UserID != c.Actor.UserID || now.UnixMicro() < c.IssuedUS || now.UnixMicro() >= c.ExpiresUS ||
		c.StateHash != ownerDigest(book) || settings.Revision != c.SettingsRevision {
		return ErrRacingConfirmationChanged
	}
	fresh, err := PlanRacingOwners(book, c.Request, c.Actor, settings, time.UnixMicro(c.IssuedUS))
	if err != nil || fresh.Digest() != c.Digest() {
		return ErrRacingConfirmationChanged
	}
	return nil
}

// 既存マスターの採用と通常起動の両方で同じ移行契約を使う。
func prepareRacingOwners(ctx context.Context, store any) error {
	if r, ok := store.(interface{ PrepareRacingOwners(context.Context) error }); ok {
		return r.PrepareRacingOwners(ctx)
	}
	return nil
}
