package racing

// #125 の比較専用。既存マスター・公開 API・版レジストリには項目を追加しない。
import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"slices"
	"sync"
	"time"
)

const bodyVersion = "test-125-v1"

type bodyProfile struct {
	Base, Gait             int
	CustomBase, CustomGait bool
}

type bodyOverride struct{ Base, Gait *int }

type bodyBook struct {
	Version       string
	Revision      uint64
	MasterSHA     [32]byte
	NoCorrelation bool
	Horses        map[int]bodyProfile
}

func (p bodyProfile) valid() bool {
	return p.Base >= 380 && p.Base <= 580 && p.Base%2 == 0 && p.Gait >= -5 && p.Gait <= 5
}

// 旧エンジンの乱数・走法・基準体重・当日変動を相互に消費しない。
func bodyRNG(seed int64, id, purpose int) *rand.Rand {
	return rand.New(rand.NewPCG(randomBits(seed, id, 12500+purpose), randomBits(seed, id, 12600+purpose)))
}

func bodyMean(h Horse, noCorrelation bool) float64 {
	mean := map[string]float64{"male": 480, "female": 455, "gelding": 475}[h.Sex]
	if noCorrelation {
		return mean
	}
	top := slices.Max(h.Distance[:])
	var sum, n float64
	for i, v := range h.Distance {
		if v == top {
			sum += [4]float64{5, 2, 0, -5}[i]
			n++
		}
	}
	return mean + sum/n
}

func bodyGait(draw int) int {
	for i, n := range [...]int{3, 5, 8, 12, 14, 16, 14, 12, 8, 5, 3} {
		if draw < n {
			return i - 5
		}
		draw -= n
	}
	panic("gait draw out of range")
}

// R01。保存済みの版では再抽選も上書きもしない。0の指定と未指定は別。
func prepareBodies(m Master, revision uint64, noCorrelation bool, custom map[int]bodyOverride, saved *bodyBook) (bodyBook, error) {
	if err := ValidateMaster(m); err != nil {
		return bodyBook{}, err
	}
	data, err := json.Marshal(m)
	if err != nil {
		return bodyBook{}, err
	}
	book := bodyBook{Version: bodyVersion, Revision: revision, MasterSHA: sha256.Sum256(data), NoCorrelation: noCorrelation, Horses: map[int]bodyProfile{}}
	if saved != nil && (len(custom) != 0 || saved.Version != book.Version || saved.MasterSHA != book.MasterSHA ||
		saved.Revision != revision || saved.NoCorrelation != noCorrelation || len(saved.Horses) != len(m.Horses)) {
		return bodyBook{}, fmt.Errorf("invalid physique revision")
	}
	for id := range custom {
		if id < 1 || id > 40 {
			return bodyBook{}, fmt.Errorf("unknown custom horse")
		}
	}
	key := sha256.Sum256(fmt.Appendf(nil, "%s/%s/%d/%d", bodyVersion, m.Version, m.Seed, revision))
	seed := int64(binary.LittleEndian.Uint64(key[:8]))
	for _, h := range m.Horses {
		var p bodyProfile
		if saved != nil {
			p = saved.Horses[h.ID]
		} else {
			v := custom[h.ID]
			if v.Base != nil {
				p.Base, p.CustomBase = *v.Base, true
			} else {
				rng := bodyRNG(seed, h.ID, 2)
				mean := bodyMean(h, noCorrelation)
				for range 128 {
					kg := mean + 28*rng.NormFloat64()
					if kg >= 380 && kg <= 580 {
						p.Base = 2 * int(math.Round(kg/2))
						break
					}
				}
			}
			if v.Gait != nil {
				p.Gait, p.CustomGait = *v.Gait, true
			} else {
				p.Gait = bodyGait(bodyRNG(seed, h.ID, 3).IntN(100))
			}
		}
		if !p.valid() {
			return bodyBook{}, fmt.Errorf("invalid physique for horse %d", h.ID)
		}
		book.Horses[h.ID] = p
	}
	return book, nil
}

type weightProcess struct{ Tau, Loss, Sigma float64 }

var bodyModels = map[string]weightProcess{
	"B": {2, .25, 1.35}, "slow": {3, .4, 1.35}, "wide": {2, .25, 1.65}, "L0": {2, 0, 1.35},
}

type actualWeight struct {
	Start    time.Time
	KG, Base int
}

type bodyMeasure struct {
	Profile        bodyProfile
	KG, PreviousKG int
}

func (v bodyMeasure) deviation() float64 {
	return 100 * float64(v.KG-v.Profile.Base) / float64(v.Profile.Base)
}

func validKG(base, kg int) bool {
	return base >= 380 && base <= 580 && base%2 == 0 && kg%2 == 0 && kg >= base-8*base/100 && kg <= base+8*base/100
}

