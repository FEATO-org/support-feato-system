package usecase

import (
	"math"
	"math/big"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
)

func bj107Check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestBlackjack107EligibilityAndCarry(t *testing.T) {
	// 2028-01-03 月曜0時の前後。週は開始時刻ではなく確定DB時刻で決める。
	at := time.Date(2028, 1, 2, 15, 0, 0, 0, time.UTC)
	week, next := bj107Week(at.Add(-time.Microsecond)), bj107Week(at)
	if week != at.AddDate(0, 0, -7).Unix() || next != at.Unix() {
		t.Fatal("JST period boundary")
	}
	for day := 0; day < 7; day++ {
		if bj107Week(at.AddDate(0, 0, day)) != next {
			t.Fatalf("week changed on day %d", day)
		}
	}
	win := bj107Result{Wins: 1}
	for _, start := range []int64{90, 100} {
		f := fgb.Balances{Available: start, Debt: 1500}
		b := bj107Book{}
		_, err := b.reserve(f, 0, 0, bj107Standard)
		bj107Check(t, err)
		b, s, err := b.settle(week, 1000, 0, win)
		bj107Check(t, err)
		if b.pending() != 5 || s.Delta != (fgb.Delta{}) || b.Profit != 5 {
			t.Fatal(b, s)
		}
		if _, _, err = b.claim(); err == nil {
			t.Fatal("one win claimed")
		}
		// 競馬払戻で資格喪失しても一勝分は残る。拘束額で資格を迂回できない。
		for _, held := range []int64{0, 100} {
			if _, err = b.reserve(fgb.Balances{Available: 101 - held, Held: held, Debt: 999}, 0, 0, bj107Standard); err == nil {
				t.Fatal("101 qualified")
			}
		}
		if _, err = b.reserve(fgb.Balances{Available: 5}, 0, 10, bj107Standard); err == nil {
			t.Fatal("pending as stake")
		}
		_, err = b.reserve(f, 0, 0, bj107Standard)
		bj107Check(t, err)
		b, s, err = b.settle(next, 500, 0, win)
		bj107Check(t, err)
		if b.Awards[0].Week != week || b.Awards[1].Week != next || s.Credited != 5 || b.Profit != 5 {
			t.Fatal(b)
		}
		if _, err = b.reserve(f, 0, 0, bj107Standard); err == nil {
			t.Fatal("third reward before claim")
		}
		b, d, err := b.claim()
		bj107Check(t, err)
		f, err = fgb.Apply(f, d)
		bj107Check(t, err)
		if f.Available != start+10 || b.Profit != 5 || b.Count != 0 {
			t.Fatal(f, b)
		}
		if _, _, err = b.claim(); err == nil {
			t.Fatal("duplicate claim")
		}
		if _, err = b.reserve(f, 0, 0, bj107Standard); (err == nil) != (start == 90) {
			t.Fatal("threshold", f)
		}
		if start == 100 {
			d, err := b.reserve(f, 0, 20, bj107Standard)
			bj107Check(t, err)
			f, err = fgb.Apply(f, d)
			bj107Check(t, err)
			b, s, err = b.settle(next, 500, 20, bj107Result{Loss: 20})
			bj107Check(t, err)
			f, err = fgb.Apply(f, s.Delta)
			bj107Check(t, err)
			if f.Available != 90 || b.Profit != -15 {
				t.Fatal(f, b)
			}
			_, err = b.reserve(f, 0, 0, bj107Standard)
			bj107Check(t, err)
		}
	}
	for room := int64(0); room <= 10; room++ {
		b := bj107Book{Week: week, Limit: 1000, Profit: 1000 - room}
		for range 2 {
			_, err := b.reserve(fgb.Balances{}, 0, 0, bj107Standard)
			bj107Check(t, err)
			b, _, err = b.settle(week, 1000, 0, win)
			bj107Check(t, err)
		}
		if b.pending() != room || b.Profit != 1000 || room == 0 && b.Count != 0 {
			t.Fatal(room, b)
		}
		if room > 0 {
			_, d, err := b.claim()
			bj107Check(t, err)
			if d.Available != room {
				t.Fatal(d)
			}
		}
	}
}

func TestBlackjack107AtomicCap(t *testing.T) {
	const week = 100000
	b := bj107Book{Week: week, Limit: 1000, Profit: 950}
	win := bj107Result{Principal: 100, Gain: 100, Wins: 1}
	b, p, err := b.settle(week, 1000, 100, win)
	bj107Check(t, err)
	if p.Delta.Available != 150 || p.Burn != 50 || b.Profit != 1000 {
		t.Fatal(b, p)
	}
	b, p, err = b.settle(week, 1000, 100, win)
	bj107Check(t, err)
	if p.Delta.Available != 100 || p.Burn != 100 {
		t.Fatal(p)
	}
	b, p, err = b.settle(week, 1000, 100, bj107Result{Loss: 100})
	bj107Check(t, err)
	if b.Profit != 900 || p.Credited != 0 || p.Burn != 0 {
		t.Fatal(b, p)
	}
	if _, _, err = b.settle(week, 500, 100, win); err == nil {
		t.Fatal("retroactive change")
	}
	if bj107Room(1000, -1000) != 2000 || bj107Room(1000, math.MinInt64) != math.MaxInt64 {
		t.Fatal("unsafe headroom")
	}
	// 範囲の端点を含め、多倍長整数の独立した計算と照合する。
	for _, limit := range []int64{0, 250, 500, 1000, math.MaxInt64} {
		for _, before := range []int64{math.MinInt64, math.MinInt64 + 99, -1000, -5, 0, limit - 1, limit} {
			for _, r := range []bj107Result{win, {Principal: 100}, {Loss: 100}, {Principal: 100, Loss: 100, Gain: 100}, {Principal: 200, Loss: 100, Gain: 200}} {
				book := bj107Book{Week: week, Limit: limit, Profit: before}
				net := new(big.Int).Sub(big.NewInt(before), big.NewInt(r.Loss))
				newBook, paid, err := book.settle(week, limit, r.Principal+r.Loss, r)
				if !net.IsInt64() {
					if err == nil || newBook != book || paid != (bj107Payment{}) {
						t.Fatal("partial overflow", newBook)
					}
					continue
				}
				bj107Check(t, err)
				net.Add(net, big.NewInt(r.Gain))
				if net.Cmp(big.NewInt(limit)) > 0 {
					net.SetInt64(limit)
				}
				if newBook.Profit != net.Int64() || paid.Burn+paid.Credited != r.Gain ||
					newBook.Profit-before != paid.Credited-r.Loss || paid.Delta.Available != r.Principal+paid.Credited {
					t.Fatal(book, r, newBook, paid)
				}
			}
		}
	}
	if _, _, err = b.settle(week, 1000, 100, bj107Result{Principal: math.MaxInt64, Loss: 101}); err == nil {
		t.Fatal("malformed principal")
	}
}

