package racing

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/rand"
	"os"
	"reflect"
	"testing"
	"time"
)

type bodyReplay struct {
	Version, SourceSHA, MarketDigest string
	Seed                             int64
	Weeks                            int
	Distributions                    [2]bodyDistribution
	Studies                          map[string]*bodyStudy
}

// #106 の seasonDrawSeed と同一の配置。usecase を domain に import しない。
func bodySeasonSeed(seed int64, slot, id, purpose int) int64 {
	x := uint64(seed) ^ uint64(slot+1)*0x9e3779b97f4a7c15 ^ uint64(id)*0xbf58476d1ce4e5b9 ^ uint64(purpose)*0x94d049bb133111eb
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return int64(x ^ (x >> 31))
}

func studyInput(s Schedule, slot int, m Master, last map[int]actualWeight) (EngineInput, error) {
	race := s.Races[slot]
	race.Start = race.Start.In(jst)
	in := EngineInput{RaceID: fmt.Sprintf("%s/%02d", s.Week.In(jst).Format(time.DateOnly), slot+1), Race: race,
		EngineVersion: EngineVersion, ConfigVersion: EngineConfigVersion2, Seed: bodySeasonSeed(s.Seed, slot, 0, 1)}
	for _, c := range m.Courses {
		if c.ID == race.CourseID {
			in.Course = c
		}
	}
	for _, entry := range race.Entries {
		id := entry.HorseID
		var previous *time.Time
		if at := last[id].Start; !at.IsZero() {
			if race.Start.Sub(at) < 23*time.Hour || sameDate(at, race.Start) {
				return EngineInput{}, fmt.Errorf("bad rest")
			}
			previous = &at
		}
		h := m.Horses[id-1]
		tr := m.Trainers[h.TrainerID-1]
		if h.ID != id || tr.ID != h.TrainerID {
			return EngineInput{}, fmt.Errorf("unexpected V9 master layout")
		}
		cond, err := DrawSlotCondition(race.Start, previous, tr.Traits, bodySeasonSeed(s.Seed, slot, id, 0))
		if err != nil {
			return EngineInput{}, err
		}
		in.Entries = append(in.Entries, EngineEntry{Horse: h, Trainer: tr, Number: entry.Number, Condition: cond.Condition})
	}
	return in, ValidateEngineInput(in)
}

func bodyStudies(screen bool) map[string]*bodyStudy {
	studies := map[string]*bodyStudy{}
	add := func(name string, rule bodyRule, noCorrelation bool) {
		studies[name] = &bodyStudy{Rule: rule, NoCorrelation: noCorrelation, Bins: map[string]*bodyBin{}, Markets: map[StandardKind]bodyReturns{}, Accounts: map[string]bodyAccount{}}
	}
	for i, v := range []string{"W00", "W01", "W02", "W00", "W01", "W02"} {
		name := fmt.Sprintf("B%02d", i)
		add(name, bodyRule{v, i >= 3, 1}, false)
		if screen && i != 0 {
			for _, scale := range []float64{.5, 1.5} {
				add(fmt.Sprintf("%s-x%.1f", name, scale), bodyRule{v, i >= 3, scale}, false)
			}
		}
	}
	add("B05-N", bodyRule{"W02", true, 1}, true)
	add("H", bodyRule{"H", false, 1}, false)
	add("S", bodyRule{"S", false, 1}, false)
	return studies
}

type bodyStream struct {
	book   bodyBook
	last   map[int]actualWeight
	public map[int][]int
}

func (b *bodyStream) replay(in EngineInput, week, slot int, seed int64, market bodyMarket, control EngineResult, studies map[string]*bodyStudy, d bodyDistribution) error {
	common, err := weighCard(in, b.book, b.last, seed, "B", bodyRule{"W00", false, 1})
	if err != nil {
		return err
	}
	now := map[int]publicBody{}
	for id, v := range common.Rows {
		now[id] = v.public()
		d.add(v)
	}
	picks := bodyPicks(market.Ordered, now, b.public, in.Course.Straight)
	for name, study := range studies {
		if study.NoCorrelation != b.book.NoCorrelation {
			continue
		}
		// 不変の共通計測値にだけ相乗りし、設定はケースごとに値コピーで固定。
		card := common
		card.Rule = study.Rule
		out, err := card.run(in)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if name == "B00" && !reflect.DeepEqual(out, control) {
			return fmt.Errorf("control mismatch at %s", in.RaceID)
		}
		study.observe(in, card, week, out, control, market, b.last)
		if err := study.settle(slot, out, market, picks); err != nil {
			return err
		}
	}
	for id, v := range common.Rows {
		b.last[id] = actualWeight{in.Race.Start, v.KG, v.Profile.Base}
		b.public[id] = append(b.public[id], now[id].KG)
	}
	return nil
}

