package usecase

import (
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// #98 専用。通常ビルドから隔離し、現金・債務・拘束の更新は全て P3 の口座と
// fgb.Apply を経由する。所有期間と請求は集計用。永続化・排他の代用ではない。
type ownerCase struct {
	Name, Market, Pricing    string
	Accounts, Scale          int
	Fee, Cut, Buffer         int64
	Bonus, Limit, Specialist bool
}

type ownerFlow struct {
	Buy, Sell, Prize, Billed, Paid, Bonus int64
}

func (f ownerFlow) minus(g ownerFlow) ownerFlow {
	return ownerFlow{f.Buy - g.Buy, f.Sell - g.Sell, f.Prize - g.Prize, f.Billed - g.Billed, f.Paid - g.Paid, f.Bonus - g.Bonus}
}
func (f ownerFlow) net() int64 { return f.Sell - f.Buy + f.Prize - f.Paid }

type ownerStats struct {
	ownerFlow
	Policy                                            string
	Target, Count, MaxCount, Purchases, Sales, Forced int
	Attempts, NoStock, NoCash, PastDue, LateWeeks     int
	Active, Low, High, OwnedWeeks                     int
	Due, Liquidation                                  int64
}

type ownerPlayer struct {
	ownerStats
	seen                        [41]bool // 1..40。売却しても同一週の印は残す。
	old, priorProfit, priorLoan int64
	prefer                      int
}

type ownerLot struct {
	uid, revision, acquiredWeek int
	basis, price, income        int64
	locked                      bool
}

type ownerBook struct {
	rules   ownerCase
	model   *p3Economy
	stock   [41]ownerLot
	players []ownerPlayer
	week    int
	closed  bool
	order   *rand.Rand
	cash    ownerFlow
	issued  int
}

var errOwnerOffer = errors.New("owner study: rejected offer")

func newOwnerBook(seed int64, c ownerCase) (*ownerBook, error) {
	e, err := newP3Economy(seed)
	if err != nil {
		return nil, err
	}
	if c.Accounts == 8 {
		// 既存7戦略各1人＋無作為50をもう1人。母集団を削ってから乱数を開始する。
		small := make([]p3Agent, 0, 8)
		for _, i := range []int{0, 20, 35, 50, 65, 80, 90, 19} {
			small = append(small, e.agents[i])
		}
		e.agents = small
		e.ledgerEntries = 8
	}
	b := &ownerBook{rules: c, model: e, players: make([]ownerPlayer, len(e.agents)), order: rand.New(rand.NewSource(seed ^ 980101))}
	for i := range e.agents {
		a := &e.agents[i]
		a.ID = i + 1
		if c.Limit && a.Strategy == "random_300" {
			a.Strategy = "random_limit"
		}
		if c.Specialist {
			a.Strategy = "specialist"
		}
	}
	// 100人のうち25人、少人数は8人全員が購入を希望。資産や競走結果は使わない。
	for j, i := range b.order.Perm(c.Accounts) {
		if c.Pricing == "off" || j >= 25 {
			break
		}
		p := &b.players[i]
		p.Target = []int{1, 3, 5, 1, 3, 1, 1, 3}[j%8]
		p.Policy = []string{"top", "top", "top", "random", "random", "short", "bottom", "swap"}[j%8]
	}
	return b, nil
}

func (b *ownerBook) bill(uid, h int) {
	p := &b.players[uid-1]
	if !p.seen[h] {
		p.seen[h] = true
		p.Billed += b.rules.Fee
		b.cash.Billed += b.rules.Fee
		p.Due += b.rules.Fee
		p.OwnedWeeks++
	}
}

// JST週初に保有中の全馬と、週途中の購入で同じキーを通す。週を飛ばせない。
func (b *ownerBook) begin(week int) error {
	if week != b.week+1 || b.week > 0 && !b.closed {
		return fmt.Errorf("owner study: weekly barrier")
	}
	b.week, b.closed = week, false
	for i := range b.players {
		p := &b.players[i]
		p.old = p.Due
		p.seen = [41]bool{}
	}
	for h, l := range b.stock {
		if l.uid != 0 {
			b.bill(l.uid, h)
		}
	}
	return nil
}

func (b *ownerBook) affordable(uid, h int) bool {
	a, p := &b.model.agents[uid-1], &b.players[uid-1]
	free := a.Balance.Available - a.Balance.Debt
	if !a.joined || p.old > 0 || free < p.Due {
		return false
	}
	free -= p.Due
	if !p.seen[h] {
		free -= b.rules.Fee
	}
	return free >= b.stock[h].price
}

func (b *ownerBook) buy(uid, h, revision int, price int64) error {
	l, p := &b.stock[h], &b.players[uid-1]
	if b.closed || b.week == 0 || l.locked || l.uid != 0 || p.Count >= 5 || l.revision != revision || price != l.price || price <= 0 || !b.affordable(uid, h) {
		return errOwnerOffer
	}
	if err := b.model.apply(&b.model.agents[uid-1], fgb.Delta{Available: -price}); err != nil {
		return err
	}
	b.issued++
	*l = ownerLot{uid: uid, revision: b.issued, acquiredWeek: b.week, basis: price, price: price}
	b.bill(uid, h)
	p.Count++
	p.MaxCount = max(p.MaxCount, p.Count)
	p.Purchases++
	p.Buy += price
	b.cash.Buy += price
	return nil
}

func (b *ownerBook) proceeds(h int) int64 {
	l := b.stock[h]
	n, k := min(l.basis, l.price), 100-b.rules.Cut
	// 正の整数同士の切り捨て。n が int64 上限でも n*k を作らない。
	return n/100*k + n%100*k/100
}

func (b *ownerBook) collect(uid int, limit int64) error {
	p := &b.players[uid-1]
	n := min(limit, p.Due)
	if n == 0 {
		return nil
	}
	if err := b.model.apply(&b.model.agents[uid-1], fgb.Delta{Available: -n}); err != nil {
		return err
	}
	p.Due -= n
	p.old = max(0, p.old-n)
	p.Paid += n
	b.cash.Paid += n
	return nil
}

func (b *ownerBook) sell(uid, h, revision int, proceeds int64, forced bool) error {
	p, l := &b.players[uid-1], &b.stock[h]
	if b.closed || l.locked || l.uid != uid || l.revision != revision || proceeds != b.proceeds(h) {
		return errOwnerOffer
	}
	if err := b.model.apply(&b.model.agents[uid-1], fgb.Delta{Available: proceeds}); err != nil {
		return err
	}
	b.issued++
	*l = ownerLot{revision: b.issued, price: l.price}
	p.Count--
	p.Sales++
	if forced {
		p.Forced++
	}
	p.Sell += proceeds
	b.cash.Sell += proceeds
	return b.collect(uid, proceeds)
}

// 猶予経過分が残れば指定馬、次に古い取得IDから必要頭数だけ。締切中の馬を
// 無断で別の馬に差し替えず、解除後の回収に残す。全頭を売っても請求は消さない。
func (b *ownerBook) recover(uid int) error {
	p := &b.players[uid-1]
	if err := b.collect(uid, b.model.agents[uid-1].Balance.Available); err != nil {
		return err
	}
	for p.old > 0 && p.Count > 0 {
		h := 0
		for id, l := range b.stock {
			if l.uid == uid && (h == 0 || l.revision < b.stock[h].revision) {
				h = id
			}
		}
		if b.stock[p.prefer].uid == uid {
			h = p.prefer
		}
		if b.stock[h].locked {
			break
		}
		if err := b.sell(uid, h, b.stock[h].revision, b.proceeds(h), true); err != nil {
			return err
		}
	}
	return nil
}

type ownerStart struct {
	race                racing.Race
	recipients, periods [41]int
	scale               int
	paid                bool
}

// 予定締切後は、実発走を待つ間も対象馬をロックする。長期再生は定時のため
// 売買を枠間でだけ行い、遅延・中止の時刻境界は別の短い試験にする。
func (b *ownerBook) cutoff(r racing.Race, now time.Time, resolved bool) {
	for _, e := range r.Entries {
		b.stock[e.HorseID].locked = !resolved && !now.Before(r.Start.Add(-5*time.Minute))
	}
}

func (b *ownerBook) start(r racing.Race) ownerStart {
	s := ownerStart{race: r, scale: b.rules.Scale}
	for _, e := range r.Entries {
		s.recipients[e.HorseID] = b.stock[e.HorseID].uid
		s.periods[e.HorseID] = b.stock[e.HorseID].revision
	}
	return s
}

// 開催DIVと実在する着順に限る。受領者・倍率は発走時のまま。金額の検算は
// #106 の表とは別に fixture を置く。中止・無効は確定着順を渡さない。
func (b *ownerBook) settle(s *ownerStart, finish []racing.EngineFinish) error {
	if s.paid || s.race.Cancelled {
		s.paid = true
		return nil
	}
	if s.race.Division < 1 || s.race.Division > 2 || !slices.Contains([]string{"", "G1", "G2", "G3"}, s.race.Grade) || s.race.Division == 2 && (s.race.Grade == "G1" || s.race.Grade == "G2") {
		return fmt.Errorf("invalid grade")
	}
	if len(finish) != len(s.race.Entries) || len(finish) < 4 || len(finish) > 8 {
		return fmt.Errorf("invalid finish")
	}
	var expected [41]bool
	for _, e := range s.race.Entries {
		if e.HorseID < 1 || e.HorseID > 40 || expected[e.HorseID] {
			return fmt.Errorf("invalid entrant")
		}
		expected[e.HorseID] = true
	}
	for i, f := range finish {
		if f.HorseID < 1 || f.HorseID > 40 || f.Rank != i+1 || !expected[f.HorseID] {
			return fmt.Errorf("invalid finish order")
		}
		expected[f.HorseID] = false
	}
	for _, f := range finish[:min(5, len(finish))] {
		h := f.HorseID
		uid := s.recipients[h]
		if uid == 0 {
			continue
		}
		prize := int64(profilePrizes(s.race, f.Rank)[s.scale])
		if err := b.model.apply(&b.model.agents[uid-1], fgb.Delta{Available: prize}); err != nil {
			return err
		}
		b.players[uid-1].Prize += prize
		b.cash.Prize += prize
		if b.stock[h].revision == s.periods[h] {
			b.stock[h].income += prize
		}
	}
	s.paid = true
	return nil
}

func ownerBonus(profit int64) int64 {
	if profit >= 5000 {
		return 1500
	}
	if profit >= 1000 {
		return 500
	}
	return 0
}

// replayRace は日次・券・離脱を処理し、週末だけここへ移す。#75 の対象は
// 活動口座の当週成立券のみ。専業・離脱中も維持費は発生し、FGB活動は延長しない。
func (b *ownerBook) closeWeek(at time.Time) error {
	if b.closed {
		return nil
	}
	if b.week != b.model.weeksDone+1 {
		return fmt.Errorf("unexpected week")
	}
	for i := range b.players {
		p, a := &b.players[i], &b.model.agents[i]
		active := fgb.Active(a.joined, a.opened, a.LastPurchase, at)
		profit := a.Payout - a.Stake
		if active {
			p.Active++
			amount := ownerBonus(profit - p.priorProfit)
			if amount == 500 {
				p.Low++
			}
			if amount == 1500 {
				p.High++
			}
			if b.rules.Bonus && amount > 0 {
				if err := b.model.apply(a, fgb.Delta{Available: amount}); err != nil {
					return err
				}
				p.Bonus += amount
				b.cash.Bonus += amount
			}
		}
		p.priorProfit = profit
		if err := b.recover(i + 1); err != nil {
			return err
		}
		if p.Due > 0 {
			p.LateWeeks++
		}
		if active {
			d := fgb.Repay(a.Balance)
			if d.Debt != 0 {
				if err := b.model.apply(a, d); err != nil {
					return err
				}
			}
			a.Repayment -= d.Debt
			if a.hasSettlement && a.lastSettlementWeek != b.week-2 {
				a.Role.Consecutive = 0
			}
			role, err := a.Role.Weekly(a.Balance.Debt)
			if err != nil {
				return err
			}
			a.Role = role
			a.lastSettlementWeek, a.hasSettlement = b.week-1, true
		}
		// 貸借・馬券・馬主・報奨を別々に再集計。いずれも破れれば実験を打ち切る。
		if a.Balance.Held != 0 || a.Balance.NetWorth() != fgb.InitialGrant().Available+profit+p.net()+p.Bonus ||
			a.Balance.Debt != a.Loan-a.Repayment || a.Loan-p.priorLoan > 700 || p.Due != p.Billed-p.Paid ||
			p.Count < 0 || p.Count > 5 || p.Count != p.Purchases-p.Sales || p.Billed != int64(p.OwnedWeeks)*b.rules.Fee {
			return fmt.Errorf("owner study: cash, credit or fee mismatch: week %d player %d", b.week, i+1)
		}
		p.priorLoan = a.Loan
	}
	b.model.weeksDone++
	b.closed = true
	return nil
}

// 購入には過去の公開着順とID、提示価格しか渡さない。負けた馬の交換時も
// 保有中の累積受取だけで判定。無作為の乱数と競合順は馬券・レースから分離する。
func (b *ownerBook) trade(ranked []int) error {
	for _, i := range b.order.Perm(len(b.players)) {
		uid, p := i+1, &b.players[i]
		if p.Target == 0 || !b.model.agents[i].joined {
			continue
		}
		if p.Policy == "swap" {
			for h, l := range b.stock {
				if l.uid == uid && b.week-l.acquiredWeek >= 4 && l.income < int64(b.week-l.acquiredWeek)*b.rules.Fee {
					if err := b.sell(uid, h, l.revision, b.proceeds(h), false); err != nil {
						return err
					}
				}
			}
		}
		if p.Count >= p.Target {
			continue
		}
		p.Attempts++
		if p.old > 0 {
			p.PastDue++
			continue
		}
		order := ranked
		switch p.Policy {
		case "bottom":
			order = slices.Clone(ranked)
			slices.Reverse(order)
		case "random":
			order = slices.Clone(ranked)
			// 参加者・週ごとの独立した候補順。売買可否で次の競合順は変わらない。
			r := rand.New(rand.NewSource(b.model.seed ^ int64(980200+b.week*101+uid)))
			r.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
		}
		available := false
		purchased := false
		for _, h := range order {
			l := b.stock[h]
			if l.uid != 0 || l.locked || p.Policy == "swap" && p.seen[h] {
				continue
			}
			available = true
			if !b.affordable(uid, h) {
				continue
			}
			// 任意の資金バッファは買い手の見送りだけ。馬券コントラクトを変更しない。
			balance := b.model.agents[i].Balance
			if balance.Available-balance.Debt-p.Due-l.price-b.rules.Fee < b.rules.Buffer {
				continue
			}
			if err := b.buy(uid, h, l.revision, l.price); err != nil {
				return err
			}
			purchased = true
			break
		}
		if !available {
			p.NoStock++
		} else if !purchased {
			p.NoCash++
		}
	}
	return nil
}

func (b *ownerBook) divestShort() error {
	for h, l := range b.stock {
		if l.uid != 0 && b.players[l.uid-1].Policy == "short" {
			if err := b.sell(l.uid, h, l.revision, b.proceeds(h), false); err != nil {
				return err
			}
		}
	}
	return nil
}
