package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
)

const (
	WeeklyBonusKind      = "weekly_bonus"
	weeklyBonusPolicyKey = "weekly_bonus:policy"
	weeklyBonusRule      = "V2"
	// 15＋8マスターの比較原票（dev、holdout の順に連結）の SHA-256。
	// 別の検証や候補の承認を流用しない。自動設定、起動時の書込みは行わない。
	WeeklyBonusReviewSHA = "c48d3cf9cc13d47ddb8c05469be2436dd3d2e9e2e9b1bf23ae035dad5fe1af28"
)

type WeeklyBonusPolicy struct {
	StartWeek, Rule, ReviewedSHA string
	Actor                        RacingAdminActor
}

type WeeklyBonusAward struct {
	Week, Rule     string
	Profit, Amount int64
	Tier           int
}

type WeeklyBonusSummary struct {
	Week, Rule                 string
	Eligible, Low, High, Total int64
}

func (p WeeklyBonusPolicy) binding() string {
	return strings.Join([]string{weeklyBonusPolicyKey, p.StartWeek, p.Rule, p.ReviewedSHA, p.Actor.GuildID, p.Actor.UserID, p.Actor.InteractionID}, ":")
}

func loadWeeklyBonusPolicy(tx RacingFinanceTx) (WeeklyBonusPolicy, error) {
	// 片側だけの消失を「未設定」と見なさず、管理監査と突き合わせる。
	authorized, at, err := tx.WeeklyBonusAuthorization()
	if err != nil {
		return WeeklyBonusPolicy{}, err
	}
	r, err := tx.Receipt(weeklyBonusPolicyKey)
	if errors.Is(err, ErrFinanceMissing) {
		if !at.IsZero() {
			return WeeklyBonusPolicy{}, ErrFinanceInvariant
		}
		return WeeklyBonusPolicy{}, nil
	}
	if err != nil {
		return WeeklyBonusPolicy{}, err
	}
	var p WeeklyBonusPolicy
	if json.Unmarshal(r.Response, &p) != nil || p.Rule != weeklyBonusRule || p.ReviewedSHA != WeeklyBonusReviewSHA ||
		!snowflake(p.Actor.GuildID) || !snowflake(p.Actor.UserID) || !snowflake(p.Actor.InteractionID) ||
		r.Fingerprint != financeFingerprint(p.binding()) {
		return p, ErrFinanceInvariant
	}
	start, err := financeWeek(p.StartWeek)
	if err != nil || r.At.IsZero() || !r.At.Before(start) || !r.At.Equal(at) || p != authorized {
		return p, ErrFinanceInvariant
	}
	return p, nil
}

// PlanWeeklyBonus は検証結果を明示的に確認した運用者の一回限りの操作。
// 適用後も同一要求は再生できるが、版や開始週を置き換える入口は持たない。
func (s *RacingFinance) PlanWeeklyBonus(ctx context.Context, week, reviewedSHA string, actor RacingAdminActor) error {
	start, err := financeWeek(week)
	if err != nil || reviewedSHA != WeeklyBonusReviewSHA || !snowflake(actor.UserID) || !snowflake(actor.GuildID) || !snowflake(actor.InteractionID) {
		return ErrFinanceState
	}
	next := WeeklyBonusPolicy{StartWeek: week, Rule: weeklyBonusRule, ReviewedSHA: reviewedSHA, Actor: actor}
	return s.store.Transact(ctx, func(tx RacingFinanceTx) error {
		admin, ok := tx.(interface {
			AuthorizeRacingAdmin(RacingAdminActor, string) (bool, error)
			AuditRacingAdmin(RacingAdminActor, string, any, any) error
		})
		if !ok {
			return ErrFinanceState
		}
		replay, err := admin.AuthorizeRacingAdmin(actor, WeeklyBonusKind)
		if err != nil {
			return err
		}
		existing, err := loadWeeklyBonusPolicy(tx)
		if err != nil {
			return err
		}
		if replay && existing == next {
			return nil
		}
		if replay || existing.Rule != "" {
			return ErrFinanceConflict
		}
		p, err := racingPermission(tx)
		if err != nil {
			return err
		}
		if (!p.CanCollect() && p.Mode != RacingReady) || !tx.Now().Before(start) {
			return ErrFinanceState
		}
		latest, err := tx.LatestRace()
		if err != nil && !errors.Is(err, ErrFinanceMissing) {
			return err
		}
		if latest.Week >= week {
			return ErrFinanceState
		}
		if _, err := tx.Receipt("weekly:" + week); err == nil {
			return ErrFinanceConflict
		} else if !errors.Is(err, ErrFinanceMissing) {
			return err
		}
		if err := saveFinanceReceipt(tx, weeklyBonusPolicyKey, next.binding(), next); err != nil {
			return err
		}
		return admin.AuditRacingAdmin(actor, WeeklyBonusKind, nil, next)
	})
}

