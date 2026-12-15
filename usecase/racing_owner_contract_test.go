package usecase

import (
	"bytes"
	"encoding/json"
	"math"
	"math/rand"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

func ownerOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func ownerFixture(t *testing.T) *ownerBook {
	t.Helper()
	b, err := newOwnerBook(7301, ownerCases("4")[0])
	ownerOK(t, err)
	for h := 1; h <= 40; h++ {
		b.stock[h].price = 100
	}
	ownerOK(t, b.begin(1))
	return b
}

func ownerRace(n int) (racing.Race, []racing.EngineFinish) {
	r := racing.Race{Start: time.Date(2027, 1, 10, 21, 0, 0, 0, financeJST), Division: 1}
	var finish []racing.EngineFinish
	for h := 1; h <= n; h++ {
		r.Entries = append(r.Entries, racing.Entry{HorseID: h, Number: h, Challenge: h == 1})
		finish = append(finish, racing.EngineFinish{HorseID: h, Number: h, Rank: h})
	}
	return r, finish
}

func TestOwnerStudyPrizes(t *testing.T) {
	for _, v := range []struct {
		div, n       int
		grade        string
		first, total [3]int
	}{
		{1, 8, "", [3]int{15, 15, 15}, [3]int{30, 30, 30}},
		{1, 4, "", [3]int{15, 15, 15}, [3]int{28, 28, 28}},
		{1, 5, "G1", [3]int{15, 30, 45}, [3]int{30, 60, 90}},
		{1, 5, "G2", [3]int{15, 22, 30}, [3]int{30, 44, 60}},
		{1, 5, "G3", [3]int{15, 18, 22}, [3]int{30, 35, 44}},
		{2, 4, "", [3]int{10, 10, 10}, [3]int{19, 19, 19}},
		{2, 6, "G3", [3]int{10, 12, 15}, [3]int{20, 23, 29}},
	} {
		for scale := range 3 {
			b := ownerFixture(t)
			r, f := ownerRace(v.n)
			r.Division, r.Grade = v.div, v.grade
			b.rules.Scale = scale
			s := b.start(r)
			ownerOK(t, b.settle(&s, f))
			for h := 1; h <= v.n; h++ {
				ownerOK(t, b.buy(h, h, 0, 100))
			}
			r.Cancelled = true
			s = b.start(r)
			ownerOK(t, b.settle(&s, nil))
			if b.cash.Prize != 0 {
				t.Fatal("operator or cancelled race paid")
			}
			r.Cancelled = false
			s = b.start(r)
			b.rules.Scale = (scale + 1) % 3
			if b.settle(&s, nil) == nil {
				t.Fatal("missing finish interpreted as confirmed")
			}
			bad := slices.Clone(f)
			bad[0].HorseID = 2
			if b.settle(&s, bad) == nil || b.cash.Prize != 0 {
				t.Fatal("invalid finish paid")
			}
			ownerOK(t, b.settle(&s, f))
			ownerOK(t, b.settle(&s, f))
			if b.players[0].Prize != int64(v.first[scale]) || b.cash.Prize != int64(v.total[scale]) || b.players[5].Prize != 0 {
				t.Fatalf("wrong prize: %+v scale %d: %d/%d", v, scale, b.players[0].Prize, b.cash.Prize)
			}
		}
	}
}

func TestOwnerStudyTrading(t *testing.T) {
	b := ownerFixture(t)
	for h := 1; h <= 5; h++ {
		ownerOK(t, b.buy(1, h, 0, 100))
	}
	if b.buy(1, 6, 0, 100) == nil || b.buy(2, 1, 0, 100) == nil || b.sell(2, 1, 1, 70, false) == nil {
		t.Fatal("cap, competing or foreign trade")
	}
	old := b.stock[1].revision
	b.stock[1].price = 500
	if b.proceeds(1) != 70 {
		t.Fatal("price increase windfall")
	}
	b.stock[1].price = 99
	if b.sell(1, 1, old, 70, false) == nil || b.proceeds(1) != 69 {
		t.Fatal("stale quote or rounding")
	}
	b.stock[1].price = 100
	ownerOK(t, b.sell(1, 1, old, 70, false))
	if b.buy(1, 1, 0, 100) == nil || b.buy(1, 1, b.stock[1].revision, 99) == nil {
		t.Fatal("stale offer")
	}
	ownerOK(t, b.buy(1, 1, b.stock[1].revision, 100))
	if b.sell(1, 1, old, 70, false) == nil {
		t.Fatal("stale period")
	}
	ownerOK(t, b.sell(1, 1, b.stock[1].revision, 70, false))
	ownerOK(t, b.buy(2, 1, b.stock[1].revision, 100))
	ownerOK(t, b.buy(1, 6, 0, 100))
	if b.players[0].Billed != 18 || b.players[0].Paid != 15 || b.players[1].Billed != 3 || b.players[0].Count != 5 {
		t.Fatal("weekly claim key did not survive resale")
	}
	b.stock[10] = ownerLot{basis: math.MaxInt64, price: math.MaxInt64}
	if b.proceeds(10) != 6456360425798343064 {
		t.Fatal("overflow")
	}
	// 運営との往復に他口座への入金はない。低価格馬の再購入を繰り返しても残高は減る。
	b = ownerFixture(t)
	for round := range 20 {
		ownerOK(t, b.buy(1, 1, b.stock[1].revision, 100))
		ownerOK(t, b.sell(1, 1, b.stock[1].revision, 70, false))
		if b.model.agents[0].Balance.Available != 997-int64(round+1)*30 || b.model.agents[1].Balance.Available != 1000 {
			t.Fatal("round trip")
		}
	}
}

func TestOwnerStudyCutoffAndFrozenPayee(t *testing.T) {
	b := ownerFixture(t)
	r, f := ownerRace(4)
	cut := r.Start.Add(-5 * time.Minute)
	b.cutoff(r, cut.Add(-time.Microsecond), false)
	ownerOK(t, b.buy(1, 1, 0, 100))
	b.cutoff(r, cut, false)
	if b.sell(1, 1, 1, 70, false) == nil || b.buy(2, 2, 0, 100) == nil {
		t.Fatal("cutoff crossed")
	}
	ownerOK(t, b.buy(2, 5, 0, 100))
	delayed := r.Start.Add(4 * time.Hour)
	b.cutoff(r, delayed, false)
	if b.sell(1, 1, 1, 70, false) == nil || b.begin(2) == nil {
		t.Fatal("skipped delayed barrier")
	}
	s := b.start(r)
	b.cutoff(r, delayed, true)
	ownerOK(t, b.sell(1, 1, 1, 70, false))
	ownerOK(t, b.buy(2, 1, b.stock[1].revision, 100))
	ownerOK(t, b.settle(&s, f))
	if b.players[0].Prize != 15 || b.players[1].Prize != 0 {
		t.Fatal("paid current owner instead of frozen recipient")
	}
	ownerOK(t, b.closeWeek(delayed))
	entries := b.model.ledgerEntries
	ownerOK(t, b.closeWeek(delayed))
	if b.model.ledgerEntries != entries || b.week != 1 {
		t.Fatal("weekly replay")
	}
	ownerOK(t, b.begin(2))
	if b.players[1].Billed != 12 {
		t.Fatal("missed new week")
	}
}

func loseOwnerCash(t *testing.T, b *ownerBook, amount int64) {
	t.Helper()
	a := &b.model.agents[0]
	ownerOK(t, b.model.apply(a, fgb.Reserve(amount)))
	ownerOK(t, b.model.apply(a, fgb.Forfeit(amount)))
	a.Stake += amount
}

func TestOwnerStudyFundsGraceAndRepayment(t *testing.T) {
	b := ownerFixture(t)
	a := &b.model.agents[0]
	ownerOK(t, b.model.apply(a, fgb.Reserve(900)))
	if b.buy(1, 1, 0, 100) == nil {
		t.Fatal("held stake counted as cash")
	}
	ownerOK(t, b.model.apply(a, fgb.Release(900)))
	ownerOK(t, b.buy(1, 1, 0, 100))
	loseOwnerCash(t, b, 900)
	if a.Loan != 0 || b.buy(1, 2, 0, 100) == nil {
		t.Fatal("automatic purchase loan")
	}
	r, _ := ownerRace(4)
	ownerOK(t, b.model.loan(a, r.Start))
	b.stock[2].price = 50
	if b.buy(1, 2, 0, 50) == nil {
		t.Fatal("debt financed purchase")
	}
	ownerOK(t, b.closeWeek(r.Start))
	if a.Repayment != 97 || a.Balance.Debt != 3 || !a.Role.Desired || b.players[0].Paid != 3 {
		t.Fatal("wrong order")
	}

	b = ownerFixture(t)
	ownerOK(t, b.buy(1, 1, 0, 100))
	ownerOK(t, b.buy(1, 2, 0, 100))
	loseOwnerCash(t, b, 800)
	b.model.agents[0].joined = false
	ownerOK(t, b.closeWeek(r.Start))
	p := &b.players[0]
	if p.Due != 6 || p.Forced != 0 {
		t.Fatal("no grace")
	}
	ownerOK(t, b.begin(2))
	p.prefer = 2
	ownerOK(t, b.closeWeek(r.Start.AddDate(0, 0, 7)))
	if p.Due != 0 || p.Forced != 1 || p.Paid != 12 || b.stock[1].uid != 1 || b.stock[2].uid != 0 || b.model.agents[0].Balance.Available != 58 {
		t.Fatal("forced sale did not respect preference, count or fee priority")
	}
}

func TestOwnerStudyLockAndResidual(t *testing.T) {
	b := ownerFixture(t)
	ownerOK(t, b.buy(1, 1, 0, 100))
	loseOwnerCash(t, b, 900)
	// 極端な回収待ちを模擬。新規開催なし、免除設定なし。24週分の72に対し売却額70。
	r, _ := ownerRace(4)
	for week := 1; week <= 24; week++ {
		if week > 1 {
			ownerOK(t, b.begin(week))
		}
		b.stock[1].locked = week < 24
		ownerOK(t, b.closeWeek(r.Start.AddDate(0, 0, 7*(week-1))))
	}
	p := &b.players[0]
	if p.Count != 0 || p.Due != 2 || p.Paid != 70 || p.Forced != 1 {
		t.Fatal("arrears erased")
	}
	ownerOK(t, b.begin(25))
	a := &b.model.agents[0]
	ownerOK(t, b.model.apply(a, fgb.Delta{Available: 500}))
	a.Payout += 500
	if b.buy(1, 2, 0, 100) == nil {
		t.Fatal("unpaid fees ignored")
	}
	ownerOK(t, b.closeWeek(r.Start.AddDate(0, 0, 7*24)))
	if p.Due != 0 || p.Active != 4 || a.Loan != 0 || a.Balance.Available != 498 {
		t.Fatal("dormancy or partial recovery")
	}
}

func TestOwnerStudyBonusExcludesOwner(t *testing.T) {
	for _, profit := range []int64{999, 1000, 4999, 5000} {
		b := ownerFixture(t)
		b.rules.Bonus = true
		ownerOK(t, b.buy(1, 1, 0, 100))
		a := &b.model.agents[0]
		ownerOK(t, b.model.apply(a, fgb.Delta{Available: profit}))
		a.Payout = profit
		r, f := ownerRace(4)
		s := b.start(r)
		ownerOK(t, b.settle(&s, f))
		ownerOK(t, b.closeWeek(r.Start))
		want := map[int64]int64{999: 0, 1000: 500, 4999: 500, 5000: 1500}[profit]
		if b.players[0].Bonus != want || a.Balance.Available != 1000+profit+want+15-103 {
			t.Fatal("owner cash entered ticket tier")
		}
	}
}

func TestOwnerStudyUnchangedP3(t *testing.T) {
	const seed = 7301
	m, err := racing.GenerateMasterVersion(seed, racing.V9MasterVersion)
	ownerOK(t, err)
	e, err := newP3Economy(seed)
	ownerOK(t, err)
	first := e.agents[0].opened
	p := profileReplay{Horses: map[int]*profileHorse{}, Gaps: map[int]int{}, Streaks: map[int]int{}, exposed: map[int64]bool{}}
	for _, h := range m.Horses {
		p.Horses[h.ID] = &profileHorse{Division: h.Division}
	}
	var raw bytes.Buffer
	rng := rand.New(rand.NewSource(seed))
	var history []racing.Schedule
	for w := range 5 {
		s, err := racing.GenerateScheduleVersion(t.Context(), m, first.AddDate(0, 0, w*7), rng.Int63(), history, racing.SlotScheduleVersion, nil)
		ownerOK(t, err)
		ownerOK(t, json.NewEncoder(&raw).Encode(s))
		history = append(history, s)
		for i := range s.Races {
			in, err := p.input(s, i, m)
			ownerOK(t, err)
			markets, err := ownerMarkets(in, true)
			ownerOK(t, err)
			result, err := racing.RunRace(in)
			ownerOK(t, err)
			if w == 0 && i == 0 {
				// 表示名だけを変えた複製。元の入力・過去の表示も変わらないこと。
				renamed := in
				renamed.Entries = slices.Clone(in.Entries)
				renamed.Entries[0].Horse.Name = "テストメイ"
				changed, err := racing.RunRace(renamed)
				ownerOK(t, err)
				prices, err := ownerMarkets(renamed, true)
				ownerOK(t, err)
				if !reflect.DeepEqual(result, changed) || !reflect.DeepEqual(markets, prices) || in.Entries[0].Horse.Name == renamed.Entries[0].Horse.Name {
					t.Fatal("display affected race")
				}
			}
			ownerOK(t, e.replayRace(in, result, markets["R4"], p3RacePlan{final: i == 13}))
		}
	}
	report, err := replayOwners(bytes.NewReader(raw.Bytes()), seed, "4", 5)
	ownerOK(t, err)
	var off, bands *ownerBook
	for _, c := range report.Cases {
		if c.Rules.Name == "off" {
			off = c.book
		}
		if c.Rules.Name == "bands" {
			bands = c.book
		}
	}
	if !reflect.DeepEqual(off.model.agents, e.agents) || off.model.ledgerEntries != e.ledgerEntries || bands.cash.Buy == 0 || report.Races != 70 {
		t.Fatal("P3 control diverged or no ownership")
	}
	if _, err := replayOwners(bytes.NewReader(raw.Bytes()), seed, "4", 4); err == nil {
		t.Fatal("extra week accepted")
	}
	if _, err := replayOwners(bytes.NewReader(raw.Bytes()), seed, "test-91-A", 5); err == nil {
		t.Fatal("wrong calendar accepted")
	}
}

func TestOwnerStudyShortWeekAndRefund(t *testing.T) {
	const seed = 7301
	b := ownerFixture(t)
	b.rules.Bonus = true
	m, err := racing.GenerateMasterVersion(seed, racing.V9MasterVersion)
	ownerOK(t, err)
	first := b.model.agents[0].opened
	s, err := racing.GenerateScheduleVersion(t.Context(), m, first, rand.New(rand.NewSource(seed)).Int63(), nil, racing.SlotScheduleVersion, nil)
	ownerOK(t, err)
	p := profileReplay{Horses: map[int]*profileHorse{}, Gaps: map[int]int{}, Streaks: map[int]int{}, exposed: map[int64]bool{}}
	for _, h := range m.Horses {
		p.Horses[h.ID] = &profileHorse{Division: h.Division}
	}
	// 第14枠だけ管理対象。開始前13枠に払戻・賞金・報奨を作らない。
	in, err := p.input(s, 13, m)
	ownerOK(t, err)
	markets, err := ownerMarkets(in, false)
	ownerOK(t, err)
	result, err := racing.RunRace(in)
	ownerOK(t, err)
	ownerOK(t, b.buy(1, in.Race.Entries[0].HorseID, 0, 100))
	ownerOK(t, b.model.replayRace(in, result, markets["R4"], p3RacePlan{cancelled: true}))
	r := in.Race
	r.Cancelled = true
	snapshot := b.start(r)
	ownerOK(t, b.settle(&snapshot, nil))
	ownerOK(t, b.closeWeek(r.Start))
	if b.model.raceCount != 1 || b.model.cancelled != 1 || b.model.agents[0].Balance.Available != 897 || b.cash.Prize != 0 || b.cash.Bonus != 0 {
		t.Fatal("invalid shortened week")
	}
	var refunds int64
	for _, a := range b.model.agents {
		if a.Stake != 0 || a.Payout != 0 || a.Balance.Held != 0 {
			t.Fatal("refund contaminated settled totals")
		}
		refunds += a.Refund
	}
	if refunds == 0 {
		t.Fatal("no refund exercised")
	}
}
