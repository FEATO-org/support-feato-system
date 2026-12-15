package usecase

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/rand"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

const previewMarket racing.StandardProfile = "r4x1-b-v1"

type profileBin struct{ Starts, Wins, Returned int }
type profileHorse struct {
	Division, Starts, Graded, Longest int
	Prizes                            [][3]int
	streak                            int
	previous                          time.Time
	delay                             time.Duration
}

type profileReplay struct {
	Version, SourceSHA, MarketDigest                              string
	MasterSeed                                                    int64
	Quality                                                       RacingMetrics
	Horses                                                        map[int]*profileHorse
	Hours                                                         map[int][3]int // 開催、DIV.1、重賞
	Bins                                                          map[string]map[int]*profileBin
	Gaps, Streaks                                                 map[int]int
	WeeksOverFour, RepeatCondition, InvalidStarts, NonStrictWeeks int
	ExposedSlots, DelayedShort, DelayedInvalid                    int
	exposed                                                       map[int64]bool
	Upsets                                                        []int
	Economy                                                       map[string]*profileEconomy
}

func (p *profileReplay) add(name string, id int, won bool, tenths int) {
	if p.Bins[name] == nil {
		p.Bins[name] = map[int]*profileBin{}
	}
	if p.Bins[name][id] == nil {
		p.Bins[name][id] = &profileBin{}
	}
	b := p.Bins[name][id]
	b.Starts++
	if won {
		b.Wins++
		b.Returned += tenths
	}
}

