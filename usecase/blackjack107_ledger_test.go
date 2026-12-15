package usecase

import (
	"errors"
	"math"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
)

var bj107Invalid = errors.New("invalid #107 experiment transaction")

// 個人ごとの比較用状態。未払はFGBのHeldでも債務控除でもない。
// 二勝の各確定週と有効額を保存し、後日請求しても週利益を動かさない。
type bj107Award struct{ Week, Amount int64 }
type bj107Book struct {
	Week, Limit, Profit int64
	Count               int
	Awards              [2]bj107Award
}

func (b bj107Book) pending() int64 {
	return b.Awards[0].Amount + b.Awards[1].Amount
}

func bj107Week(at time.Time) int64 {
	jst := at.In(time.FixedZone("JST", 9*3600))
	monday := jst.AddDate(0, 0, -(int(jst.Weekday())+6)%7)
	return time.Date(monday.Year(), monday.Month(), monday.Day(), 0, 0, 0, 0, jst.Location()).Unix()
}

// 現行競馬の倍率や購入上限は流用しない。追加拘束も同じ残高検査。
// 成功した場合だけ呼出側で予約を記帳し、当該ラウンドに関連付ける。
func (b bj107Book) reserve(f fgb.Balances, held, extra int64, rule bj107Rule) (fgb.Delta, error) {
	if _, err := fgb.Apply(f, fgb.Delta{}); err != nil {
		return fgb.Delta{}, err
	}
	if held < 0 || held > f.Held || held%10 != 0 || extra < 0 || extra > 300 || extra%10 != 0 ||
		(rule.MaxHeld != 300 && rule.MaxHeld != 1200) || held > rule.MaxHeld-extra {
		return fgb.Delta{}, bj107Invalid
	}
	if extra == 0 {
		if held != 0 || f.Available+f.Held > 100 || b.Count >= 2 {
			return fgb.Delta{}, bj107Invalid
		}
		return fgb.Delta{}, nil
	}
	if extra > f.Available {
		return fgb.Delta{}, ErrInsufficientFunds
	}
	return fgb.Reserve(extra), nil
}

// 上限差がint64より広いときも受取額の比較には十分な値で飽和。
// P-L の表現不能は承認せず、ラウンド全体をロールバックする。
func bj107Room(limit, p int64) int64 {
	if p >= limit {
		return 0
	}
	if p < 0 && limit > math.MaxInt64+p {
		return math.MaxInt64
	}
	return limit - p
}

type bj107Payment struct {
	Week, Limit, Principal, Face, Loss, Credited, Burn int64
	Delta                                              fgb.Delta
}

func (b bj107Book) settle(week, limit, held int64, r bj107Result) (bj107Book, bj107Payment, error) {
	var out bj107Payment
	if week <= 0 || week < b.Week || limit < 0 || b.Profit > b.Limit || b.Limit < 0 ||
		held < 0 || held > 1200 || held%10 != 0 || r.Principal < 0 || r.Principal > held ||
		r.Loss != held-r.Principal || r.Gain < 0 || r.Gain > r.Principal*3/2 ||
		held == 0 && (b.Count < 0 || b.Count >= 2 || r.Split || r.Doubles != 0 || r.Wins < 0 || r.Wins > 1) {
		return b, out, bj107Invalid
	}
	if week == b.Week && b.Limit != limit {
		return b, out, bj107Invalid
	}
	if week > b.Week {
		b.Week, b.Limit, b.Profit = week, limit, 0
	}
	if b.Profit < math.MinInt64+r.Loss {
		return b, out, bj107Invalid
	}
	gain := r.Gain
	if held == 0 && r.Wins == 1 {
		gain = 5
	}
	// 分割では全損失を先に差し引き、全利益に対して一度だけ余地を使う。
	afterLoss := b.Profit - r.Loss
	paid := min(gain, bj107Room(limit, afterLoss))
	b.Profit = afterLoss + paid
	out = bj107Payment{Week: week, Limit: limit, Principal: r.Principal, Face: gain, Loss: r.Loss, Credited: paid, Burn: gain - paid}
	if held != 0 {
		out.Delta = fgb.Delta{Available: r.Principal + paid, Held: -held}
	} else if gain > 0 {
		b.Awards[b.Count] = bj107Award{week, paid}
		b.Count++
		// 二勝とも全額消滅なら未払請求を作らない。枠は復活しない。
		if b.Count == 2 && b.pending() == 0 {
			b.Count, b.Awards = 0, [2]bj107Award{}
		}
	}
	return b, out, nil
}

func (b bj107Book) claim() (bj107Book, fgb.Delta, error) {
	if b.Count != 2 {
		return b, fgb.Delta{}, bj107Invalid
	}
	for _, award := range b.Awards {
		if award.Week <= 0 || award.Week > b.Week || award.Amount < 0 || award.Amount > 5 {
			return b, fgb.Delta{}, bj107Invalid
		}
	}
	// 例外候補：額面10の二勝がそろった場合だけ、超過控除後1〜9も全額払出。
	d := fgb.Delta{Available: b.pending()}
	b.Count, b.Awards = 0, [2]bj107Award{}
	return b, d, nil
}
