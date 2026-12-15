package masterpreview

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

var ErrSnapshot = errors.New("master snapshot missing or inconsistent")

// Ref はスナップショットの改訂番号と内容digest。Master.Version（生成版）とは別。
type Ref struct {
	Revision uint64
	Digest   [32]byte
}

func (r Ref) valid() bool { return r.Revision != 0 && r.Digest != [32]byte{} }

type Snapshot struct {
	ref  Ref
	json string
}

func (s Snapshot) Ref() Ref { return s.ref }

// Legacy は保存済みの単一マスターを revision 1 として扱う。seed から再生成しない。
func Legacy(master racing.Master) (Snapshot, error) { return seal(1, master) }

func seal(revision uint64, master racing.Master) (Snapshot, error) {
	if revision == 0 {
		return Snapshot{}, ErrSnapshot
	}
	if err := racing.ValidateMaster(master); err != nil {
		return Snapshot{}, err
	}
	raw, err := json.Marshal(master)
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Ref{revision, sha256.Sum256(raw)}, string(raw)}, nil
}

// Master は毎回独立したコピーを返す。馬・厩舎・特性・コースの並び順も保存内容の一部。
func (s Snapshot) Master() (racing.Master, error) {
	var m racing.Master
	if !s.ref.valid() || sha256.Sum256([]byte(s.json)) != s.ref.Digest {
		return m, ErrSnapshot
	}
	if err := json.Unmarshal([]byte(s.json), &m); err != nil {
		return racing.Master{}, ErrSnapshot
	}
	if err := racing.ValidateMaster(m); err != nil {
		return racing.Master{}, ErrSnapshot
	}
	return m, nil
}

// PinnedWeek は番組確定と発売前表示に必要な組を表す。運用側への保存処理は持たない。
type PinnedWeek struct {
	master Ref
	json   string
}

func PinWeek(master Snapshot, schedule racing.Schedule, history []racing.Schedule) (PinnedWeek, error) {
	m, err := master.Master()
	if err != nil {
		return PinnedWeek{}, err
	}
	if err := racing.ValidateSchedule(m, schedule, history); err != nil {
		return PinnedWeek{}, err
	}
	raw, err := json.Marshal(schedule)
	if err != nil {
		return PinnedWeek{}, err
	}
	return PinnedWeek{master.ref, string(raw)}, nil
}

// Read は参照した版だけを読む。旧版の欠損時に現行版で埋める分岐はない。
func (p PinnedWeek) Read(find func(Ref) (Snapshot, bool)) (racing.Schedule, racing.Master, error) {
	var schedule racing.Schedule
	if !p.master.valid() || find == nil || json.Unmarshal([]byte(p.json), &schedule) != nil {
		return schedule, racing.Master{}, ErrSnapshot
	}
	s, ok := find(p.master)
	if !ok || s.ref != p.master {
		return schedule, racing.Master{}, ErrSnapshot
	}
	m, err := s.Master()
	return schedule, m, err
}

func nextWeek(week time.Time) time.Time {
	return racing.WeekStart(week).AddDate(0, 0, 7)
}

// HistoryFingerprint は編成入力の最大8週を同じ時点で照合するための値。
// 実発走と、Scheduleの通常JSONに含まれない元予定時刻の両方を保持する。
func HistoryFingerprint(history []racing.Schedule) ([32]byte, error) {
	if len(history) == 0 {
		return [32]byte{}, nil
	}
	if len(history) > 8 {
		return [32]byte{}, ErrSnapshot
	}
	h := sha256.New()
	e := json.NewEncoder(h)
	var latest time.Time
	for _, s := range history {
		if s.Week.IsZero() || !s.Week.Equal(racing.WeekStart(s.Week)) || !s.Week.After(latest) ||
			!racing.SupportsScheduleVersion(s.Version) {
			return [32]byte{}, ErrSnapshot
		}
		latest = s.Week
		s.Week = s.Week.UTC()
		s.Races = append([]racing.Race(nil), s.Races...)
		planned := make([]time.Time, len(s.Races))
		for i := range s.Races {
			r := &s.Races[i]
			planned[i] = r.ScheduledStart.UTC()
			r.Start = r.Start.UTC()
		}
		if err := e.Encode(struct {
			Schedule racing.Schedule
			Planned  []time.Time
		}{s, planned}); err != nil {
			return [32]byte{}, err
		}
	}
	return [32]byte(h.Sum(nil)), nil
}

type WeekPlan struct {
	expected Boundary
	week     time.Time
	pin      PinnedWeek
}

type WeekCommit struct {
	Week        time.Time
	Pin         PinnedWeek
	NextActive  Ref
	ConsumeEdit bool
}

// PlanWeek は試験上の次週編成を予約と履歴に結び付ける。候補はまだ有効にならない。
func PlanWeek(expected Boundary, chosen Snapshot, s racing.Schedule, history []racing.Schedule) (WeekPlan, error) {
	digest, err := HistoryFingerprint(history)
	if err != nil {
		return WeekPlan{}, err
	}
	if digest != expected.History || !expected.Current.valid() {
		return WeekPlan{}, ErrStale
	}
	if expected.LatestWeek.IsZero() {
		if len(history) != 0 || expected.Pending != (Ref{}) {
			return WeekPlan{}, ErrStale
		}
	} else if len(history) == 0 || !expected.LatestWeek.Equal(history[len(history)-1].Week) ||
		!s.Week.Equal(nextWeek(expected.LatestWeek)) {
		return WeekPlan{}, ErrStale
	}
	target := expected.Current
	if expected.Pending != (Ref{}) {
		target = expected.Pending
		if !target.valid() || target.Revision != expected.Current.Revision+1 || target.Digest == expected.Current.Digest {
			return WeekPlan{}, ErrStale
		}
	}
	if target != chosen.Ref() {
		return WeekPlan{}, ErrStale
	}
	pin, err := PinWeek(chosen, s, history)
	if err != nil {
		return WeekPlan{}, err
	}
	return WeekPlan{expected.normalized(), s.Week, pin}, nil
}

// ConfirmWeek は管理→マスターの順にロック後、その時点の編成入力と予約が同じ場合だけ
// 書き込み案を返す。番組・版・予約の消費・監査は一つの取引に置く。
func ConfirmWeek(plan WeekPlan, current Boundary) (WeekCommit, error) {
	if current.normalized() != plan.expected || plan.week.IsZero() || !plan.pin.master.valid() {
		return WeekCommit{}, ErrStale
	}
	return WeekCommit{plan.week, plan.pin, plan.pin.master, current.Pending != (Ref{})}, nil
}
