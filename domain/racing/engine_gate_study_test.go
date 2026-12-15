package racing

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/rand"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

type gateObservation struct {
	id, number, primary, actual, rank, groupRank, earlyRank int
	condition                                               Condition
	challenger, dropped, faded                              bool
	stamina                                                 [5]float64
	gap                                                     float64
}

func gateObservations(in EngineInput, out EngineResult) (hs [8]gateObservation) {
	for _, e := range in.Entries {
		h := &hs[e.Number-1]
		h.id, h.number, h.condition = e.Horse.ID, e.Number, e.Condition
		h.challenger = in.Race.Division == 1 && e.Horse.Division == 2
		for i, state := range out.Phases[1].Horses {
			if state.HorseID != h.id {
				continue
			}
			h.primary, h.actual = out.Phases[0].Horses[i].Style, state.Style
			h.earlyRank, h.groupRank = 1, 1
			for _, other := range out.Phases[1].Horses {
				if other.Position > state.Position {
					h.earlyRank++
					if other.Style == h.actual {
						h.groupRank++
					}
				}
			}
			for p, phase := range out.Phases {
				h.stamina[p] = phase.Horses[i].Stamina
			}
			break
		}
		gap := 0.0
		for _, fin := range out.Finish {
			gap += fin.Gap
			if fin.HorseID == h.id {
				h.rank, h.gap = fin.Rank, gap
				break
			}
		}
		for _, event := range out.Events {
			if event.HorseID == h.id {
				h.dropped = h.dropped || event.Phase == "early" && event.Type == "drop"
				h.faded = h.faded || event.Phase == "straight" && event.Type == "fade"
			}
		}
	}
	return hs
}

type gateCounts struct {
	Starts, Wins, EarlyLead, GroupLead, Drop, Switch, Fade int
	EarlyRank, GroupRank, FinishRank                       int
	Zero                                                   [4]int // 序盤・中盤・直線・ゴール前
	EarlyCost, FinishGap                                   float64
}

func (c *gateCounts) add(h gateObservation) {
	c.Starts++
	if h.rank == 1 {
		c.Wins++
	}
	if h.earlyRank == 1 {
		c.EarlyLead++
	}
	if h.groupRank == 1 {
		c.GroupLead++
	}
	if h.dropped {
		c.Drop++
	}
	if h.actual != h.primary {
		c.Switch++
	}
	if h.faded {
		c.Fade++
	}
	for i, s := range h.stamina[1:] {
		if s == 0 {
			c.Zero[i]++
		}
	}
	c.EarlyRank += h.earlyRank
	c.GroupRank += h.groupRank
	c.FinishRank += h.rank
	c.EarlyCost += h.stamina[0] - h.stamina[1]
	c.FinishGap += h.gap
}

type gateBand struct{ Field, Number, Style, Condition int }

func (g gateBand) MarshalText() ([]byte, error) {
	return []byte(fmt.Sprintf("%d/%d/%d/%d", g.Field, g.Number, g.Style, g.Condition)), nil
}

type gateSeason struct {
	All                                      gateCounts
	Primary, Actual                          [4]gateCounts
	Field, Number                            [9]gateCounts
	Distance                                 [4]gateCounts
	Course                                   [7]gateCounts
	Division                                 [3]gateCounts
	Transitions                              [4][4]int
	profiles                                 gatePublicProfiles
	GatePrimary, GateActual                  map[gateBand]*gateCounts
	ChallengeStarts, ChallengeWins           [10]int
	DivisionOne                              [10]int
	Races, WinnerChanged, FinishOrderChanged int
	FirstMargin                              float64
	Markets                                  [2]gateMarketTally
	history                                  map[int]int
}

