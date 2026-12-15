package usecase

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
)

// WeeklyBonusPublic は公開してよい少人数保護済みの集計だけを運ぶ。
type WeeklyBonusPublic struct{ Low, High, Total int64 }

// 週次報告は当時の確定結果を読むだけ。現在の有効化設定、残高、週の再判定を使わない。
func readWeeklyBonus(tx RacingReadSnapshot, week, user string) (*WeeklyBonusAward, *WeeklyBonusPublic, error) {
	key, fingerprint := "weekly:"+week, "weekly settlement"
	if user != "" {
		key += ":" + user
		fingerprint = "weekly account settlement"
	}
	r, err := tx.Receipt(key)
	if errors.Is(err, ErrFinanceMissing) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if r.Fingerprint != financeFingerprint(fingerprint) {
		return nil, nil, ErrFinanceInvariant
	}
	if string(r.Response) == "null" {
		return nil, nil, nil
	}
	if user != "" {
		var a WeeklyBonusAward
		// 記録内のV2純利益と段階・額が矛盾していれば、補完せず表示を止める。
		if json.Unmarshal(r.Response, &a) != nil || a != weeklyAwardFromProfit(week, a.Profit) {
			return nil, nil, ErrFinanceInvariant
		}
		return &a, nil, nil
	}
	var s WeeklyBonusSummary
	if json.Unmarshal(r.Response, &s) != nil || s.Week != week || s.Rule != weeklyBonusRule || s.Low < 0 || s.High < 0 || s.Low > s.Eligible || s.High > s.Eligible-s.Low ||
		s.Total < 0 || s.High > s.Total/1500 || s.Low > s.Total/500 || s.Total-s.High*1500 != s.Low*500 {
		return nil, nil, ErrFinanceInvariant
	}
	return nil, &WeeklyBonusPublic{Low: s.Low, High: s.High, Total: s.Total}, nil
}

func ledgerWeeklyBonus(tx RacingReadSnapshot, user string, row RacingLedgerRow) (*WeeklyBonusAward, error) {
	if row.Kind != WeeklyBonusKind {
		return nil, nil
	}
	week, owner, ok := strings.Cut(strings.TrimPrefix(row.Reference, WeeklyBonusKind+":"), ":")
	if _, err := financeWeek(week); err != nil || !ok || owner != user {
		return nil, ErrFinanceInvariant
	}
	a, _, err := readWeeklyBonus(tx, week, user)
	if err != nil {
		return nil, err
	}
	if a == nil || a.Tier == 0 || a.Amount == 0 || a.reference(user) != row.Reference || row.Delta != (fgb.Delta{Available: a.Amount}) {
		return nil, ErrFinanceInvariant
	}
	return a, nil
}
