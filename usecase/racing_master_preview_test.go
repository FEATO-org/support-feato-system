package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"math/rand"
	"os"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/internal/racingstudy/masterpreview"
)

type masterStudyBin struct {
	Starts, Wins, Returned int // 1枚10 F$で全買い目を買う反実仮想。払戻はF$。
}

type masterStudyReport struct {
	Scenario, MasterVersion, ScheduleVersion, Profile, ProfileDigest, OutputDigest string
	Seed                                                                           int64
	Weeks, Races, StandardFields, Windows, AllRan, D1Starts, D2Starts, LargeRelax  int
	MinStarts                                                                      [2]int
	ChallengeStarts, ChallengeWins                                                 int
	ChallengeByYear                                                                []int
	Style, Distance                                                                [4]masterStudyBin
	Condition                                                                      [5]masterStudyBin
	Market                                                                         map[racing.StandardKind]masterStudyBin
	Unavailable                                                                    map[racing.StandardKind]int
	WinCapHits, WinPriceChanges                                                    int
	Favorite                                                                       masterStudyBin
	Brier, LogLoss                                                                 float64 // 競走数で割る前の和
	Economy                                                                        map[string]masterStudyEconomy
	Warnings                                                                       []string
}

type masterStudyEconomy struct {
	Agents, Desired                                              int
	Stake, Payout, Debt, Loan, Repayment, NetWorth, Insufficient int64
}

func studyPtr[T any](v T) *T { return &v }

func studyMaster(seed int64, scenario string) (masterpreview.Candidate, error) {
	spec := masterpreview.InitialSpec{
		SchemaVersion: masterpreview.InputVersion, GeneratorVersion: racing.V9MasterVersion, Mode: masterpreview.Generate, Seed: seed,
	}
	base, err := masterpreview.BuildInitial(spec)
	if err != nil || scenario == "generated" {
		return base, err
	}
	m, err := base.Snapshot().Master()
	if err != nil {
		return masterpreview.Candidate{}, err
	}
	switch scenario {
	case "rename":
		return masterpreview.BuildEdit(base.Snapshot(), masterpreview.Patch{
			Horses:   []masterpreview.HorsePatch{{ID: 1, Name: studyPtr("テストホース")}},
			Trainers: []masterpreview.TrainerPatch{{ID: 1, Name: studyPtr("検証調教師")}},
		})
	case "partial":
		// 固定ID各1頭、総能力を保った速度/持久の付け替え。適用馬を結果から選ばない。
		spec.Mode = masterpreview.Partial
		for _, id := range []int{1, 17} {
			a := m.Horses[id-1].Abilities
			transfer := min(12, 100-a[0], a[1]-1)
			a[0], a[1] = a[0]+transfer, a[1]-transfer
			spec.Patch.Horses = append(spec.Patch.Horses, masterpreview.HorsePatch{ID: id, Abilities: &a, Wet: studyPtr(0)})
		}
	case "extreme":
		// 構造上は合法でもV9のD1/D2重複域を失う、採用しない対照。
		spec.Mode = masterpreview.Full
		for _, h := range m.Horses {
			ability := 90
			if h.Division == 2 {
				ability = 36
			}
			spec.Patch.Horses = append(spec.Patch.Horses, masterpreview.HorsePatch{
				ID: h.ID, Name: studyPtr(h.Name), Sex: studyPtr(h.Sex), Division: studyPtr(h.Division), TrainerID: studyPtr(h.TrainerID),
				Abilities: studyPtr([5]int{ability, ability, ability, ability, ability}), Wet: studyPtr(h.Wet),
				Distance: studyPtr(masterpreview.Aptitude{Values: h.Distance, Primary: h.DistancePrimary}),
				Style:    studyPtr(masterpreview.Aptitude{Values: h.Style, Primary: h.StylePrimary}),
				Turn:     studyPtr([2]int{h.Left, h.Right}), Surface: studyPtr([2]int{h.Turf, h.Dirt}),
			})
		}
		for _, v := range m.Trainers {
			spec.Patch.Trainers = append(spec.Patch.Trainers, masterpreview.TrainerPatch{
				ID: v.ID, Name: studyPtr(v.Name), Type: studyPtr(v.Type), Traits: studyPtr(v.Traits),
			})
		}
	default:
		return masterpreview.Candidate{}, fmt.Errorf("unknown master experiment")
	}
	return masterpreview.BuildInitial(spec)
}