func (p *gateSeason) observe(in EngineInput, out, base EngineResult, year int, hs []gateObservation) {
	p.Races++
	p.FirstMargin += out.Finish[1].Gap
	if in.Race.Division == 1 {
		p.DivisionOne[year]++
	}
	if out.Finish[0].HorseID != base.Finish[0].HorseID {
		p.WinnerChanged++
	}
	for i, f := range out.Finish {
		if f.HorseID != base.Finish[i].HorseID {
			p.FinishOrderChanged++
			break
		}
	}
	n := len(hs)
	for _, h := range hs {
		p.All.add(h)
		p.Primary[h.primary].add(h)
		p.Actual[h.actual].add(h)
		p.Field[n].add(h)
		p.Number[h.number].add(h)
		p.Distance[DistanceGroup(in.Race.Distance)].add(h)
		p.Course[in.Course.ID].add(h)
		p.Division[in.Race.Division].add(h)
		p.Transitions[h.primary][h.actual]++
		primary := gateBand{n, h.number, h.primary, int(h.condition)}
		actual := gateBand{n, h.number, h.actual, int(h.condition)}
		if p.GatePrimary[primary] == nil {
			p.GatePrimary[primary] = &gateCounts{}
		}
		if p.GateActual[actual] == nil {
			p.GateActual[actual] = &gateCounts{}
		}
		p.GatePrimary[primary].add(h)
		p.GateActual[actual].add(h)
		if h.challenger {
			p.ChallengeStarts[year]++
			if h.rank == 1 {
				p.ChallengeWins[year]++
			}
		}
	}
}

type gateStudyReport struct {
	MasterSeed                             int64
	Races, Weeks                           int
	MasterVersion, ScheduleVersion         string
	ConditionVersion, Engine, EngineConfig string
	InputSHA, OddsSHA, StandardDigest      string
	VerifiedTrialWinPrices                 bool
	MatchedStartAndIndependentEvents       int
	Candidates                             map[string]*gateSeason
}

// usecase/racing_v9_simulation.go の seasonDrawSeed と同じ実験用seed規約。
// 0=調子、1=エンジン。2はこの実験の無作為購入。発走判定に渡さない。
func gateSeasonSeed(seed int64, slot, horse, purpose int) int64 {
	x := uint64(seed) ^ uint64(slot+1)*0x9e3779b97f4a7c15 ^ uint64(horse)*0xbf58476d1ce4e5b9 ^ uint64(purpose)*0x94d049bb133111eb
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return int64(x ^ (x >> 31))
}

func runGateStudy(ctx context.Context, src io.Reader, seed int64, limit int, candidates []gateCandidate) (gateStudyReport, error) {
	p := gateStudyReport{
		MasterSeed: seed, MasterVersion: V9MasterVersion, ScheduleVersion: SlotScheduleVersion,
		ConditionVersion: ConditionVersion, Engine: EngineVersion, EngineConfig: EngineConfigVersion2,
		StandardDigest: StandardProfileDigest(gateTrialProfile), Candidates: map[string]*gateSeason{},
	}
	if limit < 1 || limit > 520*14 || p.StandardDigest != gateTrialDigest {
		return p, fmt.Errorf("invalid study size or changed pricing profile")
	}
	for _, c := range candidates {
		p.Candidates[c.name] = &gateSeason{
			GatePrimary: map[gateBand]*gateCounts{}, GateActual: map[gateBand]*gateCounts{},
			history: map[int]int{}, profiles: gatePublicProfiles{},
		}
	}
	betRNG := rand.New(rand.NewSource(gateSeasonSeed(seed, 0, 0, 2)))
	inputHash, oddsHash := sha256.New(), sha256.New()
	encInput, encOdds := json.NewEncoder(inputHash), json.NewEncoder(oddsHash)
	baseHistory := map[int]int{}
	baseProfiles := gatePublicProfiles{}
	err := visitR00Inputs(ctx, src, seed, limit, func(in EngineInput, week int) error {
		p.Weeks = week + 1
		if err := encInput.Encode(in); err != nil {
			return err
		}
		// 一競走につき発売入力を一度だけ凍結し、同じ版の全候補に配る。
		markets, err := gateQuotes(in, !p.VerifiedTrialWinPrices)
		if err != nil {
			return fmt.Errorf("%s: %w", in.RaceID, err)
		}
		p.VerifiedTrialWinPrices = true
		if err := encOdds.Encode(markets); err != nil {
			return err
		}
		base, err := RunRace(in)
		if err != nil {
			return err
		}
		independent := gateUnchangedRandomEvents(base)
		baseObservations := gateObservations(in, base)
		random := in.Entries[betRNG.Intn(len(in.Entries))].Horse.ID
		for _, c := range candidates {
			out := base
			if c.gate != nil {
				out, err = runRace(in, c.gate)
				if err != nil {
					return err
				}
			}
			if !slices.Equal(base.Phases[0].Horses, out.Phases[0].Horses) ||
				!slices.Equal(independent, gateUnchangedRandomEvents(out)) {
				return fmt.Errorf("%s %s changed start or independent early decisions", in.RaceID, c.name)
			}
			p.MatchedStartAndIndependentEvents++
			season := p.Candidates[c.name]
			hs := baseObservations
			if c.gate != nil {
				hs = gateObservations(in, out)
			}
			season.observe(in, out, base, week/52, hs[:len(in.Entries)])
			for i, market := range markets {
				w := &season.Markets[i]
				if err := w.record(market, hs[:len(in.Entries)], random, out.Finish[0].HorseID, season.history, baseHistory, season.profiles, baseProfiles, limit); err != nil {
					return fmt.Errorf("%s %s %s: %w", in.RaceID, c.name, market.Name, err)
				}
			}
			// 現競走の実況は購入・精算後に過去戦績へ追加する。
			recordGatePublicHistory(out.Public(), season.history)
			season.profiles.observe(hs[:len(in.Entries)])
		}
		recordGatePublicHistory(base.Public(), baseHistory)
		baseProfiles.observe(baseObservations[:len(in.Entries)])
		p.Races++
		return nil
	})
	if err != nil {
		return p, err
	}
	p.InputSHA, p.OddsSHA = fmt.Sprintf("%x", inputHash.Sum(nil)), fmt.Sprintf("%x", oddsHash.Sum(nil))
	return p, nil
}