func replayBodies(src io.Reader, seed int64, weeks int, screen bool) (bodyReplay, error) {
	r := bodyReplay{Version: bodyVersion, Seed: seed, Weeks: weeks, MarketDigest: bodyMarketDigest, Studies: bodyStudies(screen)}
	if weeks < 1 || weeks > 520 {
		return r, fmt.Errorf("invalid study length")
	}
	m, err := GenerateMasterVersion(seed, V9MasterVersion)
	if err != nil {
		return r, err
	}
	var streams [2]bodyStream
	for i := range streams {
		book, err := prepareBodies(m, 1, i == 1, nil, nil)
		if err != nil {
			return r, err
		}
		streams[i] = bodyStream{book, map[int]actualWeight{}, map[int][]int{}}
		r.Distributions[i] = bodyDistributionFor(m, book)
	}
	rng := rand.New(rand.NewSource(seed))
	start := time.Date(2027, 1, 4, 0, 0, 0, 0, jst)
	hash := sha256.New()
	dec := json.NewDecoder(io.TeeReader(src, hash))
	var history []Schedule
	for week := range weeks {
		var s Schedule
		if err := dec.Decode(&s); err != nil {
			return r, err
		}
		if s.Version != SlotScheduleVersion || s.Seed != rng.Int63() || !s.Week.Equal(start.AddDate(0, 0, 7*week)) || len(s.Races) != 14 {
			return r, fmt.Errorf("expected R00 at week %d", week+1)
		}
		if err := ValidateSchedule(m, s, history); err != nil {
			return r, err
		}
		for slot := range s.Races {
			in, err := studyInput(s, slot, m, streams[0].last)
			if err != nil {
				return r, err
			}
			market, err := freezeBodyMarket(in)
			if err != nil {
				return r, err
			}
			control, err := RunRace(in)
			if err != nil {
				return r, err
			}
			for i := range streams {
				if err := streams[i].replay(in, week, slot, bodySeasonSeed(s.Seed, slot, 0, 125), market, control, r.Studies, r.Distributions[i]); err != nil {
					return r, err
				}
			}
		}
		history = append(history, s)
		if len(history) > 8 {
			history = history[1:]
		}
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return r, fmt.Errorf("extra or corrupt schedule data")
	}
	r.SourceSHA = fmt.Sprintf("%x", hash.Sum(nil))
	return r, nil
}

var (
	bodyInput   = flag.String("body-input", "", "R00 synthetic schedule (.jsonl.gz)")
	bodyOutput  = flag.String("body-output", "", "exclusive study JSON output")
	bodyProcess = flag.String("body-process", "", "exclusive process JSON output")
)

func saveBodyStudy(t *testing.T, path string, data any) {
	t.Helper()
	dst, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	err = json.NewEncoder(dst).Encode(data)
	closeErr := dst.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("study output: %v / %v", err, closeErr)
	}
}

// #106 の -profile-seed, -profile-weeks, TestGenerateWeeklyProfile を再利用する。
func TestPhysiqueReplay(t *testing.T) {
	if *bodyInput == "" {
		t.Skip("explicit -body-input required")
	}
	seed, weeks := *seed106, *weeks106
	screen := weeks == 52 && (seed == 7302 || seed == 7303)
	if !screen && !(weeks == 520 && (seed >= 25001 && seed <= 25015 || seed >= 31001 && seed <= 31008)) {
		t.Fatal("unsupported cohort")
	}
	f, err := os.Open(*bodyInput)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	r, err := replayBodies(z, seed, weeks, screen)
	if err != nil {
		t.Fatal(err)
	}
	saveBodyStudy(t, *bodyOutput, r)
}

func TestPhysiqueProcess(t *testing.T) {
	if *bodyProcess == "" {
		t.Skip("explicit -body-process required")
	}
	m, err := GenerateMasterVersion(7302, V9MasterVersion)
	if err != nil {
		t.Fatal(err)
	}
	b, err := prepareBodies(m, 1, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	intervals := []int{23, 24, 48, 72, 120, 168, 672, 0}
	result := map[string]*bodyMoments{}
	add := func(key string, v bodyMeasure) {
		if result[key] == nil {
			result[key] = &bodyMoments{}
		}
		result[key].add(v)
	}
	for model, p := range bodyModels {
		for _, hours := range intervals {
			key := fmt.Sprintf("%s/%d", model, hours)
			for _, h := range m.Horses {
				id, profile := h.ID, b.Horses[h.ID]
				for k := range 4 {
					// 同じ馬・反復では間隔や過程を変えても標準正規変量を揃える。
					rng := bodyRNG(125000+int64(k), id, 5)
					at := time.Date(2027, 1, 4, 12, 30, 0, 0, jst)
					var last actualWeight
					for i := range 521 {
						v, err := p.weigh(profile, last, at, rng.NormFloat64())
						if err != nil {
							t.Fatal(err)
						}
						if i == 0 {
							if hours == 0 {
								add(model+"/debut", v)
							}
						} else {
							add(key, v)
							if i <= 52 {
								add(key+"/first", v)
							}
							if i > 468 {
								add(key+"/last", v)
							}
						}
						last = actualWeight{at, v.KG, v.Profile.Base}
						step := hours
						if step == 0 {
							step = intervals[i%6]
						}
						at = at.Add(time.Duration(step) * time.Hour)
					}
				}
			}
		}
	}
	saveBodyStudy(t, *bodyProcess, result)
}
