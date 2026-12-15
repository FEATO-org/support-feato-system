package usecase

import (
	"context"
	"math"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// 購入者・買い目を含まない通常券の読み取り境界。各行は競走×券種で一意。
type FRAReadSnapshot interface {
	FRAGuild() (string, error)
	FRAStandard(RacingPeriod) ([]FRARace, []FRAGroup, error)
	FRAPublicWeeks(RacingPeriod, int64, string) (map[string]time.Time, error)
}

type FRARace struct {
	ID        string
	Scheduled time.Time
	Division  int
	Refunded  bool
}

type FRAGroup struct {
	RaceID, Kind  string
	Tickets       int64
	Stake, Payout *big.Int
}

// Admin は導入先での Administrator 権限を照合した明示的な管理照会だけに設定する。
type FRARequest struct {
	GuildID, Period, Category string
	Admin                     bool
}

type FRAReport struct {
	AsOf                      time.Time
	Period                    RacingPeriod
	Total                     FRARow
	Markets, Divisions, Weeks []FRARow
}

type FRARow struct {
	Key       string
	Completed int64       // 通常の成立競走のみ。券種別の行では数えない。
	Amounts   *FRAAmounts // nil は非開示。0 とは区別する。
}

type FRAAmounts struct {
	Tickets       int64
	Sales, Payout big.Int
	Refunds       *big.Int // 一般向けでは常に nil
}

func (a FRAAmounts) Net() *big.Int { return new(big.Int).Sub(&a.Sales, &a.Payout) }

// 倍率計算や理論控除率とは別の実績。表示時にのみ小数第2位に丸める。
func (a FRAAmounts) Rates() (string, string) {
	if a.Sales.Sign() == 0 {
		return "N/A", "N/A"
	}
	rate := func(n *big.Int) string {
		return new(big.Rat).SetFrac(new(big.Int).Mul(n, big.NewInt(100)), &a.Sales).FloatString(2) + "%"
	}
	return rate(&a.Payout), rate(a.Net())
}

func fraPeriod(at time.Time, q FRARequest) (RacingPeriod, error) {
	if !snowflake(q.GuildID) || (q.Category != "all" && q.Category != "betting") || at.IsZero() {
		return RacingPeriod{}, ErrFinanceState
	}
	now := at.In(financeJST)
	week := racingWeekPeriod(now)
	switch q.Period {
	case "all":
		// 一般の通算は先週末で区切る。変動する今週分を差し引けないようにする。
		if !q.Admin {
			return RacingPeriod{To: week.From}, nil
		}
		return RacingPeriod{}, nil
	case "this-week":
		return week, nil
	case "last-week":
		return racingWeekPeriod(week.From.AddDate(0, 0, -7)), nil
	case "last-4-weeks":
		return RacingPeriod{From: week.From.AddDate(0, 0, -21), To: week.To}, nil
	case "month":
		start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, financeJST)
		return RacingPeriod{From: start, To: start.AddDate(0, 1, 0)}, nil
	case "year":
		start := time.Date(now.Year(), 1, 1, 0, 0, 0, 0, financeJST)
		return RacingPeriod{From: start, To: start.AddDate(1, 0, 0)}, nil
	default:
		return RacingPeriod{}, ErrFinanceState
	}
}

type fraRows map[string]*FRARow

func (m fraRows) row(key string) *FRARow {
	if m[key] == nil {
		m[key] = &FRARow{Key: key, Amounts: &FRAAmounts{Refunds: new(big.Int)}}
	}
	return m[key]
}

func (m fraRows) sorted() []FRARow {
	list := make([]FRARow, 0, len(m))
	for _, r := range m {
		list = append(list, *r)
	}
	slices.SortFunc(list, func(a, b FRARow) int { return strings.Compare(a.Key, b.Key) })
	return list
}

// 現在の発売設定と過去分の会計を分ける。後続券種も最終券の実績がある時だけ表示する。
var fraStandardKinds = []string{"win", "place", "quinella", "exacta", "wide", "trio", "trifecta"}

type fraBook struct {
	total                     FRARow
	weeks, markets, divisions fraRows
}

func (b *fraBook) record(at time.Time, division string, g FRAGroup, refund bool) error {
	if g.Tickets < 1 || g.Stake == nil || g.Stake.Sign() <= 0 || g.Payout == nil || g.Payout.Sign() < 0 ||
		(refund && g.Payout.Cmp(g.Stake) != 0) {
		return ErrFinanceInvariant
	}
	week := racing.WeekStart(at).Format(financeDate)
	for _, row := range []*FRARow{&b.total, b.weeks.row(week), b.markets.row(g.Kind), b.divisions.row(division)} {
		a := row.Amounts
		if refund {
			a.Refunds.Add(a.Refunds, g.Payout)
			continue
		}
		if a.Tickets > math.MaxInt64-g.Tickets {
			return ErrFinanceInvariant
		}
		a.Tickets += g.Tickets
		a.Sales.Add(&a.Sales, g.Stake)
		a.Payout.Add(&a.Payout, g.Payout)
	}
	return nil
}