// #108 と #76 は同じ標準14枠・発走間隔・調子・凍結入力を使う。
// 候補を接続する前に毎週の版・seed・出走規則を検証する。
func visitR00Inputs(ctx context.Context, src io.Reader, seed int64, limit int, visit func(EngineInput, int) error) error {
	if limit < 1 || limit > 520*14 {
		return fmt.Errorf("invalid R00 replay length")
	}
	m, err := GenerateMasterVersion(seed, V9MasterVersion)
	if err != nil {
		return err
	}
	horses, trainers, courses := map[int]Horse{}, map[int]Trainer{}, map[int]Course{}
	for _, h := range m.Horses {
		horses[h.ID] = h
	}
	for _, v := range m.Trainers {
		trainers[v.ID] = v
	}
	for _, v := range m.Courses {
		courses[v.ID] = v
	}
	rng := rand.New(rand.NewSource(seed))
	var decoder *json.Decoder
	if src != nil {
		decoder = json.NewDecoder(src)
	}
	start := time.Date(2027, 1, 4, 0, 0, 0, 0, jst)
	previous := make(map[int]time.Time, len(m.Horses))
	var history []Schedule
	var previousRace time.Time
	races := 0
	for week := 0; races < limit; week++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		date, inputSeed := start.AddDate(0, 0, 7*week), rng.Int63()
		var s Schedule
		if decoder != nil {
			err = decoder.Decode(&s)
		} else {
			s, err = GenerateScheduleVersion(ctx, m, date, inputSeed, history, SlotScheduleVersion, nil)
		}
		if err != nil {
			return fmt.Errorf("week %d: %w", week+1, err)
		}
		if s.Version != SlotScheduleVersion || !s.Week.Equal(date) || s.Seed != inputSeed {
			return fmt.Errorf("unexpected cached week, version or seed at week %d", week+1)
		}
		if err := ValidateSchedule(m, s, history); err != nil {
			return fmt.Errorf("invalid standard schedule, week %d: %w", week+1, err)
		}
		for slot, r := range s.Races {
			if races == limit {
				break
			}
			r.Start = r.Start.In(jst)
			// 前走の結果確定は発走2分後、次の発売はその1分後と置く。
			// 当該競走の購入（発走6分前）までに過去結果を公開できないケースは対象外。
			if r.Cancelled || !previousRace.Add(3*time.Minute).Before(r.Start.Add(-6*time.Minute)) {
				return fmt.Errorf("cancelled race or unavailable previous public result")
			}
			previousRace = r.Start
			in := EngineInput{RaceID: fmt.Sprintf("%s/%02d", date.Format("2006-01-02"), slot+1), Race: r,
				Course: courses[r.CourseID], EngineVersion: EngineVersion, ConfigVersion: EngineConfigVersion2,
				Seed: gateSeasonSeed(inputSeed, slot, 0, 1)}
			for _, entry := range r.Entries {
				h := horses[entry.HorseID]
				trainer := trainers[h.TrainerID]
				var prior *time.Time
				if last, ok := previous[h.ID]; ok {
					prior = &last
				}
				cond, err := DrawSlotCondition(r.Start, prior, trainer.Traits, gateSeasonSeed(inputSeed, slot, h.ID, 0))
				if err != nil {
					return fmt.Errorf("%s horse %d: %w", in.RaceID, h.ID, err)
				}
				in.Entries = append(in.Entries, EngineEntry{Horse: h, Trainer: trainer, Number: entry.Number, Condition: cond.Condition})
				previous[h.ID] = r.Start
			}
			if err := visit(in, week); err != nil {
				return err
			}
			races++
		}
		history = append(history, s)
		if len(history) > 8 {
			history = history[1:]
		}
	}
	if decoder != nil && limit == 520*14 {
		if err := decoder.Decode(&Schedule{}); err != io.EOF {
			return fmt.Errorf("extra or corrupt data in full schedule cache: %v", err)
		}
	}
	return nil
}

