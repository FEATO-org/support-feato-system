package racing

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

func win5Program(t testing.TB) (Master, Schedule) {
	t.Helper()
	m, err := GenerateMasterVersion(7301, V9MasterVersion)
	if err != nil {
		t.Fatal(err)
	}
	s, err := GenerateScheduleVersion(t.Context(), m, WeekStart(time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)), 105, nil, SlotScheduleVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	return m, s
}

func TestWin5ProgramAndFrozenLine(t *testing.T) {
	m, s := win5Program(t)
	b, err := FreezeWin5(m, s)
	if err != nil {
		t.Fatal(err)
	}
	if b.Week != "2027-01-04" || b.Cutoff().In(jst).Format("Mon 15:04") != "Fri 20:55" ||
		b.Legs[4].Start.In(jst).Format("Mon 15:04") != "Sun 21:00" {
		t.Fatal(b)
	}
	for _, mutate := range []func(*Schedule){
		func(s *Schedule) { s.Version = "unknown" }, func(s *Schedule) { s.Races = s.Races[:13] }, func(s *Schedule) { s.Races[10].Cancelled = true },
		func(s *Schedule) { s.Races[9].Start = s.Races[9].Start.Add(time.Second) }, func(s *Schedule) { s.Races[13].Start = s.Week.AddDate(0, 0, 7) },
		func(s *Schedule) { s.Races[11].Entries[1] = s.Races[11].Entries[0] },
	} {
		var bad Schedule
		data, _ := json.Marshal(s)
		if err := json.Unmarshal(data, &bad); err != nil {
			t.Fatal(err)
		}
		mutate(&bad)
		if _, err := FreezeWin5(m, bad); err == nil {
			t.Fatal("unsafe program allowed")
		}
	}
	s.Seed++
	m.Seed++
	b2, err := FreezeWin5(m, s)
	x, _ := json.Marshal(b)
	y, _ := json.Marshal(b2)
	if err != nil || string(x) != string(y) {
		t.Fatal("price uses a seed")
	}
	var line Win5Line
	for i, l := range b.Legs {
		line[i] = Win5Pick{l.RaceID, l.Entries[0].HorseID}
	}
	if ok, err := b.Hit(line, line); err != nil || !ok {
		t.Fatal(err)
	}
	other := line
	other[3].HorseID = b.Legs[3].Entries[1].HorseID
	if ok, err := b.Hit(line, other); err != nil || ok {
		t.Fatal(err)
	}
	other[2].RaceID = line[1].RaceID
	if _, err := b.Quote(other); err == nil {
		t.Fatal("wrong race")
	}
	other = line
	other[3].HorseID = math.MaxInt
	if _, err := b.Quote(other); err == nil {
		t.Fatal("wrong horse")
	}
	b.RuleVersion = "unknown"
	if _, err := b.Quote(line); err == nil {
		t.Fatal("unknown rule")
	}
}

func TestWin5IntegerPrice(t *testing.T) {
	m, s := win5Program(t)
	b, err := FreezeWin5(m, s)
	if err != nil {
		t.Fatal(err)
	}
	var line Win5Line
	for i := range b.Legs {
		l := &b.Legs[i]
		l.Entries = []Win5Entry{{Number: 1, HorseID: 1}, {Number: 2, HorseID: 2}, {Number: 3, HorseID: 3}, {Number: 4, HorseID: 4}}
		line[i] = Win5Pick{l.RaceID, 1}
	}
	for _, tc := range []struct {
		parts int64
		want  int
	}{{250000000, 9216}, {300000000, 3703}, {1, 10000}, {999999997, 11}} {
		for _, l := range b.Legs {
			l.Entries[0].Parts = tc.parts
			l.Entries[1].Parts = Win5Parts - tc.parts - 2
			l.Entries[2].Parts, l.Entries[3].Parts = 1, 1
		}
		// 別脚に同一馬を指定できる。5乗がint64に収まらない分子分母でも正確に切り捨てる。
		if got, err := b.Quote(line); err != nil || got != tc.want {
			t.Fatalf("%d: %d, %v", tc.parts, got, err)
		}
	}
	b.Legs[4].Entries[0].Parts = math.MaxInt64
	if _, err := b.Quote(line); err == nil {
		t.Fatal("broken price accepted")
	}
}

func BenchmarkWin5Freeze(b *testing.B) {
	m, s := win5Program(b)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := FreezeWin5(m, s); err != nil {
			b.Fatal(err)
		}
	}
}