func fraContains(p RacingPeriod, at time.Time) bool {
	return !at.IsZero() && !at.Before(p.From) && (p.To.IsZero() || at.Before(p.To))
}

func (b *fraBook) standard(tx RacingReadSnapshot, p RacingPeriod) error {
	races, groups, err := tx.FRAStandard(p)
	if err != nil {
		return err
	}
	byID := make(map[string]FRARace, len(races))
	div := []string{"", "DIV.1", "DIV.2"}
	for _, r := range races {
		week, _, err := splitFinanceRaceID(r.ID)
		if err != nil || !fraContains(p, r.Scheduled) || week != racing.WeekStart(r.Scheduled).Format(financeDate) ||
			byID[r.ID].ID != "" || r.Division < 0 || r.Division > 2 || (!r.Refunded && r.Division == 0) {
			return ErrFinanceInvariant
		}
		byID[r.ID] = r
		w := b.weeks.row(week)
		if !r.Refunded {
			b.total.Completed++
			b.divisions.row(div[r.Division]).Completed++
			w.Completed++
		}
	}
	seen := make(map[[2]string]bool, len(groups))
	for _, g := range groups {
		r := byID[g.RaceID]
		key := [2]string{g.RaceID, g.Kind}
		// 未発売中止は区分が空でもよいが、返還券があるなら発売時の区分が必要。
		if r.Division == 0 || !slices.Contains(fraStandardKinds, g.Kind) || seen[key] {
			return ErrFinanceInvariant
		}
		seen[key] = true
		if err := b.record(r.Scheduled, div[r.Division], g, r.Refunded); err != nil {
			return err
		}
	}
	return nil
}

func (b *fraBook) win5(tx RacingReadSnapshot, p RacingPeriod) error {
	// 脚や通常券のIDとは突合しない。1開催1人1点の検証済み最終券だけを1度足す。
	seen := map[int64]bool{}
	return tx.WalkWin5Tickets(p, "", func(t Win5FinalTicket) error {
		if t.ID <= 0 || seen[t.ID] || !fraContains(p, t.FinalSlot) || t.EventID != Win5ID(racing.WeekStart(t.FinalSlot).Format(financeDate)) ||
			(t.Status != TicketWon && t.Status != TicketLost && t.Status != TicketRefunded) ||
			(t.Status == TicketWon && t.Payout == 0) || (t.Status == TicketLost && t.Payout != 0) {
			return ErrFinanceInvariant
		}
		seen[t.ID] = true
		return b.record(t.FinalSlot, "WIN5", FRAGroup{Kind: "win5", Tickets: 1, Stake: big.NewInt(t.Stake), Payout: big.NewInt(t.Payout)}, t.Status == TicketRefunded)
	})
}

// どの期間でも開示単位は週次精算済みの丸1週だけ。非開示週を含む合計や、
// 合計から逆算できる内訳・返還・率の一部だけを残さない。
func (out *FRAReport) protect(tx RacingReadSnapshot) error {
	p := out.Period
	seals, err := tx.FRAPublicWeeks(p, minPublicFGB, financeFingerprint("weekly settlement"))
	if err != nil {
		return err
	}
	showTotal := len(out.Weeks) > 0 && !p.To.After(out.AsOf)
	for i := range out.Weeks {
		row := &out.Weeks[i]
		start, err := financeWeek(row.Key)
		if err != nil {
			return ErrFinanceInvariant
		}
		end := start.AddDate(0, 0, 7)
		seal := seals[row.Key]
		if start.Before(p.From) || end.After(p.To) || end.After(out.AsOf) ||
			seal.Before(start) || !seal.Before(end) {
			row.Amounts = nil
			showTotal = false
		} else {
			row.Amounts.Refunds = nil
		}
	}
	if !showTotal {
		out.Total.Amounts = nil
	} else {
		out.Total.Amounts.Refunds = nil
	}
	return nil
}

func (s *RacingRead) FRAReport(ctx context.Context, q FRARequest) (FRAReport, error) {
	var out FRAReport
	err := s.store.View(ctx, func(tx RacingReadSnapshot) error {
		out.AsOf = tx.Now()
		p, err := fraPeriod(out.AsOf, q)
		if err != nil {
			return err
		}
		guild, err := tx.FRAGuild()
		if err != nil {
			return err
		}
		if guild != q.GuildID {
			return ErrFinanceState
		}
		b := fraBook{total: FRARow{Amounts: &FRAAmounts{Refunds: new(big.Int)}}, weeks: fraRows{}, markets: fraRows{}, divisions: fraRows{}}
		if err := b.standard(tx, p); err != nil {
			return err
		}
		if err := b.win5(tx, p); err != nil {
			return err
		}
		out.Period, out.Total, out.Weeks = p, b.total, b.weeks.sorted()
		slices.Reverse(out.Weeks)
		if !q.Admin {
			return out.protect(tx)
		}
		for _, kind := range append(slices.Clone(fraStandardKinds), "win5") {
			if row := b.markets[kind]; row != nil {
				out.Markets = append(out.Markets, *row)
			}
		}
		out.Divisions = b.divisions.sorted()
		return nil
	})
	if err != nil {
		return FRAReport{}, err
	}
	return out, nil
}