func recordGatePublicHistory(out PublicEngineResult, history map[int]int) {
	for _, event := range out.Events {
		if event.Type == "runaway" || event.Type == "drop" {
			history[event.HorseID]++
		}
	}
}

var (
	gateReportPath   = flag.String("gate-report", "", "exclusive JSON output for the offline gate study")
	gateSchedulePath = flag.String("gate-schedule", "", "optional existing R00 gzip JSONL schedule; otherwise use real standard generator")
	gateMasterSeed   = flag.Int64("gate-seed", 25001, "V9 master seed")
	gateRaceLimit    = flag.Int("gate-races", 14, "uninterrupted scheduled races per master (1–7280)")
	gateCandidateIDs = flag.String("gate-candidates", "", "comma-separated comparison labels; defaults to all")
	gateSwapPairs    = flag.Int("gate-swap-pairs", 0, "positive enables common-seed inside/outside experiment")
)

func selectGateCandidates(list string) ([]gateCandidate, error) {
	all := gateCandidates()
	if list == "" {
		return all, nil
	}
	requested := strings.Split(list, ",")
	var result []gateCandidate
	for _, candidate := range all {
		if slices.Contains(requested, candidate.name) {
			result = append(result, candidate)
		}
	}
	if len(result) != len(requested) || !slices.Contains(requested, "G0") {
		return nil, fmt.Errorf("invalid comparison labels or no G0 control")
	}
	return result, nil
}

func writeGateReport(t *testing.T, report any) {
	t.Helper()
	f, err := os.OpenFile(*gateReportPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(f).Encode(report); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestGateStudy(t *testing.T) {
	if *gateReportPath == "" || *gateSwapPairs > 0 {
		t.Skip("explicit -gate-report for scheduled replay required")
	}
	candidates, err := selectGateCandidates(*gateCandidateIDs)
	if err != nil {
		t.Fatal(err)
	}
	var source io.Reader
	if *gateSchedulePath != "" {
		f, err := os.Open(*gateSchedulePath)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		z, err := gzip.NewReader(f)
		if err != nil {
			t.Fatal(err)
		}
		defer z.Close()
		source = z
	}
	report, err := runGateStudy(t.Context(), source, *gateMasterSeed, *gateRaceLimit, candidates)
	if err != nil {
		t.Fatal(err)
	}
	writeGateReport(t, report)
}

func TestGateStudyReplayControl(t *testing.T) {
	const seed = 25001
	candidates, err := selectGateCandidates("G0,G3")
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := runGateStudy(t.Context(), nil, seed, 14, candidates)
	if err != nil {
		t.Fatal(err)
	}
	master, err := GenerateMasterVersion(seed, V9MasterVersion)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2027, 1, 4, 0, 0, 0, 0, jst)
	schedule, err := GenerateScheduleVersion(t.Context(), master, start, rand.New(rand.NewSource(seed)).Int63(), nil, SlotScheduleVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	cached, err := json.Marshal(schedule)
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := runGateStudy(t.Context(), bytes.NewReader(cached), seed, 14, candidates)
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(fresh)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(replayed)
	if err != nil || !bytes.Equal(want, got) || fresh.MatchedStartAndIndependentEvents != 28 {
		t.Fatalf("standard generator/cache replay differs: %v", err)
	}
	if _, err := runGateStudy(t.Context(), bytes.NewReader(cached), seed+1, 14, candidates); err == nil {
		t.Fatal("accepted schedule for a different master seed")
	}
}
