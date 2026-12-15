package infrastructure

import (
	"math"
	"math/big"
	"strings"
	"time"

	"github.com/FEATO-org/support-feato-system/db/sqlc"
	"github.com/FEATO-org/support-feato-system/usecase"
)

// コマンド登録先だけでなく集計と同じ読み取り専用取引で導入先を再確認する。
func (t *racingFinanceTx) FRAGuild() (string, error) {
	settings, err := loadRacingSettings(t.ctx, t.tx)
	return settings.GuildID, err
}

func fraBounds(p usecase.RacingPeriod) (int64, int64) {
	end := financeMicros(p.To)
	if p.To.IsZero() {
		end = math.MaxInt64
	}
	return financeMicros(p.From), end
}

func fraInteger(v any) *big.Int {
	var text string
	switch x := v.(type) {
	case []byte:
		text = string(x)
	case string:
		text = x
	}
	n, _ := new(big.Int).SetString(text, 10)
	return n
}

func (t *racingFinanceTx) FRAStandard(p usecase.RacingPeriod) ([]usecase.FRARace, []usecase.FRAGroup, error) {
	from, to := fraBounds(p)
	q := sqlc.New(t.tx)
	races, err := q.FRASettledRaces(t.ctx, sqlc.FRASettledRacesParams{ScheduledUs: from, ScheduledUs_2: to})
	if err != nil {
		return nil, nil, err
	}
	rows := make([]usecase.FRARace, 0, len(races))
	for _, r := range races {
		if r.Proven != 1 || r.SettledUs <= 0 || r.Division < 0 || r.Division > 2 {
			return nil, nil, usecase.ErrFinanceInvariant
		}
		rows = append(rows, usecase.FRARace{ID: r.ID, Scheduled: financeTime(r.ScheduledUs), Division: int(r.Division), Refunded: r.State == string(usecase.Refunded)})
	}
	sums, err := q.FRAStandardTotals(t.ctx, sqlc.FRAStandardTotalsParams{ScheduledUs: from, ScheduledUs_2: to})
	if err != nil {
		return nil, nil, err
	}
	groups := make([]usecase.FRAGroup, 0, len(sums))
	for _, g := range sums {
		// 最終券が同一買い目に二重に残る、または結果ID・状態が不整合なら部分合計を返さない。
		if g.Tickets != g.Selections || g.Tickets != g.Matched {
			return nil, nil, usecase.ErrFinanceInvariant
		}
		groups = append(groups, usecase.FRAGroup{RaceID: g.RaceID, Kind: g.TicketKind, Tickets: g.Tickets, Stake: fraInteger(g.StakeSum), Payout: fraInteger(g.PayoutSum)})
	}
	return rows, groups, nil
}

func (t *racingFinanceTx) FRAPublicWeeks(p usecase.RacingPeriod, minBuyers int64, fingerprint string) (map[string]time.Time, error) {
	from, to := fraBounds(p)
	rows, err := sqlc.New(t.tx).FRAPublicWeeks(t.ctx, sqlc.FRAPublicWeeksParams{
		ScheduledUs: from, ScheduledUs_2: to, FinalUs: from, FinalUs_2: to, MinBuyers: minBuyers, Fingerprint: fingerprint,
	})
	if err != nil {
		return nil, err
	}
	seals := make(map[string]time.Time, len(rows))
	for _, r := range rows {
		seals[strings.TrimPrefix(r.OperationKey, "weekly:")] = financeTime(r.CreatedUs)
	}
	return seals, nil
}
