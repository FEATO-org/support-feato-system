package usecase

import (
	"cmp"
	"context"
	"slices"
)

// 許可した型だけを通す。旧版・未対応の値をそのまま公開したり、特性から推定したりしない。
type RacingTrainerType string

func publicTrainerType(raw string) RacingTrainerType {
	switch raw {
	case "standard", "individual":
		return RacingTrainerType(raw)
	default:
		return ""
	}
}

func (t RacingTrainerType) Label() string {
	switch t {
	case "standard":
		return "標準型"
	case "individual":
		return "個性型"
	default:
		return "不明"
	}
}

// RacingTrainerProfiles は競馬新聞・調教師詳細で共用する1回分の公開投影。
// 競走指定時は当該出走表の馬・担当者だけ。全厩舎比較の分母は当該担当者に限らない。
type RacingTrainerProfiles struct {
	RacingHorseProfiles
	Trainers   []RacingTrainerProfile
	AllStables RacingTrainerPeriods
}

func (b RacingTrainerProfiles) Trainer(id int) (RacingTrainerProfile, bool) {
	for _, t := range b.Trainers {
		if t.ID == id {
			return t, true
		}
	}
	return RacingTrainerProfile{}, false
}

// Assigned は現在なら所属馬をID順、競走指定なら当時の担当馬を馬番順に返す。
func (b RacingTrainerProfiles) Assigned(id int) []RacingProfile {
	var horses []RacingProfile
	for _, h := range b.Horses {
		if id > 0 && h.TrainerID == id {
			horses = append(horses, h)
		}
	}
	return horses
}

type RacingTrainerProfile struct {
	ID   int
	Name string
	Type RacingTrainerType
	RacingTrainerPeriods
	Recent []RacingStart
}

type RacingTrainerPeriods struct {
	Total, FourWeeks RacingTrainerPerformance
}

type RacingTrainerPerformance struct {
	RacingPerformance
	Gate      RacingGateRecord
	ByHorse   map[int]RacingTrainerHorseRecord
	ByComment map[string]map[string]RacingRecord // 公開コメントの版 → 当時の文字列
}

type RacingTrainerHorseRecord struct {
	RacingRecord
	Name      string
	lastStart int64
}

func (p *RacingTrainerPerformance) observe(s RacingStart, gate racingGateObservation) {
	p.RacingPerformance.observe(s)
	p.Gate.observe(gate, s.Generated)
	if p.ByHorse == nil {
		p.ByHorse = map[int]RacingTrainerHorseRecord{}
		p.ByComment = map[string]map[string]RacingRecord{}
	}
	h := p.ByHorse[s.HorseID]
	// 転厩前の戦績に現マスターの名前・所属を上書きしない。
	if h.Starts == 0 || h.lastStart < s.Start.UnixMicro() {
		h.Name, h.lastStart = s.Horse, s.Start.UnixMicro()
	}
	h.observe(s)
	p.ByHorse[s.HorseID] = h
	comments := p.ByComment[s.CommentVersion]
	observeBucket(&comments, s.Comment, s)
	p.ByComment[s.CommentVersion] = comments
}

func (p *RacingTrainerPeriods) observe(period RacingPeriod, s RacingStart, gate racingGateObservation) {
	p.Total.observe(s, gate)
	if !s.Start.Before(period.From) && s.Start.Before(period.To) {
		p.FourWeeks.observe(s, gate)
	}
}

type racingTrainerBatch struct {
	profiles map[int]*RacingTrainerProfile
	all      RacingTrainerPeriods
}

func (b *racingTrainerBatch) register(id int, name string, kind RacingTrainerType) {
	if id <= 0 {
		return
	}
	if t := b.profiles[id]; t != nil {
		// 同じIDに矛盾した旧情報がある場合も走査順で表示が変わらないようにする。
		if t.Type != kind {
			t.Type = ""
		}
		if t.Name != name {
			t.Name = "不明"
		}
		return
	}
	b.profiles[id] = &RacingTrainerProfile{ID: id, Name: name, Type: kind}
}

func (b *racingTrainerBatch) observe(period RacingPeriod, s RacingStart, gate racingGateObservation) {
	if s.TrainerID <= 0 {
		return // 元の担当者不明。現在の所属で補完しない。
	}
	// 全厩舎の分母は延べ出走。厩舎別の率を再平均せず、過去の担当者も含める。
	b.all.observe(period, s, gate)
	if t := b.profiles[s.TrainerID]; t != nil {
		t.observe(period, s, gate)
		t.Recent = recentRacingStarts(t.Recent, s)
	}
}

func trainerProfiles(tx RacingReadSnapshot, raceID string) (RacingTrainerProfiles, error) {
	var batch RacingTrainerProfiles
	batch.RaceID, batch.AsOf = raceID, tx.Now()
	trainers := racingTrainerBatch{profiles: map[int]*RacingTrainerProfile{}}
	horses, err := racingProfileBatch(tx, &batch.RacingAsOf, &trainers)
	if err != nil {
		return RacingTrainerProfiles{}, err
	}
	batch.Horses = sortedRacingHorses(horses, raceID)
	for _, t := range trainers.profiles {
		batch.Trainers = append(batch.Trainers, *t)
	}
	slices.SortFunc(batch.Trainers, func(a, b RacingTrainerProfile) int { return cmp.Compare(a.ID, b.ID) })
	batch.AllStables = trainers.all
	return batch, nil
}

func (s *RacingRead) TrainerProfiles(ctx context.Context, raceID string) (RacingTrainerProfiles, error) {
	var batch RacingTrainerProfiles
	err := s.store.View(ctx, func(tx RacingReadSnapshot) (err error) {
		batch, err = trainerProfiles(tx, raceID)
		return err
	})
	if err != nil {
		return RacingTrainerProfiles{}, err
	}
	return batch, nil
}

// 既存の Profile(..., true) と最低5出走のランキングは従来の公開型を維持する。
func legacyTrainerProfiles(tx RacingReadSnapshot) (map[int]*RacingProfile, error) {
	batch, err := trainerProfiles(tx, "")
	if err != nil {
		return nil, err
	}
	out := map[int]*RacingProfile{}
	for _, t := range batch.Trainers {
		p := &RacingProfile{ID: t.ID, Name: t.Name, TrainerType: t.Type, Total: t.Total.RacingPerformance,
			FourWeeks: t.FourWeeks.RacingPerformance, Recent: t.Recent}
		for _, h := range batch.Assigned(t.ID) {
			p.Horses = append(p.Horses, h.Name)
		}
		out[t.ID] = p
	}
	return out, nil
}
