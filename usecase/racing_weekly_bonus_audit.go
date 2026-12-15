package usecase

import (
	"encoding/json"
	"strings"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
)

// AuditWeeklyBonuses は口座別の保存結果と一意な報奨仕訳を照合する。
// 現在の加入状態・残高ではなく、精算時の口座別 receipt が対象者の証跡。
// 版と開始週を検査し、以降の各週だけ成立券を再集計する。金額の修正はしない。
func AuditWeeklyBonuses(tx RacingFinanceTx, receipts []FinanceReceipt, journal []RacingLedgerRow) error {
	policy, err := loadWeeklyBonusPolicy(tx)
	if err != nil {
		return err
	}
	paid := map[string]RacingLedgerRow{}
	repaid := map[string]int64{}
	for _, r := range journal {
		if r.Kind == "repayment" {
			repaid[r.Reference] = r.ID
			continue
		}
		if r.Kind != WeeklyBonusKind || r.ID <= 0 || paid[r.Reference].ID != 0 {
			return ErrFinanceInvariant
		}
		paid[r.Reference] = r
	}
	var totals map[string]RacingTotals
	var want, seen WeeklyBonusSummary
	var root FinanceReceipt
	// ascii_bin順のため同週の全体キーが各口座のキーより必ず先に現れる。
	for _, r := range receipts {
		week, user, account := strings.Cut(strings.TrimPrefix(r.Key, "weekly:"), ":")
		if policy.Rule == "" || week < policy.StartWeek {
			if string(r.Response) != "null" {
				return ErrFinanceInvariant
			}
			continue
		}
		if !account {
			if seen != want || r.Fingerprint != financeFingerprint("weekly settlement") {
				return ErrFinanceInvariant
			}
			if _, err := financeWeek(week); err != nil {
				return ErrFinanceInvariant
			}
			root = r
			want = WeeklyBonusSummary{}
			if json.Unmarshal(r.Response, &want) != nil || want.Rule != policy.Rule || want.Week != week {
				return ErrFinanceInvariant
			}
			seen = WeeklyBonusSummary{Rule: policy.Rule, Week: week}
			totals, err = weeklyBonusTotals(tx, week)
			if err != nil {
				return err
			}
			continue
		}
		if week != want.Week || !snowflake(user) || !root.At.Equal(r.At) || r.Fingerprint != financeFingerprint("weekly account settlement") {
			return ErrFinanceInvariant
		}
		var award WeeklyBonusAward
		if json.Unmarshal(r.Response, &award) != nil || award != weeklyAward(week, totals[user]) || seen.observe(award) != nil {
			return ErrFinanceInvariant
		}
		if award.Amount == 0 {
			continue
		}
		key := award.reference(user)
		entry, ok := paid[key]
		if !ok || entry.Actor != "" || entry.User != user || entry.Reason != award.reason() || !entry.At.Equal(r.At) ||
			entry.Delta != (fgb.Delta{Available: award.Amount}) || repaid[r.Key] != 0 && repaid[r.Key] <= entry.ID {
			return ErrFinanceInvariant
		}
		delete(paid, key)
	}
	if seen != want || len(paid) != 0 {
		return ErrFinanceInvariant
	}
	return nil
}
