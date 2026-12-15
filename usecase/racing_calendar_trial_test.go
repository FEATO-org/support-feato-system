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
	"slices"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// 既存の調子・エンジン・対戦重複の分母を利用する。金融処理や公開DTOには接続しない。
type calendarHorse struct {
	Division, Trainer, Primary, Starts, Graded, Challenges int
}

type calendarObservation struct {
	Weeks, Repeated, AboveFour, Upsets, S1, ChallengeFallbacks int
	GradedAptitude, GradedStarts, GradedNegative               int
	Quality                                                    RacingMetrics
	Horses                                                     map[int]*calendarHorse
	Joint                                                      map[string]int
	BySeries                                                   map[string]int
}

func replayAnnualCalendar(src io.Reader, seed int64, version string, weeks int) ([]calendarObservation, error) {
	if (version != "4" && version != "test-91-A" && version != "test-91-B") || weeks < 1 || weeks > 520 {
		return nil, fmt.Errorf("invalid experiment settings")
	}
	m, err := racing.GenerateMasterVersion(seed, racing.V9MasterVersion)
	if err != nil {
		return nil, err
	}
	// 第1ブロック（52週）と全期間を同じ発走列から集計する。
	rows := []calendarObservation{{Weeks: weeks}}
	if weeks > 52 {
		rows = append(rows, calendarObservation{Weeks: 52})
	}
	p := profileReplay{Horses: map[int]*profileHorse{}, Gaps: map[int]int{}, Streaks: map[int]int{}, exposed: map[int64]bool{}}
	for i := range rows {
		row := &rows[i]
		row.Quality = newRacingMetrics()
		row.Horses = map[int]*calendarHorse{}
		row.Joint = map[string]int{}
		row.BySeries = map[string]int{}
		for _, h := range m.Horses {
			row.Horses[h.ID] = &calendarHorse{Division: h.Division, Trainer: h.TrainerID, Primary: h.DistancePrimary}
		}
	}
	for _, h := range m.Horses {
		p.Horses[h.ID] = &profileHorse{Division: h.Division}
	}
	start := time.Date(2027, 1, 4, 0, 0, 0, 0, financeJST)
	rng := rand.New(rand.NewSource(seed))
	decoder := json.NewDecoder(src)
	decoder.DisallowUnknownFields()
	var history []racing.Schedule
	var recent []racingObservedWeek
	for w := range weeks {
		var sample struct {
			racing.Schedule
			CalendarSHA string
			SeriesIDs   []string
		}
		if err := decoder.Decode(&sample); err != nil {
			return nil, err
		}
		s := sample.Schedule
		if s.Version != version || !s.Week.Equal(start.AddDate(0, 0, w*7)) || s.Seed != rng.Int63() || len(s.Races) != 14 {
			return nil, fmt.Errorf("wrong schedule: week %d", w+1)
		}
		// 補正候補の名称と条件は生成時にマスターと照合済み。ここでは実際の対戦列を版4で再検証。
		checked := s
		if version == "4" {
			if sample.CalendarSHA != "" || sample.SeriesIDs != nil {
				return nil, fmt.Errorf("mixed baseline")
			}
		} else {
			if sample.CalendarSHA != "029d29ef3234e0a749841c97efa1983d6a01021e594c67cb27a0b48bef7abc6e" || len(sample.SeriesIDs) != 14 {
				return nil, fmt.Errorf("mixed calendar revision")
			}
			checked.Version = racing.SlotScheduleVersion
			checked.Races = slices.Clone(s.Races)
			for i, r := range s.Races {
				if (r.Grade == "") != (sample.SeriesIDs[i] == "") || r.Name == "" {
					return nil, fmt.Errorf("mismatched name/ID: slot %d", i+1)
				}
				if r.Grade != "" {
					names := racing.GradeNames(r.Grade)
					if len(names) == 0 {
						return nil, fmt.Errorf("unknown grade")
					}
					checked.Races[i].Name = names[0]
				}
			}
		}
		if err := racing.ValidateSchedule(m, checked, history); err != nil {
			return nil, err
		}
		var observed racingObservedWeek
		for i := range rows {
			row := &rows[i]
			if w >= row.Weeks {
				continue
			}
			q := &row.Quality
			q.AttemptedWeeks++
			q.observeEntryRules(m, checked, history)
			for _, g := range s.PlannedGrades {
				q.GradePlanned[g]++
			}
			observed = q.observeWeek(m, seed, s, recent)
			if q.EligibilityViolations+q.RestViolations+q.CancelledSlots > 0 {
				return nil, fmt.Errorf("invalid or cancelled race: week %d", w+1)
			}
		}
		recent = append(recent, observed)
		if len(recent) > 3 {
			recent = recent[1:]
		}
		history = append(history, checked)
		if len(history) > 8 {
			history = history[1:]
		}
		pairs := map[[2]int]bool{}
		var venues [7]int
		for slot, r := range s.Races {
			in, err := p.input(s, slot, m)
			if err != nil {
				return nil, err
			}
			result, err := racing.RunRace(in)
			if err != nil {
				return nil, err
			}
			key := [2]int{r.CourseID, r.Distance}
			class := racing.DistanceGroup(r.Distance)
			qtr := (int(r.Start.In(financeJST).Month())-1)/3 + 1
			joint := fmt.Sprintf("%d/%s/%d/%d/%d", qtr, r.Grade, r.Division, r.CourseID, class)
			venues[r.CourseID]++
			for i := range rows {
				row := &rows[i]
				if w >= row.Weeks {
					continue
				}
				row.Joint[joint]++
				if pairs[key] {
					row.Repeated++
				}
				if r.FilliesPlanned {
					row.Quality.FilliesPlanned++
				}
				if r.ChallengeFallback != "" {
					row.ChallengeFallbacks++
				}
				if r.Division == 1 && row.Horses[result.Finish[0].HorseID].Division == 2 {
					row.Upsets++
				}
				if version != "4" && r.Grade != "" {
					row.BySeries[sample.SeriesIDs[slot]]++
				}
				for _, e := range r.Entries {
					if e.Challenge {
						row.S1++
					}
				}
				for _, e := range in.Entries {
					h := row.Horses[e.Horse.ID]
					h.Starts++
					if r.Division == 1 && h.Division == 2 {
						h.Challenges++
					}
					if r.Grade != "" {
						h.Graded++
						row.GradedStarts++
						row.GradedAptitude += e.Horse.Distance[class]
						if e.Horse.Distance[class] < 0 {
							row.GradedNegative++
						}
					}
				}
			}
			pairs[key] = true
		}
		if slices.Max(venues[:]) > 4 {
			for i := range rows {
				if w < rows[i].Weeks {
					rows[i].AboveFour++
				}
			}
		}
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF || p.InvalidStarts != 0 {
		return nil, fmt.Errorf("extra data or invalid starts: %v / %d", err, p.InvalidStarts)
	}
	return rows, nil
}

var annualReplayInput = flag.String("calendar-input", "", "synthetic annual calendar .jsonl.gz")

func TestReplayAnnualCalendar(t *testing.T) {
	if *annualReplayInput == "" {
		t.Skip("explicit -calendar-input required")
	}
	f, err := os.Open(*annualReplayInput)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	hash := sha256.New()
	rows, err := replayAnnualCalendar(io.TeeReader(z, hash), *profileSeed, *profileVersion, *profileWeeks)
	if err != nil {
		t.Fatal(err)
	}
	dst, err := os.OpenFile(*profileResult, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	report := struct {
		Seed         int64
		Version, SHA string
		Rows         []calendarObservation
	}{*profileSeed, *profileVersion, fmt.Sprintf("%x", hash.Sum(nil)), rows}
	if err := json.NewEncoder(dst).Encode(report); err != nil {
		t.Fatal(err)
	}
}

func TestAnnualReplayControl(t *testing.T) {
	const seed = 7301
	m, err := racing.GenerateMasterVersion(seed, racing.V9MasterVersion)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2027, 1, 4, 0, 0, 0, 0, financeJST)
	s, err := racing.GenerateScheduleVersion(t.Context(), m, start, rand.New(rand.NewSource(seed)).Int63(), nil, racing.SlotScheduleVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := replayAnnualCalendar(bytes.NewReader(raw), seed, "4", 1)
	if err != nil || len(rows) != 1 || rows[0].Quality.FullWeeks != 1 || len(rows[0].Horses) != 40 || rows[0].GradedStarts == 0 {
		t.Fatalf("control: %v", err)
	}
	for _, v := range []string{"test-91-A", "test-91-B", "test-106-R01"} {
		if _, err := replayAnnualCalendar(bytes.NewReader(raw), seed, v, 1); err == nil {
			t.Fatal("mixed experiments")
		}
	}
	if _, err := replayAnnualCalendar(bytes.NewReader(raw), seed, "4", 2); err == nil {
		t.Fatal("truncated input")
	}
	if _, err := replayAnnualCalendar(bytes.NewReader(append(raw, raw...)), seed, "4", 1); err == nil {
		t.Fatal("extra input")
	}
}
