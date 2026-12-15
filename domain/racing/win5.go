package racing

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"time"
)

// WIN5 は通常競走の券種ではない。以下は隔離検証用の候補であり、発売許可ではない。
const (
	Win5RuleVersion        = "W5-1"
	Win5PriceVersion       = "W5-A0-1"
	Win5Limit        int64 = 100
	Win5MinTenths          = 11
	Win5MaxTenths          = 10000
	Win5Parts        int64 = 1_000_000_000
)

var ErrWin5 = errors.New("invalid WIN5 contract or selection")

// Win5Book は非公開。価格計算に必要な各脚の確率を整数で保持し、発売後は
// 通常競走の調子・単勝価格・実発走・購入者の分布を一切参照しない。
type Win5Book struct {
	Week, ScheduleVersion, ScheduleSHA, MasterVersion string
	PriceVersion, RuleVersion                         string
	MinTenths, MaxTenths                              int
	Limit                                             int64
	Legs                                              [5]Win5Leg
}

type Win5Leg struct {
	RaceID, Name, Course string
	Start                time.Time
	Distance             int
	Entries              []Win5Entry
}
type Win5Entry struct {
	Number, HorseID, TrainerID int
	Name                       string
	Parts                      int64
}
type Win5Pick struct {
	RaceID  string
	HorseID int
}
type Win5Line [5]Win5Pick

func Win5ScheduleSHA(s Schedule) (string, error) {
	if !SupportsScheduleVersion(s.Version) || s.Week.IsZero() || !s.Week.Equal(WeekStart(s.Week)) || len(s.Races) != 14 {
		return "", ErrWin5
	}
	start := s.Week.Add(12*time.Hour + 30*time.Minute)
	for _, r := range s.Races {
		if !r.Start.Equal(start) || !r.ScheduledStart.IsZero() {
			return "", ErrWin5
		}
		start = NextRaceSlot(start)
	}
	// 番組の時刻・全出走表（馬番と並びを含む）を固定する。生成 seed は価格入力にしない。
	data, err := json.Marshal(struct {
		Version string
		Races   []Race
	}{s.Version, s.Races})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func FreezeWin5(m Master, s Schedule) (Win5Book, error) {
	digest, err := Win5ScheduleSHA(s)
	if err != nil || !SupportsMasterVersion(m.Version) || OddsVersion != "1" {
		return Win5Book{}, ErrWin5
	}
	book := Win5Book{Week: WeekStart(s.Week).Format(time.DateOnly), ScheduleSHA: digest, ScheduleVersion: s.Version, MasterVersion: m.Version,
		RuleVersion: Win5RuleVersion, PriceVersion: Win5PriceVersion, MinTenths: Win5MinTenths, MaxTenths: Win5MaxTenths, Limit: Win5Limit}
	horses := map[int]Horse{}
	trainers := map[int]Trainer{}
	courses := map[int]Course{}
	for _, h := range m.Horses {
		if _, exists := horses[h.ID]; exists {
			return Win5Book{}, ErrWin5
		}
		horses[h.ID] = h
	}
	for _, t := range m.Trainers {
		trainers[t.ID] = t
	}
	for _, c := range m.Courses {
		courses[c.ID] = c
	}
	for i, r := range s.Races[9:] {
		id := fmt.Sprintf("%s/%02d", book.Week, i+10)
		// A0 の能力評価のためだけの一時値。乱数を引かず、通常の発売入力を保存しない。
		in := EngineInput{RaceID: id, Race: r, Course: courses[r.CourseID], EngineVersion: EngineVersion, ConfigVersion: EngineConfigVersion2}
		for _, e := range r.Entries {
			h := horses[e.HorseID]
			in.Entries = append(in.Entries, EngineEntry{Horse: h, Trainer: trainers[h.TrainerID], Number: e.Number, Condition: ConditionNormal})
		}
		o, err := CalculateOdds(in)
		if err != nil {
			return Win5Book{}, ErrWin5
		}
		leg := Win5Leg{RaceID: id, Name: r.Name, Course: in.Course.Name, Distance: r.Distance, Start: r.Start.UTC()}
		// CalculateOdds は馬番昇順、同一競走内の重複・欠番を検証済み。
		for j, p := range o.Entries {
			h := horses[p.HorseID]
			parts := int64(math.Round(p.Probability * float64(Win5Parts)))
			if parts <= 0 || parts > Win5Parts || h.Name == "" {
				return Win5Book{}, ErrWin5
			}
			leg.Entries = append(leg.Entries, Win5Entry{Number: j + 1, HorseID: h.ID, Name: h.Name, TrainerID: h.TrainerID, Parts: parts})
		}
		book.Legs[i] = leg
	}
	return book, nil
}

func (b Win5Book) Cutoff() time.Time { return b.Legs[0].Start.Add(-5 * time.Minute) }

// 別脚への同一馬の選択は許可する。馬番だけでなく競走IDも位置ごとに検証する。
func (b Win5Book) Probability(line Win5Line) (*big.Rat, error) {
	if b.RuleVersion != Win5RuleVersion || b.PriceVersion != Win5PriceVersion || b.MinTenths != Win5MinTenths ||
		b.MaxTenths != Win5MaxTenths || b.Limit != Win5Limit || !SupportsMasterVersion(b.MasterVersion) ||
		!SupportsScheduleVersion(b.ScheduleVersion) || len(b.ScheduleSHA) != 64 {
		return nil, ErrWin5
	}
	num, den := big.NewInt(1), big.NewInt(1)
	for i, leg := range b.Legs {
		p := line[i]
		if p.RaceID != leg.RaceID || p.HorseID <= 0 || leg.RaceID != fmt.Sprintf("%s/%02d", b.Week, i+10) || len(leg.Entries) < 4 || len(leg.Entries) > 8 {
			return nil, ErrWin5
		}
		var weight, sum int64
		for j, e := range leg.Entries {
			if e.Number != j+1 || e.Parts <= 0 || e.Parts > Win5Parts {
				return nil, ErrWin5
			}
			sum += e.Parts
			if e.HorseID == p.HorseID {
				if weight != 0 {
					return nil, ErrWin5
				}
				weight = e.Parts
			}
		}
		if weight == 0 || sum < Win5Parts-4 || sum > Win5Parts+4 {
			return nil, ErrWin5
		}
		num.Mul(num, big.NewInt(weight))
		den.Mul(den, big.NewInt(Win5Parts))
	}
	return new(big.Rat).SetFrac(num, den), nil
}

// 0.90 / p の0.1倍未満を切り捨てる。積と除算は多倍長、上限適用後だけ int に変換。
func (b Win5Book) Quote(line Win5Line) (int, error) {
	p, err := b.Probability(line)
	if err != nil {
		return 0, err
	}
	x := new(big.Int).Mul(big.NewInt(9), p.Denom())
	x.Quo(x, p.Num())
	if x.Cmp(big.NewInt(Win5MaxTenths)) > 0 {
		return Win5MaxTenths, nil
	}
	return max(Win5MinTenths, int(x.Int64())), nil
}

// 開催全体の返還は呼出側で先に処理。部分一致への払戻はない。
func (b Win5Book) Hit(line, winners Win5Line) (bool, error) {
	if _, err := b.Probability(line); err != nil {
		return false, err
	}
	if _, err := b.Probability(winners); err != nil {
		return false, err
	}
	return line == winners, nil
}
