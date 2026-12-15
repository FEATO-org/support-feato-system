package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"strings"
	"testing"
	"time"
)

type fraFixture struct {
	RacingReadSnapshot
	now    time.Time
	races  []FRARace
	groups []FRAGroup
	win5   []Win5FinalTicket
	seals  map[string]time.Time
}

func (f *fraFixture) View(_ context.Context, fn func(RacingReadSnapshot) error) error { return fn(f) }
func (f *fraFixture) Now() time.Time                                                  { return f.now.UTC() }
func (f *fraFixture) FRAGuild() (string, error)                                       { return "901", nil }
func (f *fraFixture) FRAPublicWeeks(_ RacingPeriod, n int64, hash string) (map[string]time.Time, error) {
	if n != 5 || hash != financeFingerprint("weekly settlement") {
		return nil, ErrFinanceInvariant
	}
	return f.seals, nil
}
func (f *fraFixture) FRAStandard(p RacingPeriod) ([]FRARace, []FRAGroup, error) {
	var races []FRARace
	var groups []FRAGroup
	for _, r := range f.races {
		if !fraContains(p, r.Scheduled) {
			continue
		}
		races = append(races, r)
		for _, g := range f.groups {
			if g.RaceID == r.ID {
				groups = append(groups, g)
			}
		}
	}
	return races, groups, nil
}
func (f *fraFixture) WalkWin5Tickets(p RacingPeriod, user string, visit func(Win5FinalTicket) error) error {
	if user != "" {
		return ErrFinanceInvariant
	}
	for _, w := range f.win5 {
		if fraContains(p, w.FinalSlot) {
			if err := visit(w); err != nil {
				return err
			}
		}
	}
	return nil
}
func (f *fraFixture) get(t *testing.T, period string, admin bool) FRAReport {
	t.Helper()
	out, err := NewRacingRead(f).FRAReport(t.Context(), FRARequest{GuildID: "901", Period: period, Category: "all", Admin: admin})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestFRAJSTAndReconciliation(t *testing.T) {
	// 12月28日週の途中で年越し。通常券と同じ数値IDを持つWIN5も最終脚の予定日だけに帰属。
	jan1 := time.Date(2027, 1, 1, 0, 0, 0, 0, financeJST)
	f := &fraFixture{now: jan1.AddDate(0, 0, 3),
		races: []FRARace{
			{"2026-12-28/08", jan1.Add(-time.Microsecond), 1, false},
			{"2026-12-28/09", jan1, 2, false},
			{"2026-12-28/10", jan1.Add(time.Hour), 2, true},
			{"2027-01-04/01", jan1.AddDate(0, 0, 3), 1, false},
		},
		groups: []FRAGroup{
			{"2026-12-28/08", "win", 2, big.NewInt(100), big.NewInt(400)},
			{"2026-12-28/09", "place", 1, big.NewInt(60), big.NewInt(0)},
			{"2026-12-28/09", "quinella", 2, big.NewInt(70), big.NewInt(0)},
			{"2026-12-28/09", "exacta", 1, big.NewInt(50), big.NewInt(0)},
			{"2026-12-28/10", "win", 1, big.NewInt(20), big.NewInt(20)},
		},
		win5: []Win5FinalTicket{{ID: 1, EventID: "W5/2026-12-28", FinalSlot: jan1.AddDate(0, 0, 2), User: "987654321", Status: TicketWon, Stake: 20, Payout: 80}},
	}
	for _, c := range []struct {
		period                                    string
		completed, tickets, sales, payout, refund int64
	}{
		{"all", 3, 7, 300, 480, 20}, {"last-week", 2, 7, 300, 480, 20}, {"this-week", 1, 0, 0, 0, 0},
		{"month", 2, 5, 200, 80, 20}, {"year", 2, 5, 200, 80, 20}, {"last-4-weeks", 3, 7, 300, 480, 20},
	} {
		r := f.get(t, c.period, true)
		a := r.Total.Amounts
		if r.Total.Completed != c.completed || a.Tickets != c.tickets || a.Sales.Int64() != c.sales || a.Payout.Int64() != c.payout || a.Refunds.Int64() != c.refund || a.Net().Int64() != c.sales-c.payout || !r.AsOf.Equal(f.now) {
			t.Fatal(c, r.Total, a)
		}
		for _, set := range [][]FRARow{r.Markets, r.Divisions, r.Weeks} {
			var n, s, p, z int64
			for _, b := range set {
				n += b.Amounts.Tickets
				s += b.Amounts.Sales.Int64()
				p += b.Amounts.Payout.Int64()
				z += b.Amounts.Refunds.Int64()
			}
			if n != c.tickets || s != c.sales || p != c.payout || z != c.refund {
				t.Fatal(c, set)
			}
		}
	}
	report := f.get(t, "all", true)
	p, m := report.Total.Amounts.Rates()
	if p != "160.00%" || m != "-60.00%" || len(report.Markets) != 5 || len(report.Divisions) != 3 || report.Divisions[2].Completed != 0 {
		t.Fatal(p, m, report)
	}
	zero := f.get(t, "this-week", true)
	if p, m := zero.Total.Amounts.Rates(); p != "N/A" || m != "N/A" {
		t.Fatal(p, m)
	}
	f.now = jan1.AddDate(0, 0, 24)
	if r := f.get(t, "last-4-weeks", true); r.Total.Completed != 1 || !r.Period.From.Equal(jan1.AddDate(0, 0, 3)) {
		t.Fatal("four-week boundary", r)
	}
}

func TestFRAPublicNoDifferencing(t *testing.T) {
	start := time.Date(2026, 12, 21, 0, 0, 0, 0, financeJST)
	f := &fraFixture{now: start.AddDate(0, 0, 22), seals: map[string]time.Time{}}
	for n := range 4 {
		at := start.AddDate(0, 0, n*7)
		key := at.Format(financeDate)
		id := FinanceRaceID(key, 14)
		f.races = append(f.races, FRARace{id, at.AddDate(0, 0, 6), 1, false})
		f.groups = append(f.groups, FRAGroup{id, "win", 5, big.NewInt(100), big.NewInt(120)})
		f.seals[key] = at.AddDate(0, 0, 7).Add(-time.Hour)
	}
	// 通算でも進行中の週を差分で復元させない。権限を指定しなければ必ず一般集計。
	r := f.get(t, "all", false)
	if len(r.Weeks) != 3 || r.Total.Amounts == nil || r.Total.Amounts.Tickets != 15 || r.Total.Amounts.Refunds != nil ||
		len(r.Markets) != 0 || len(r.Divisions) != 0 {
		t.Fatal(r)
	}
	for _, period := range []string{"month", "year", "last-4-weeks", "this-week"} {
		r := f.get(t, period, false)
		if r.Total.Amounts != nil || r.Weeks[0].Amounts != nil {
			t.Fatal(period, r)
		}
		if period == "month" || period == "year" {
			if len(r.Weeks) != 3 || r.Weeks[1].Amounts == nil || r.Weeks[2].Amounts != nil {
				t.Fatal("calendar fragment", period, r)
			}
		}
	}
	f.groups[1].Stake = big.NewInt(1234560)
	f.groups[1].Payout = big.NewInt(8765430)
	f.win5 = []Win5FinalTicket{{ID: 1, User: "55555555", EventID: "W5/2026-12-28", Status: TicketRefunded, Stake: 40, Payout: 40, FinalSlot: start.AddDate(0, 0, 13)}}
	for _, seal := range []time.Time{{}, start.AddDate(0, 0, 14)} {
		// 購入者不足・未確定・翌週への遅延。前後の安全な週だけ残し、総額からの逆算を防ぐ。
		f.seals["2026-12-28"] = seal
		r := f.get(t, "all", false)
		if r.Total.Amounts != nil || r.Weeks[1].Amounts != nil || r.Weeks[0].Amounts == nil || r.Weeks[2].Amounts == nil ||
			r.Weeks[0].Amounts.Refunds != nil {
			t.Fatal(r)
		}
		raw, _ := json.Marshal(r)
		for _, secret := range []string{"1234560", "8765430", "55555555", "W5/", "DIV.1"} {
			if strings.Contains(string(raw), secret) {
				t.Fatal(string(raw))
			}
		}
	}
}

func TestFRALargeAndInvalid(t *testing.T) {
	now := time.Date(2027, 1, 4, 0, 0, 0, 0, financeJST)
	id := "2027-01-04/01"
	f := &fraFixture{now: now, races: []FRARace{{id, now, 1, false}}}
	for _, kind := range []string{"win", "place", "exacta", "quinella", "trio", "wide", "trifecta"} {
		f.groups = append(f.groups, FRAGroup{id, kind, 1, big.NewInt(10), big.NewInt(math.MaxInt64)})
	}
	r := f.get(t, "all", true)
	if len(r.Markets) != 7 || r.Total.Amounts.Payout.String() != "64563604257983430649" {
		t.Fatal(r)
	}
	q := FRARequest{GuildID: "901", Category: "betting", Period: "all", Admin: true}
	check := func(q FRARequest) {
		t.Helper()
		r, err := NewRacingRead(f).FRAReport(t.Context(), q)
		if err == nil || r.Total.Amounts != nil || len(r.Markets) != 0 {
			t.Fatal("partial result", r, err)
		}
	}
	check(FRARequest{GuildID: "902", Category: "betting", Period: "all", Admin: true})
	check(FRARequest{GuildID: "901", Category: "owner", Period: "all"})
	check(FRARequest{GuildID: "901", Category: "all", Period: "yesterday"})
	base := f.groups
	f.groups = append(base, base[0])
	check(q)
	f.groups = base
	f.groups[0].Tickets = math.MaxInt64
	check(q)
	f.groups[0].Tickets = 1
	f.groups[0].Kind = "unrecognized"
	check(q)
	f.groups = nil
	w := Win5FinalTicket{ID: 1, Status: TicketLost, Stake: 20, FinalSlot: now, EventID: "W5/2027-01-04"}
	f.win5 = []Win5FinalTicket{w, w}
	report, err := NewRacingRead(f).FRAReport(t.Context(), q)
	if !errors.Is(err, ErrFinanceInvariant) || report.Total.Amounts != nil {
		t.Fatal(report, err)
	}
}