// R02。丸めた実測値を次の状態にも判定にも使う。日時だけの旧履歴は欠測。
func (p weightProcess) weigh(profile bodyProfile, previous actualWeight, start time.Time, z float64) (bodyMeasure, error) {
	if !profile.valid() || !finite(z) || start.IsZero() || !finite(p.Tau) || p.Tau <= 0 ||
		!finite(p.Loss) || p.Loss < 0 || !finite(p.Sigma) || p.Sigma <= 0 ||
		(!previous.Start.IsZero() && start.Sub(previous.Start) < 23*time.Hour) ||
		(previous.KG == 0 && previous.Base != 0) ||
		(previous.KG != 0 && (previous.Start.IsZero() || !validKG(previous.Base, previous.KG))) {
		return bodyMeasure{}, fmt.Errorf("invalid weight input")
	}
	x := z * p.Sigma
	if previous.KG != 0 {
		t := start.Sub(previous.Start).Hours() / 24
		prior := 100 * float64(previous.KG-previous.Base) / float64(previous.Base)
		x += math.Exp(-t/p.Tau)*prior - p.Loss*math.Exp(-max(0, t-1)/2)
	}
	if !finite(x) {
		return bodyMeasure{}, fmt.Errorf("non-finite weight")
	}
	// 整数kgの許容幅を偶数に切り下げてから格子を制限する。
	w := profile.Base
	bound := 2 * (w * 8 / 200)
	kg := 2 * int(math.Round(float64(w)*(1+clamp(x, -8, 8)/100)/2))
	return bodyMeasure{profile, max(w-bound, min(w+bound, kg)), previous.KG}, nil
}

type bodyRule struct {
	Weight string
	Gait   bool
	Scale  float64
}

type bodyCard struct {
	Version, RaceID, Model string
	MasterSHA, InputSHA    [32]byte
	Revision               uint64
	Seed                   int64
	Rule                   bodyRule
	At                     time.Time
	Rows                   map[int]bodyMeasure
}

// 発売時点の今回値を固定する。番組の取消・旧版への後付けは受け付けない。
func weighCard(in EngineInput, book bodyBook, last map[int]actualWeight, seed int64, model string, rule bodyRule) (bodyCard, error) {
	if err := ValidateEngineInput(in); err != nil {
		return bodyCard{}, err
	}
	if book.Version != bodyVersion || book.MasterSHA == ([32]byte{}) || !rule.valid() {
		return bodyCard{}, fmt.Errorf("invalid study settings")
	}
	data, err := json.Marshal(in)
	if err != nil {
		return bodyCard{}, err
	}
	card := bodyCard{InputSHA: sha256.Sum256(data), Version: bodyVersion, RaceID: in.RaceID, At: in.Race.Start, Model: model, Seed: seed, Rule: rule, Revision: book.Revision, MasterSHA: book.MasterSHA, Rows: map[int]bodyMeasure{}}
	for _, e := range in.Entries {
		id := e.Horse.ID
		v, err := bodyModels[model].weigh(book.Horses[id], last[id], card.At, bodyRNG(seed, id, 4).NormFloat64())
		if err != nil {
			return bodyCard{}, err
		}
		card.Rows[id] = v
	}
	return card, nil
}

// 直列の発売→発走を再現する試験用ジャーナル。凍結値は公開行と別に保存し、
// 再起動後の同じ競走には初回の値を返す。出走取消・中止は実出走に含めない。
type bodyJournal struct {
	mu    sync.Mutex
	Last  map[int]actualWeight
	Open  string
	Cards map[string]bodyCard
	// 旧確定分は新しいカードに差し替えない。中止・取消は履歴から除外。
	Legacy map[string]bool
	Starts map[int][]publicStart
}

func (j *bodyJournal) freeze(in EngineInput, b bodyBook, seed int64, rule bodyRule) (bodyCard, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.Legacy[in.RaceID] {
		return bodyCard{}, fmt.Errorf("legacy race locked")
	}
	card, ok := j.Cards[in.RaceID]
	if ok {
		data, err := json.Marshal(in)
		if err != nil || sha256.Sum256(data) != card.InputSHA {
			return bodyCard{}, fmt.Errorf("race input changed")
		}
	} else {
		if j.Open != "" {
			return bodyCard{}, fmt.Errorf("previous start not resolved")
		}
		var err error
		card, err = weighCard(in, b, j.Last, seed, "B", rule)
		if err != nil {
			return bodyCard{}, err
		}
		if j.Cards == nil {
			j.Cards = map[string]bodyCard{}
		}
		j.Cards[in.RaceID] = card
		j.Open = in.RaceID
	}
	card.Rows = maps.Clone(card.Rows)
	return card, nil
}

func (j *bodyJournal) start(raceID string, actual time.Time, ids []int) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	card, ok := j.Cards[raceID]
	if !ok || j.Open != raceID || (len(ids) != 0 && (len(ids) < 4 || actual.Before(card.At))) {
		return fmt.Errorf("unexpected start")
	}
	updates := map[int]actualWeight{}
	for _, id := range ids {
		v, ok := card.Rows[id]
		if !ok || updates[id].KG != 0 || !actual.After(j.Last[id].Start) {
			return fmt.Errorf("invalid starter")
		}
		updates[id] = actualWeight{actual, v.KG, v.Profile.Base}
	}
	if j.Last == nil {
		j.Last = map[int]actualWeight{}
	}
	maps.Copy(j.Last, updates)
	if j.Starts == nil {
		j.Starts = map[int][]publicStart{}
	}
	for id := range updates {
		j.Starts[id] = append(j.Starts[id], publicStart{actual, card.Rows[id].public()})
	}
	j.Open = ""
	return nil
}

type publicStart struct {
	At   time.Time
	Body publicBody
}

// 詳細・新聞は対象競走の発売より前の実出走のみ。過去の走法を現在値で補完しない。
func (j *bodyJournal) history(id int, before time.Time) []publicStart {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []publicStart
	for _, v := range j.Starts[id] {
		if v.At.Before(before) {
			if v.Body.Change != nil {
				delta := *v.Body.Change
				v.Body.Change = &delta
			}
			out = append(out, v)
		}
	}
	return out
}