// 競走ごとに発売入力を一度だけ構成し、全戦略が同じ確定版と結果を参照する。
func (p *profileReplay) race(in racing.EngineInput, week int, final bool) error {
	legacy, err := racing.CalculateOdds(in)
	if err != nil {
		return err
	}
	odds := legacy
	if err := racing.FreezeCertifiedOdds(&odds, racing.StandardSales{Profile: previewMarket, ProfileDigest: p.MarketDigest}, previewMarket); err != nil {
		return err
	}
	result, err := racing.RunRace(in)
	if err != nil {
		return err
	}
	for name, e := range p.Economy {
		frozen := odds
		if name == "legacy" {
			frozen = legacy
		}
		if err := e.record(in, result, frozen, final, week); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	order := append([]racing.OddsEntry(nil), odds.Entries...)
	sort.Slice(order, func(i, j int) bool {
		if order[i].Tenths != order[j].Tenths {
			return order[i].Tenths < order[j].Tenths
		}
		return order[i].HorseID < order[j].HorseID
	})
	style := map[int]int{}
	for _, state := range result.Phases[0].Horses {
		style[state.HorseID] = state.Style
	}
	winner := result.Finish[0].HorseID
	if in.Race.Division == 1 && p.Horses[winner].Division == 2 {
		p.Upsets[week/52]++
	}
	for rank, o := range order {
		won := winner == o.HorseID
		p.add("popularity", rank+1, won, o.Tenths)
		p.add("style", style[o.HorseID], won, o.Tenths)
		for _, e := range in.Entries {
			if e.Horse.ID != o.HorseID {
				continue
			}
			p.add("condition", int(e.Condition), won, o.Tenths)
			p.add("aptitude", e.Horse.Distance[racing.DistanceGroup(in.Race.Distance)], won, o.Tenths)
			if in.Race.Division == 1 && e.Horse.Division == 2 {
				p.add("challenge", 1, won, o.Tenths)
			}
		}
	}
	for i, f := range result.Finish[:min(5, len(result.Finish))] {
		for j, v := range profilePrizes(in.Race, i+1) {
			p.Horses[f.HorseID].Prizes[week/52][j] += v
		}
	}
	return nil
}

func (p *profileReplay) input(s racing.Schedule, slot int, m racing.Master) (racing.EngineInput, error) {
	r := s.Races[slot]
	r.Start = r.Start.In(financeJST)
	in := racing.EngineInput{
		RaceID: FinanceRaceID(s.Week.In(financeJST).Format(financeDate), slot+1), Race: r,
		EngineVersion: racing.EngineVersion, ConfigVersion: racing.EngineConfigVersion2,
		Seed: seasonDrawSeed(s.Seed, slot, 0, 1),
	}
	delay := time.Duration(2+slot%4) * time.Second
	for _, c := range m.Courses {
		if c.ID == r.CourseID {
			in.Course = c
		}
	}
	for _, entry := range r.Entries {
		id := entry.HorseID
		h := p.Horses[id]
		if h == nil {
			return in, fmt.Errorf("unknown horse")
		}
		var horse racing.Horse
		var trainer racing.Trainer
		for _, v := range m.Horses {
			if v.ID == id {
				horse = v
				break
			}
		}
		for _, v := range m.Trainers {
			if v.ID == horse.TrainerID {
				trainer = v
				break
			}
		}
		var previous *time.Time
		if !h.previous.IsZero() {
			previous = &h.previous
			elapsed := r.Start.Sub(h.previous)
			// 独立した実測。定時リプレイでは予定時刻＝実発走時刻。
			if elapsed < 23*time.Hour || r.Start.Format(financeDate) == h.previous.Format(financeDate) {
				p.InvalidStarts++
			}
			p.Gaps[int(elapsed/time.Minute)]++
			// P5と同じ規模の2〜5秒の仮想遅延。実際の経済計算は定時のまま。
			if elapsed == 24*time.Hour {
				p.exposed[h.previous.Unix()] = true
			}
			jittered := elapsed + delay - h.delay
			if jittered < 23*time.Hour {
				p.DelayedInvalid++
			} else if jittered < 24*time.Hour {
				p.DelayedShort++
			}
			if r.Start.AddDate(0, 0, -1).Format(financeDate) != h.previous.Format(financeDate) {
				p.Streaks[h.streak]++
				h.streak = 0
			}
		}
		cond, err := racing.DrawSlotCondition(r.Start, previous, trainer.Traits, seasonDrawSeed(s.Seed, slot, id, 0))
		if err != nil {
			return in, err
		}
		in.Entries = append(in.Entries, racing.EngineEntry{Horse: horse, Trainer: trainer, Condition: cond.Condition, Number: entry.Number})
		h.Starts++
		h.streak++
		h.Longest = max(h.Longest, h.streak)
		h.previous, h.delay = r.Start, delay
		if r.Grade != "" {
			h.Graded++
		}
	}
	return in, nil
}

func replayProfiles(src io.Reader, seed int64, version string, weeks int) (profileReplay, error) {
	p := profileReplay{
		MasterSeed: seed, Version: version, MarketDigest: racing.StandardProfileDigest(previewMarket),
		Quality: newRacingMetrics(), Horses: map[int]*profileHorse{}, Hours: map[int][3]int{},
		Bins: map[string]map[int]*profileBin{}, Gaps: map[int]int{}, Streaks: map[int]int{},
		Economy: map[string]*profileEconomy{}, exposed: map[int64]bool{},
	}
	if p.MarketDigest != "23cde9d5f1440299507269873999fae31b8f4d2038f12520f58cb9c2fd00df13" {
		return p, fmt.Errorf("experiment pricing changed")
	}
	if weeks < 1 || weeks > 520 {
		return p, fmt.Errorf("invalid week count")
	}
	m, err := racing.GenerateMasterVersion(seed, racing.V9MasterVersion)
	if err != nil {
		return p, err
	}
	years := (weeks + 51) / 52
	p.Upsets = make([]int, years)
	for _, h := range m.Horses {
		p.Horses[h.ID] = &profileHorse{Division: h.Division, Prizes: make([][3]int, years)}
	}
	for _, name := range []string{"legacy", "base", "half", "limit"} {
		e, err := newProfileEconomy(seed, name)
		if err != nil {
			return p, err
		}
		p.Economy[name] = e
	}
	rng := rand.New(rand.NewSource(seed))
	start := time.Date(2027, 1, 4, 0, 0, 0, 0, financeJST)
	target, ok := map[string]int{"4": 0, "test-106-R01": 5, "test-106-R02": 6, "test-106-R03": 7}[version]
	if !ok {
		return p, fmt.Errorf("invalid version")
	}
	n := 14
	if target != 0 {
		n = 17
	}
	var recent []racingObservedWeek
	var prior []racing.Schedule
	hash := sha256.New()
	decoder := json.NewDecoder(io.TeeReader(src, hash))
	q := &p.Quality
	complete := 0
	for week := range weeks {
		var s racing.Schedule
		if err := decoder.Decode(&s); err != nil {
			return p, err
		}
		if s.Version != version || !s.Week.Equal(start.AddDate(0, 0, 7*week)) || s.Seed != rng.Int63() || len(s.Races) != n {
			return p, fmt.Errorf("misaligned week %d", week+1)
		}
		q.AttemptedWeeks++
		q.observeEntryRules(m, s, prior)
		for _, grade := range s.PlannedGrades {
			q.GradePlanned[grade]++
		}
		c := map[int]int{}
		pairs := map[[2]int]bool{}
		d1, before1, before2 := 0, q.D1Starts, q.D2Starts
		for slot, r := range s.Races {
			if r.Division != 1 && r.Division != 2 {
				return p, fmt.Errorf("invalid division")
			}
			if r.Cancelled {
				return p, fmt.Errorf("week %d slot %d: cancelled, requires separate economic replay", week+1, slot+1)
			}
			if r.FilliesPlanned {
				q.FilliesPlanned++
			}
			t := r.Start.In(financeJST)
			if t.Before(s.Week) || !t.Before(s.Week.AddDate(0, 0, 7)) || slot > 0 && !r.Start.After(s.Races[slot-1].Start) ||
				!(t.Hour() == 12 && t.Minute() == 30 || t.Hour() == 21 && t.Minute() == 0 ||
					n == 17 && t.Hour() == 18 && t.Minute() == 0 && (t.Weekday() >= time.Friday || t.Weekday() == time.Sunday)) ||
				t.Second() != 0 || t.Nanosecond() != 0 {
				return p, fmt.Errorf("invalid saved time %v", r.Start)
			}
			v := p.Hours[t.Hour()]
			v[0]++
			if r.Division == 1 {
				v[1]++
				d1++
			}
			if r.Grade != "" {
				v[2]++
			}
			p.Hours[t.Hour()] = v
			c[r.CourseID]++
			pair := [2]int{r.CourseID, r.Distance}
			if pairs[pair] {
				p.RepeatCondition++
			}
			pairs[pair] = true
			in, err := p.input(s, slot, m)
			if err != nil {
				return p, err
			}
			if err := p.race(in, week, slot == n-1); err != nil {
				return p, fmt.Errorf("%s: %w", in.RaceID, err)
			}
		}
		if target > 0 && d1 != target || target == 0 && (d1 < 4 || d1 > 6) {
			return p, fmt.Errorf("bad DIV.1 count %d", d1)
		}
		for _, count := range c {
			if count > 4 {
				p.WeeksOverFour++
				break
			}
		}
		observed := q.observeWeek(m, seed, s, recent)
		if (q.D1Starts-before1)*24 >= (q.D2Starts-before2)*16 {
			p.NonStrictWeeks++
		}
		if len(observed.races) == n {
			complete++
		}
		recent = append(recent, observed)
		if len(recent) > 3 {
			recent = recent[1:]
		}
		prior = []racing.Schedule{s}
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return p, fmt.Errorf("extra or corrupt data: %v", err)
	}
	// 既存P3のFullWeeksカウンターは14枠専用。他の既存指標は同じ分母で再利用。
	q.FullWeeks = complete
	p.ExposedSlots = len(p.exposed)
	if q.EligibilityViolations+q.RestViolations+p.InvalidStarts+p.DelayedInvalid != 0 {
		return p, fmt.Errorf("entry or interval violation")
	}
	for _, h := range p.Horses {
		if h.streak > 0 {
			p.Streaks[h.streak]++
		}
	}
	for _, e := range p.Economy {
		e.Ledger = e.model.ledgerEntries
		e.Agents = e.model.report().Agents
	}
	p.SourceSHA = fmt.Sprintf("%x", hash.Sum(nil))
	return p, nil
}

var (
	profileInput   = flag.String("profile-input", "", "synthetic schedule file (.jsonl.gz)")
	profileResult  = flag.String("profile-result", "", "exclusive JSON output file")
	profileSeed    = flag.Int64("profile-seed", 7301, "master seed")
	profileVersion = flag.String("profile-version", "4", "expected schedule version")
	profileWeeks   = flag.Int("profile-weeks", 52, "weeks")
)

func TestReplayWeeklyProfile(t *testing.T) {
	if *profileInput == "" {
		t.Skip("explicit -profile-input required")
	}
	f, err := os.Open(*profileInput)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	report, err := replayProfiles(z, *profileSeed, *profileVersion, *profileWeeks)
	if err != nil {
		t.Fatal(err)
	}
	dst, err := os.OpenFile(*profileResult, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	if err := json.NewEncoder(dst).Encode(report); err != nil {
		t.Fatal(err)
	}
}

func TestWeeklyProfileReplayControl(t *testing.T) {
	const seed = 7301
	m, err := racing.GenerateMasterVersion(seed, racing.V9MasterVersion)
	if err != nil {
		t.Fatal(err)
	}
	week := time.Date(2027, 1, 4, 0, 0, 0, 0, financeJST)
	s, err := racing.GenerateScheduleVersion(t.Context(), m, week, rand.New(rand.NewSource(seed)).Int63(), nil, racing.SlotScheduleVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	report, err := replayProfiles(bytes.NewReader(raw), seed, s.Version, 1)
	if err != nil {
		t.Fatal(err)
	}
	if report.Quality.Races != 14 || len(report.Economy["base"].Agents) != 100 ||
		len(report.Economy["base"].Visits) != 3 || report.Quality.FullWeeks != 1 {
		t.Fatal("wrong control size")
	}
	// 18時のない週で18時の参加率だけを変えても、全口座の最終状態が一致すること。
	for i, a := range report.Economy["base"].Agents {
		b := report.Economy["half"].Agents[i]
		a.LastPurchase, b.LastPurchase = a.LastPurchase.UTC(), b.LastPurchase.UTC()
		if a != b {
			t.Fatal("attendance experiment changed 14R")
		}
	}
	if _, err := replayProfiles(bytes.NewReader(raw), seed, "test-106-R02", 1); err == nil {
		t.Fatal("14R interpreted as 17R")
	}
	if _, err := replayProfiles(bytes.NewReader(raw), seed, s.Version, 2); err == nil {
		t.Fatal("truncated dataset accepted")
	}
	// 本番の金融・管理入口に17枠は追加しない。
	s.Races = append(s.Races, make([]racing.Race, 3)...)
	if _, err := RacingActivationForSchedule(week, s); err == nil {
		t.Fatal("preview activation leaked")
	}
	if _, _, err := splitFinanceRaceID("2027-01-04/17"); err == nil {
		t.Fatal("preview finance ID leaked")
	}
}