func runMasterStudy(ctx context.Context, scenario string, seed int64, weeks int) (masterStudyReport, error) {
	var out masterStudyReport
	if weeks < 1 || weeks > 520 {
		return out, fmt.Errorf("expected 1–520 weeks")
	}
	candidate, err := studyMaster(seed, scenario)
	if err != nil {
		return out, err
	}
	master, err := candidate.Snapshot().Master()
	if err != nil {
		return out, err
	}
	const market racing.StandardProfile = "r4x1-b-v1"
	digest := racing.StandardProfileDigest(market)
	if digest != "23cde9d5f1440299507269873999fae31b8f4d2038f12520f58cb9c2fd00df13" {
		return out, fmt.Errorf("pricing control no longer matches")
	}
	sales := racing.StandardSales{Profile: market, ProfileDigest: digest, MultiWin: true, Place: true, Quinella: true, Exacta: true}
	out = masterStudyReport{
		Scenario: scenario, Seed: seed, Weeks: weeks, MasterVersion: master.Version, ScheduleVersion: racing.SlotScheduleVersion,
		Profile: string(market), ProfileDigest: digest, Warnings: candidate.Warnings(),
		Market: make(map[racing.StandardKind]masterStudyBin), Unavailable: make(map[racing.StandardKind]int),
		ChallengeByYear: make([]int, (weeks+51)/52), Economy: make(map[string]masterStudyEconomy),
	}
	economy, err := newProfileEconomy(seed, "base")
	if err != nil {
		return out, err
	}
	q := newRacingMetrics()
	var history []racing.Schedule
	var observed []racingObservedWeek
	started := make(map[int]time.Time)
	totals := make(map[int]int)
	horses, trainers, courses := make(map[int]racing.Horse), make(map[int]racing.Trainer), make(map[int]racing.Course)
	for _, h := range master.Horses {
		horses[h.ID] = h
	}
	for _, tr := range master.Trainers {
		trainers[tr.ID] = tr
	}
	for _, c := range master.Courses {
		courses[c.ID] = c
	}
	hash := sha256.New()
	trace := json.NewEncoder(hash)
	random := rand.New(rand.NewSource(seed))
	start := time.Date(2027, 1, 4, 0, 0, 0, 0, financeJST)
	for i := range weeks {
		week := start.AddDate(0, 0, i*7)
		s, err := racing.GenerateScheduleVersion(ctx, master, week, random.Int63(), history, racing.SlotScheduleVersion, nil)
		if err != nil {
			return out, err
		}
		if err := racing.ValidateSchedule(master, s, history); err != nil {
			return out, err
		}
		if err := trace.Encode(s); err != nil {
			return out, err
		}
		q.observeEntryRules(master, s, history)
		observed = append(observed, q.observeWeek(master, seed, s, observed))
		if len(observed) > 3 {
			observed = observed[1:]
		}
		history = append(history, s)
		if len(history) > 8 {
			history = history[1:]
		}
		for slot, race := range s.Races {
			if race.Cancelled {
				return out, fmt.Errorf("%s slot %d: incomplete schedule (cannot compare this run)", week.Format(financeDate), slot+1)
			}
			in := racing.EngineInput{
				RaceID: FinanceRaceID(week.Format(financeDate), slot+1), Race: race, Course: courses[race.CourseID],
				EngineVersion: racing.EngineVersion, ConfigVersion: racing.EngineConfigVersion2, Seed: seasonDrawSeed(s.Seed, slot, 0, 1),
			}
			ids := make([]int, 0, len(race.Entries))
			for _, e := range race.Entries {
				h := horses[e.HorseID]
				t := trainers[h.TrainerID]
				var prior *time.Time
				if v, ok := started[h.ID]; ok {
					prior = &v
				}
				cond, err := racing.DrawSlotCondition(race.Start, prior, t.Traits, seasonDrawSeed(s.Seed, slot, h.ID, 0))
				if err != nil {
					return out, err
				}
				in.Entries = append(in.Entries, racing.EngineEntry{Horse: h, Trainer: t, Number: e.Number, Condition: cond.Condition})
				ids = append(ids, h.ID)
				started[h.ID] = race.Start
				totals[h.ID]++
				if h.Division == 2 && race.Division == 1 {
					out.ChallengeStarts++
				}
			}

			price, err := racing.CalculateOdds(in)
			if err != nil {
				return out, err
			}
			result, err := racing.RunRace(in)
			if err != nil {
				return out, err
			}
			if err := racing.FreezeCertifiedOdds(&price, sales, market); err != nil {
				return out, err
			}
			if err := price.ValidateStandardOdds(ids); err != nil {
				return out, err
			}
			if err := trace.Encode(struct {
				Result racing.EngineResult
				Prices *racing.PublicStandardOdds
			}{result, price.StandardPublic()}); err != nil {
				return out, err
			}
			if err := economy.record(in, result, price, slot == len(s.Races)-1, i); err != nil {
				return out, err
			}
			finish := make([]int, len(result.Finish))
			for j, e := range result.Finish {
				finish[j] = e.HorseID
			}
			if horses[finish[0]].Division == 2 && race.Division == 1 {
				out.ChallengeWins++
				out.ChallengeByYear[i/52]++
			}
			out.recordMasterOdds(in, price, result, finish)
		}
	}
	if q.EligibilityViolations != 0 || q.RestViolations != 0 {
		return out, fmt.Errorf("unexpected entry or rest violation")
	}
	out.Races, out.StandardFields, out.Windows, out.AllRan = q.Races, q.StandardFields, q.FourWeekRuns, q.AllHorsesRan
	out.D1Starts, out.D2Starts = q.D1Starts, q.D2Starts
	out.LargeRelax = q.DistanceThresholds[-2] + q.DistanceThresholds[-5]
	out.MinStarts = [2]int{14 * weeks, 14 * weeks}
	for _, h := range master.Horses {
		out.MinStarts[h.Division-1] = min(out.MinStarts[h.Division-1], totals[h.ID])
	}
	for _, a := range economy.model.report().Agents {
		sum := out.Economy[a.Strategy]
		sum.Agents++
		if a.Role.Desired {
			sum.Desired++
		}
		sum.Stake, sum.Payout = sum.Stake+a.Stake, sum.Payout+a.Payout
		sum.Debt, sum.Loan, sum.Repayment = sum.Debt+a.Balance.Debt, sum.Loan+a.Loan, sum.Repayment+a.Repayment
		sum.NetWorth, sum.Insufficient = sum.NetWorth+a.Balance.NetWorth(), sum.Insufficient+a.Insufficient
		out.Economy[a.Strategy] = sum
	}
	out.OutputDigest = hex.EncodeToString(hash.Sum(nil))
	return out, nil
}