// 週所属は保存した競走行に限定。返還・取消・未成立は投票統計同様に除外する。
// 同じ利用者が複数券・複数券種を持っても、ここで金額を合算して一度だけ判定する。
func weeklyBonusTotals(tx RacingFinanceTx, week string) (map[string]RacingTotals, error) {
	tickets, err := tx.WeeklyBonusTickets(week)
	if err != nil {
		return nil, err
	}
	w5, err := weeklyWin5(tx, week)
	if err != nil {
		return nil, err
	}
	tickets = append(tickets, w5...)
	totals := map[string]RacingTotals{}
	for _, ticket := range tickets {
		total := totals[ticket.User]
		if err := total.add(ticket); err != nil {
			return nil, err
		}
		totals[ticket.User] = total
	}
	return totals, nil
}

func prepareWeeklyBonus(tx RacingFinanceTx, week string) (*WeeklyBonusSummary, map[string]RacingTotals, error) {
	policy, err := loadWeeklyBonusPolicy(tx)
	if err != nil {
		return nil, nil, err
	}
	if policy.Rule == "" || week < policy.StartWeek {
		// 報奨OFFでも通常週次と参加・離脱による先行週次の双方で検査する。
		_, err = weeklyWin5(tx, week)
		return nil, nil, err
	}
	totals, err := weeklyBonusTotals(tx, week)
	if err != nil {
		return nil, nil, err
	}
	return &WeeklyBonusSummary{Week: week, Rule: policy.Rule}, totals, nil
}

func weeklyAward(week string, total RacingTotals) WeeklyBonusAward {
	// add が両辺を非負 int64 として検査済みなので、差は必ず int64 に収まる。
	return weeklyAwardFromProfit(week, total.Payout-total.Stake)
}

func weeklyAwardFromProfit(week string, profit int64) WeeklyBonusAward {
	award := WeeklyBonusAward{Week: week, Rule: weeklyBonusRule, Profit: profit, Amount: fgb.WeeklyBonus(profit)}
	switch award.Amount {
	case 500:
		award.Tier = 1
	case 1500:
		award.Tier = 2
	}
	return award
}

func (a WeeklyBonusAward) reference(user string) string {
	return WeeklyBonusKind + ":" + a.Week + ":" + user
}
func (a WeeklyBonusAward) reason() string {
	return fmt.Sprintf("%s week=%s profit=%d tier=%d amount=%d", a.Rule, a.Week, a.Profit, a.Tier, a.Amount)
}

func (s *WeeklyBonusSummary) observe(a WeeklyBonusAward) error {
	if s.Eligible == math.MaxInt64 || s.Total > math.MaxInt64-a.Amount {
		return ErrFinanceInvariant
	}
	s.Eligible++
	s.Total += a.Amount
	switch a.Tier {
	case 1:
		s.Low++
	case 2:
		s.High++
	}
	return nil
}

func (s *WeeklyBonusSummary) award(tx RacingFinanceTx, account *FinanceAccount, total RacingTotals) (*WeeklyBonusAward, error) {
	if s == nil {
		return nil, nil
	} // 旧週・未設定は従来どおり response=null。
	a := weeklyAward(s.Week, total)
	if err := s.observe(a); err != nil {
		return nil, err
	}
	if a.Amount != 0 {
		if err := writeFinanceLedger(tx, account, WeeklyBonusKind, a.reference(account.User), a.reason(), "", fgb.Delta{Available: a.Amount}); err != nil {
			return nil, err
		}
	}
	return &a, nil
}
