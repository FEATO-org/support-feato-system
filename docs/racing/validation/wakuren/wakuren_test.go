// 枠連の設計検証専用。番組・発売設定・金融処理には接続しない。
package wakuren

import (
	"math"
	"testing"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

type framePair [2]int

func key(a, b int) framePair { return framePair{min(a, b), max(a, b)} }

// 馬番順の枠番から、確定出走表の馬ID→枠番の対応を作る。
type draw map[int]int

func horseID(i int) int { return 100 - 3*i }

func freeze(frames []int) draw {
	d := draw{}
	for i, f := range frames {
		d[horseID(i)] = f
	}
	return d
}

func (d draw) winner(first, second int) (framePair, bool) {
	a, okA := d[first]
	b, okB := d[second]
	return key(a, b), first != second && okA && okB
}

func check(t *testing.T, got, want float64) {
	t.Helper()
	if math.IsNaN(got) || math.Abs(got-want) > 1e-12 {
		t.Fatalf("got %.15g, want %.15g", got, want)
	}
}

// 順序付きの全事象を1回ずつ枠に射影。合法性は別に枠別頭数から検査する。
func project(t *testing.T, frames []int, outcomes []racing.RankOutcome) map[framePair]float64 {
	t.Helper()
	d := freeze(frames)
	p := map[framePair]float64{}
	for _, o := range outcomes {
		k, ok := d.winner(o.Horses[0], o.Horses[1])
		if !ok || o.Probability <= 0 {
			t.Fatalf("invalid outcome: %+v", o)
		}
		p[k] += o.Probability
	}
	var count [9]int
	for _, f := range frames {
		count[f]++
	}
	var sum float64
	for a := 1; a <= 8; a++ {
		for b := a; b <= 8; b++ {
			legal := count[a] > 0 && count[b] > 0 && (a != b || count[a] >= 2)
			prob, exists := p[key(b, a)]
			if exists != legal || key(b, a) != (framePair{a, b}) {
				t.Fatalf("frames %v: invalid selection %d-%d", frames, b, a)
			}
			sum += prob
		}
	}
	check(t, sum, 1)
	return p
}

func TestOneHorsePerFrameEqualsQuinella(t *testing.T) {
	for n := 4; n <= 8; n++ {
		var frames []int
		var entries []racing.OddsEntry
		for i := range n {
			frames = append(frames, i+1)
			entries = append(entries, racing.OddsEntry{HorseID: horseID(i), Rating: float64(40 + i*i)})
		}
		d, err := racing.NewDepthRankDistribution(entries, [3]float64{8.5, 6.5, 7.5})
		if err != nil {
			t.Fatal(err)
		}
		p := project(t, frames, d.Second)
		t.Logf("%d頭: 馬連との照合 %d組", n, len(p))
		for i := range n {
			for j := i + 1; j < n; j++ {
				q, err := d.Probability(racing.TicketQuinella, []int{horseID(i), horseID(j)}, 0)
				if err != nil {
					t.Fatal(err)
				}
				check(t, p[key(i+1, j+1)], q)
			}
		}
	}
}

// 9頭以上は現行の順位計算の対象外。全段で同じ正の重みを使う合成PLのみ。
func synthetic(t *testing.T, frames []int, weight8 float64) map[framePair]float64 {
	weights := make([]float64, len(frames))
	var total float64
	for i, f := range frames {
		weights[i] = 1
		if f == 8 {
			weights[i] = weight8
		}
		total += weights[i]
	}
	var outcomes []racing.RankOutcome
	for i, a := range weights {
		for j, b := range weights {
			if i != j {
				outcomes = append(outcomes, racing.RankOutcome{
					Horses:      [3]int{horseID(i), horseID(j)},
					Probability: a / total * b / (total - a),
				})
			}
		}
	}
	return project(t, frames, outcomes)
}

func TestSharedFrames(t *testing.T) {
	for _, frames := range [][]int{
		{1, 2, 3, 4, 5, 6, 7, 8, 8},
		{1, 2, 3, 4, 5, 6, 7, 7, 8, 8},
		{1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6, 7, 7, 8, 8, 8},
	} {
		p := synthetic(t, frames, 1)
		n := len(frames)
		for k, prob := range p {
			// 独立に順不同の馬連ペアを列挙し、ゾロ目の二重計上を検出する。
			pairs := 0
			for i, a := range frames {
				for _, b := range frames[i+1:] {
					if a == k[0] && b == k[1] || b == k[0] && a == k[1] {
						pairs++
					}
				}
			}
			check(t, prob, float64(pairs)/float64(n*(n-1)/2))
		}
		t.Logf("%d頭: %d点、7-8=%.9f、8-8=%.9f", n, len(p), p[key(7, 8)], p[key(8, 8)])
	}
}

const capTenths = 2000

func price(t *testing.T, prob float64, want int) int {
	t.Helper()
	got, err := racing.PriceTenths(prob, .925, 11, capTenths)
	if err != nil || got != want {
		t.Fatalf("price(%g)=%d, %v; want %d", prob, got, err, want)
	}
	return got
}

func TestFrozenPriceAndPayout(t *testing.T) {
	frames := []int{1, 2, 3, 4, 5, 6, 7, 8, 8}
	d := freeze(frames)
	p := synthetic(t, frames, 1)
	for _, invalid := range []framePair{{1, 1}, {0, 8}, {8, 9}} {
		if _, ok := p[invalid]; ok {
			t.Fatalf("accepted %v", invalid)
		}
	}
	if _, ok := d.winner(horseID(7), horseID(7)); ok {
		t.Fatal("duplicated horse")
	}
	if _, ok := d.winner(horseID(7), 999); ok {
		t.Fatal("unknown horse")
	}
	frozen := map[framePair]int{
		key(8, 1): price(t, p[key(1, 8)], 166),
		key(8, 8): price(t, p[key(8, 8)], 333),
	}
	for _, tc := range []struct {
		first, second int
		want          int64
	}{
		{1, 8, 166}, {9, 1, 166}, {9, 8, 333}, {8, 9, 333}, {1, 7, 0},
	} {
		win, ok := d.winner(horseID(tc.first-1), horseID(tc.second-1))
		if !ok {
			t.Fatal(tc)
		}
		var payout int64
		if odds, hit := frozen[win]; hit {
			var err error
			payout, err = fgb.StandardPayout(10, odds, capTenths)
			if err != nil {
				t.Fatal(err)
			}
		}
		if payout != tc.want {
			t.Fatalf("finish %+v: got %d", tc, payout)
		}
	}
}

func TestConcentratedPair(t *testing.T) {
	concentrated := synthetic(t, []int{1, 2, 3, 4, 5, 6, 7, 8, 8}, 1000)
	check(t, concentrated[key(8, 8)], 2e6/(2007*1007))
	check(t, concentrated[key(1, 2)], 2.0/(2007*2006))
	price(t, concentrated[key(8, 8)], 11)
	price(t, concentrated[key(1, 2)], capTenths)
}