func (b *masterStudyBin) add(won bool, tenths int) {
	b.Starts++
	if won {
		b.Wins++
		b.Returned += tenths
	}
}

func (o *masterStudyReport) recordMasterOdds(in racing.EngineInput, price racing.OddsSnapshot, result racing.EngineResult, finish []int) {
	order := slices.Clone(price.Entries)
	// 較正は単勝の既存確率が対象。安全証明の着順分布は予測として評価しない。
	sort.Slice(order, func(i, j int) bool {
		a, b := order[i], order[j]
		return a.Tenths < b.Tenths || a.Tenths == b.Tenths && a.HorseID < b.HorseID
	})
	o.Favorite.add(order[0].HorseID == finish[0], order[0].Tenths)
	prices := make(map[int]int)
	for _, e := range order {
		prices[e.HorseID] = e.Tenths
		y := 0.0
		if e.HorseID == finish[0] {
			y = 1
			o.LogLoss -= math.Log(e.Probability)
		}
		o.Brier += (e.Probability - y) * (e.Probability - y)
		if e.Tenths == 1000 {
			o.WinCapHits++
		}
	}
	for _, original := range price.Standard.OriginalWin {
		if prices[original.HorseID] != original.Tenths {
			o.WinPriceChanges++
		}
	}
	for _, h := range result.Phases[0].Horses {
		o.Style[h.Style].add(h.HorseID == finish[0], prices[h.HorseID])
	}
	for _, e := range in.Entries {
		win, price := e.Horse.ID == finish[0], prices[e.Horse.ID]
		o.Condition[int(e.Condition)-1].add(win, price)
		o.Distance[racing.DistanceGroup(in.Race.Distance)].add(win, price)
	}
	rules := make(map[racing.StandardKind]racing.StandardRule)
	for _, r := range price.Standard.Rules {
		rules[r.Kind] = r
	}
	for _, p := range price.Standard.Prices {
		bin := o.Market[p.Kind]
		bin.add(rules[p.Kind].Hit(p.Selection, finish), p.Tenths)
		o.Market[p.Kind] = bin
	}
	for _, r := range price.Standard.Unavailable {
		o.Unavailable[r.Kind]++
	}
}

func TestMasterPreviewStudyControls(t *testing.T) {
	const seed = 7301
	control, err := runMasterStudy(t.Context(), "generated", seed, 1)
	if err != nil {
		t.Fatal(err)
	}
	renamed, err := runMasterStudy(t.Context(), "rename", seed, 1)
	if err != nil {
		t.Fatal(err)
	}
	if control.OutputDigest != renamed.OutputDigest || control.Races != 14 || len(control.Economy) != 7 ||
		control.Market[racing.TicketWin].Wins != control.Races || control.Market[racing.TicketPlace].Starts == 0 {
		t.Fatal("name-only revision changed schedule, outcomes or fixed prices, or market control incomplete")
	}
	extreme, err := runMasterStudy(t.Context(), "extreme", seed, 1)
	if err != nil {
		t.Fatal(err)
	}
	if extreme.OutputDigest == control.OutputDigest || extreme.ChallengeStarts == 0 ||
		!slices.Contains(extreme.Warnings, "custom-performance-needs-season-review") {
		t.Fatal("full custom input did not reach the running simulation")
	}
}

var (
	masterStudyOutput = flag.String("master-study-output", "", "exclusive output for synthetic master evaluation")
	masterStudyMode   = flag.String("master-study-mode", "generated", "generated, rename, partial, or extreme")
	masterStudySeed   = flag.Int64("master-study-seed", 7301, "fixture master and season seed")
	masterStudyWeeks  = flag.Int("master-study-weeks", 52, "weeks to replay")
)

func TestMasterPreviewStudyRun(t *testing.T) {
	if *masterStudyOutput == "" {
		t.Skip("requires an explicit -master-study-output path")
	}
	out, err := runMasterStudy(t.Context(), *masterStudyMode, *masterStudySeed, *masterStudyWeeks)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(*masterStudyOutput, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(f).Encode(out); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}