// 競馬側に常に別の拘束を残したまま、追加拘束・分割・週替わりを繰返す。
// 利用可能額の変化と純資産を別経路で合算し、元本の二重消費を検出する。
func TestBlackjack107JournalProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(107, 19))
	opening := fgb.Balances{Available: 10000000, Held: 400, Debt: 200}
	f, b := opening, bj107Book{}
	var credited, loss int64
	for trial := range 20000 {
		unit := 10 * int64(1+rng.IntN(30))
		rule := bj107Rule{[]int64{300, 1200}[trial%2], true}
		r := bj107Sample(107, uint64(trial), unit, f.Available, rule)
		if r != bj107Sample(107, uint64(trial), unit, f.Available, rule) {
			t.Fatal("replay", trial)
		}
		held := int64(0)
		for range r.hands() + r.Doubles {
			d, err := b.reserve(f, held, unit, rule)
			bj107Check(t, err)
			f, err = fgb.Apply(f, d)
			bj107Check(t, err)
			held += unit
			if f.Held != opening.Held+held {
				t.Fatal("reserve", trial)
			}
		}
		var payment bj107Payment
		var err error
		b, payment, err = b.settle(1+int64(trial/100), 1000, held, r)
		bj107Check(t, err)
		f, err = fgb.Apply(f, payment.Delta)
		bj107Check(t, err)
		credited += payment.Credited
		loss += payment.Loss
		if f.Held != opening.Held || f.NetWorth() != opening.NetWorth()+credited-loss ||
			b.Profit > 1000 || payment.Face != payment.Credited+payment.Burn {
			t.Fatal(trial, f, b, payment)
		}
	}
}

// 意図的に全勝・全敗させる端点。行動予測ではない。無料だけで週上限に
// 届くには資格を再取得し続ける必要があり、他用途の損失は枠を戻さない。
func TestBlackjack107RefillStress(t *testing.T) {
	f, b := fgb.Balances{}, bj107Book{}
	var total int64
	for week := int64(1); week <= 52; week++ {
		for range 10 {
			for range 20 {
				_, err := b.reserve(f, 0, 0, bj107Standard)
				bj107Check(t, err)
				b, _, err = b.settle(week, 1000, 0, bj107Result{Wins: 1})
				bj107Check(t, err)
				if b.Count == 2 {
					var d fgb.Delta
					b, d, err = b.claim()
					bj107Check(t, err)
					f, err = fgb.Apply(f, d)
					bj107Check(t, err)
					total += d.Available
				}
			}
			if f.Available != 100 {
				t.Fatal("missing reward", f)
			}
			var err error
			f, err = fgb.Apply(f, fgb.Reserve(100))
			bj107Check(t, err)
			f, err = fgb.Apply(f, fgb.Forfeit(100))
			bj107Check(t, err)
		}
		for range 2 {
			_, err := b.reserve(f, 0, 0, bj107Standard)
			bj107Check(t, err)
			var paid bj107Payment
			b, paid, err = b.settle(week, 1000, 0, bj107Result{Wins: 1})
			bj107Check(t, err)
			if paid.Burn != 5 || b.Profit != 1000 || b.pending() != 0 {
				t.Fatal("burn restored", b)
			}
		}
	}
	if total != 52000 {
		t.Fatal(total)
	}
	f = fgb.Balances{Available: 1000}
	for range 10 {
		d, err := b.reserve(f, 0, 100, bj107Standard)
		bj107Check(t, err)
		f, err = fgb.Apply(f, d)
		bj107Check(t, err)
		var paid bj107Payment
		b, paid, err = b.settle(53, 1000, 100, bj107Result{Loss: 100})
		bj107Check(t, err)
		f, err = fgb.Apply(f, paid.Delta)
		bj107Check(t, err)
	}
	if f != (fgb.Balances{}) || b.Profit != -1000 || bj107Room(1000, b.Profit) != 2000 {
		t.Fatal(f, b)
	}
	for _, stake := range []int64{-10, 1, 15, 310, math.MaxInt64} {
		if _, err := b.reserve(fgb.Balances{Available: 1000}, 0, stake, bj107Standard); err == nil {
			t.Fatal("invalid stake", stake)
		}
	}
	_, paid, err := b.settle(53, 1000, 10, bj107Result{Principal: 10, Gain: 15})
	bj107Check(t, err)
	if _, err = fgb.Apply(fgb.Balances{Available: math.MaxInt64 - 10, Held: 10}, paid.Delta); err == nil {
		t.Fatal("overflow credit accepted")
	}
}
