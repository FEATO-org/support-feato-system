package usecase

import (
	"math/rand/v2"
	"testing"
)

// #107 の検証専用。52枚×6組を毎ラウンド取り直す。数値はランクで、
// 絵札は比較時だけ10とする。スートは役・分割資格に影響しない。
var bj107Deck = func() (cards [312]byte) {
	for i := range cards {
		cards[i] = byte(i%13 + 1)
	}
	return
}()

type bj107Hand struct {
	total int
	soft  bool
}

func (h *bj107Hand) add(c byte) {
	h.total += min(10, int(c))
	if c == 1 && h.total <= 11 {
		h.total += 10
		h.soft = true
	}
	if h.total > 21 && h.soft {
		h.total -= 10
		h.soft = false
	}
}

// 一手ずつの勝敗を金額に分解する。上限はこの順序では適用しない。
type bj107Result struct {
	Principal, Gain, Loss int64
	Wins, Pushes, Doubles int
	Split                 bool
}

type bj107Rule struct {
	MaxHeld int64
	Extras  bool
}

var bj107Standard = bj107Rule{300, true}

// 探索用の固定行動。カードを見る前に拘束可能な額を決める。追加を
// 拘束できなければ通常手。自動Standの検証では選択操作を行わない。
func bj107Play(draw func() byte, stake, cash int64, rule bj107Rule, stand bool) bj107Result {
	var dealer, player bj107Hand
	a, up, b, hole := draw(), draw(), draw(), draw()
	dealer.add(up)
	dealer.add(hole)
	player.add(a)
	player.add(b)
	var result bj107Result
	if dealer.total == 21 || player.total == 21 {
		switch {
		case player.total == dealer.total:
			result.Principal, result.Pushes = stake, 1
		case player.total == 21:
			result.Principal, result.Gain, result.Wins = stake, stake*3/2, 1
		default:
			result.Loss = stake
		}
		return result
	}
	canAdd := rule.Extras && !stand && stake > 0
	budget := min(cash, rule.MaxHeld) - stake
	hands := [2]bj107Hand{player}
	bets := [2]int64{stake, stake}
	n := 1
	// 同ランクの1分割まで。固定行動ではAと8のみ試す。分割Aは各1枚。
	if canAdd && budget >= stake && a == b && (a == 1 || a == 8) {
		n, result.Split = 2, true
		budget -= stake
	}
	for i := range n {
		h := &hands[i]
		if result.Split {
			*h = bj107Hand{}
			h.add(a)
			h.add(draw())
			if a == 1 {
				continue
			}
		}
		if canAdd && budget >= stake && !h.soft && (h.total == 10 || h.total == 11) {
			budget -= stake
			bets[i] += stake
			result.Doubles++
			h.add(draw())
			continue
		}
		for !stand && h.total < 17 {
			h.add(draw())
		}
	}
	for dealer.total < 17 {
		dealer.add(draw())
	}
	for i, h := range hands[:n] {
		switch {
		case h.total > 21 || dealer.total <= 21 && h.total < dealer.total:
			result.Loss += bets[i]
		case h.total == dealer.total:
			result.Principal += bets[i]
			result.Pushes++
		default:
			result.Wins++
			result.Principal += bets[i]
			result.Gain += bets[i]
		}
	}
	return result
}

// 同マスター・同日時・同利用者・同試行番号には同じ山。前の試行が
// 異なる枚数を消費しても対照群をずらさない。検証用PCGは本番利用不可。
func bj107Sample(seed, trial uint64, stake, cash int64, rule bj107Rule) bj107Result {
	rng := rand.New(rand.NewPCG(seed, trial))
	deck := bj107Deck
	i := 0
	return bj107Play(func() byte {
		// Fisher–Yates の使用する接頭辞だけを展開。剰余での抽選を避ける。
		j := i + rng.IntN(len(deck)-i)
		deck[i], deck[j] = deck[j], deck[i]
		i++
		return deck[i-1]
	}, stake, cash, rule, false)
}

func bj107Fixed(cards []byte, stake, cash int64, rule bj107Rule, stand bool) bj107Result {
	i := 0
	return bj107Play(func() byte {
		i++
		return cards[i-1]
	}, stake, cash, rule, stand)
}

func TestBlackjack107Hands(t *testing.T) {
	counts := [14]int{}
	for _, card := range bj107Deck {
		counts[card]++
	}
	for _, count := range counts[1:] {
		if count != 24 {
			t.Fatalf("invalid 6-deck population %v", counts)
		}
	}
	for _, c := range []struct {
		name        string
		cards       []byte
		stake, cash int64
		want        bj107Result
	}{
		{"双方ナチュラル", []byte{1, 12, 13, 1}, 10, 100, bj107Result{Principal: 10, Pushes: 1}},
		{"ナチュラル優先", []byte{11, 7, 1, 4}, 10, 100, bj107Result{Principal: 10, Gain: 15, Wins: 1}},
		{"ディーラー確認が分割より先", []byte{8, 1, 8, 13}, 100, 300, bj107Result{Loss: 100}},
		{"複数Aとソフト17", []byte{1, 1, 1, 6, 5}, 10, 10, bj107Result{Principal: 10, Pushes: 1}},
		{"Aを1に切替", []byte{1, 9, 5, 8, 6, 9}, 10, 10, bj107Result{Principal: 10, Gain: 10, Wins: 1}},
		{"双方バーストは負け", []byte{10, 10, 6, 6, 7, 8}, 50, 50, bj107Result{Loss: 50}},
		{"ダブルは1枚", []byte{5, 10, 6, 7, 2}, 100, 200, bj107Result{Loss: 200, Doubles: 1}},
		{"追加残高不足", []byte{5, 10, 6, 7, 2, 8}, 100, 190, bj107Result{Principal: 100, Gain: 100, Wins: 1}},
		{"分割Aの21は等倍", []byte{1, 10, 1, 7, 13, 2}, 100, 300, bj107Result{Principal: 100, Gain: 100, Loss: 100, Wins: 1, Split: true}},
		{"再分割なし", []byte{8, 10, 8, 8, 8, 4, 10}, 100, 200, bj107Result{Principal: 200, Gain: 100, Wins: 1, Pushes: 1, Split: true}},
		{"分割後ダブルが合算300まで", []byte{8, 10, 8, 7, 3, 10, 3, 10}, 100, 400, bj107Result{Principal: 300, Gain: 300, Wins: 2, Doubles: 1, Split: true}},
		{"無料は分割なし", []byte{8, 10, 8, 7, 5}, 0, 100, bj107Result{Wins: 1}},
		{"無料はダブルなし", []byte{5, 10, 6, 7, 2, 8}, 0, 100, bj107Result{Wins: 1}},
		{"無料ナチュラル", []byte{1, 7, 13, 4}, 0, 100, bj107Result{Wins: 1}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := bj107Fixed(c.cards, c.stake, c.cash, bj107Standard, false)
			if got != c.want {
				t.Fatalf("got %+v want %+v", got, c.want)
			}
		})
	}
}

func (r bj107Result) hands() int {
	if r.Split {
		return 2
	}
	return 1
}
