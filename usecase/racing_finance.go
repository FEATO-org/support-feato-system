package usecase

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

type RacingFinance struct {
	store      RacingFinanceStore
	raceSeed   func() (int64, error)
	admissions bool
}

func NewRacingFinance(store RacingFinanceStore) *RacingFinance {
	return NewRacingFinanceWithAdmissions(store, true)
}

// NewRacingFinanceWithAdmissions controls new participation and ticket purchases.
// Settlement, existing ticket cancellation and leaving remain available.
func NewRacingFinanceWithAdmissions(store RacingFinanceStore, admissions bool) *RacingFinance {
	return &RacingFinance{store: store, admissions: admissions, raceSeed: func() (int64, error) {
		var seed [8]byte
		_, err := rand.Read(seed[:])
		return int64(binary.LittleEndian.Uint64(seed[:])), err
	}}
}

// NewRacingFinanceWithSeedSource permits deterministic reproduction in isolated
// tests. Production callers should use NewRacingFinanceWithAdmissions.
func NewRacingFinanceWithSeedSource(store RacingFinanceStore, admissions bool, source func() (int64, error)) *RacingFinance {
	finance := NewRacingFinanceWithAdmissions(store, admissions)
	if source != nil {
		finance.raceSeed = source
	}
	return finance
}

const financeDate = "2006-01-02"

var financeJST = racing.WeekStart(time.Now()).Location()

func FinanceRaceID(week string, slot int) string {
	return fmt.Sprintf("%s/%02d", week, slot)
}

func financeWeek(key string) (time.Time, error) {
	date, err := time.ParseInLocation(financeDate, key, financeJST)
	if err != nil || !date.Equal(racing.WeekStart(date)) {
		return time.Time{}, ErrFinanceState
	}
	return date, nil
}

func splitFinanceRaceID(id string) (string, int, error) {
	week, number, ok := strings.Cut(id, "/")
	slot, err := strconv.Atoi(number)
	if !ok || err != nil || slot < 1 || slot > 14 || id != FinanceRaceID(week, slot) {
		return "", 0, ErrFinanceState
	}
	if _, err := financeWeek(week); err != nil {
		return "", 0, err
	}
	return week, slot, nil
}

func snowflake(id string) bool {
	number, err := strconv.ParseUint(id, 10, 64)
	return err == nil && number != 0 && strconv.FormatUint(number, 10) == id
}

func writeFinanceLedger(tx RacingFinanceTx, a *FinanceAccount, kind, ref, reason, actor string, delta fgb.Delta) error {
	next, err := fgb.Apply(a.Balance, delta)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrFinanceInvariant, err)
	}
	entry := FinanceLedgerEntry{
		User: a.User, Kind: kind, Reference: ref, Reason: reason, Actor: actor,
		Delta: delta, Before: a.Balance, After: next, At: tx.Now(),
	}
	if err := tx.AppendLedger(entry); err != nil {
		return err
	}
	a.Balance = next
	return nil
}

func financeFingerprint(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}

func financeReplay(tx RacingFinanceTx, key, fingerprint string, response any) (bool, error) {
	saved, err := tx.Receipt(key)
	if errors.Is(err, ErrFinanceMissing) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if saved.Fingerprint != financeFingerprint(fingerprint) {
		return false, ErrFinanceConflict
	}
	if response != nil {
		return true, json.Unmarshal(saved.Response, response)
	}
	return true, nil
}

func saveFinanceReceipt(tx RacingFinanceTx, key, fingerprint string, response any) error {
	body, err := json.Marshal(response)
	if err != nil {
		return err
	}
	return tx.InsertReceipt(FinanceReceipt{Key: key, Fingerprint: financeFingerprint(fingerprint), Response: body, At: tx.Now()})
}

func (s *RacingFinance) Account(ctx context.Context, user string) (FinanceAccount, error) {
	var a FinanceAccount
	err := s.store.Transact(ctx, func(tx RacingFinanceTx) (err error) {
		a, err = tx.Account(user)
		return err
	})
	return a, err
}

// Join requires the currently published consent version. Rejoining preserves
// the original opening time, balances, debt and all historical counters.
func (s *RacingFinance) Join(ctx context.Context, user, request, consent string) error {
	if !snowflake(user) || !snowflake(request) || consent != FGBConsentVersion {
		return ErrParticipation
	}
	return s.participation(ctx, user, request, true)
}

func (s *RacingFinance) Leave(ctx context.Context, user, request string) error {
	if !snowflake(user) || !snowflake(request) {
		return ErrParticipation
	}
	return s.participation(ctx, user, request, false)
}

func (s *RacingFinance) participation(ctx context.Context, user, request string, join bool) error {
	key, fingerprint := "interaction:"+request, fmt.Sprintf("participation:%s:%t", user, join)
	// 旧版で発行した参加 receipt は新版への同意を証明しない。離脱の再試行は従来どおり。
	if join {
		fingerprint += ":v" + FGBConsentVersion
	}
	return s.store.Transact(ctx, func(tx RacingFinanceTx) error {
		if replay, err := financeReplay(tx, key, fingerprint, nil); replay || err != nil {
			return err
		}
		permission, err := racingPermission(tx)
		if err != nil {
			return err
		}
		if join && (!s.admissions || !permission.CanJoin()) ||
			!join && permission.Mode != RacingReady && !permission.CanCollect() {
			return ErrFinanceState
		}
		if permission.CanCollect() {
			if err := settlePendingFinanceWeek(tx); err != nil {
				return err
			}
		}
		a, err := tx.Account(user)
		changed := a.Joined != join
		switch {
		case errors.Is(err, ErrFinanceMissing) && join:
			a = FinanceAccount{User: user, Opened: tx.Now(), JoinedAt: tx.Now(), Joined: true, ConsentVersion: FGBConsentVersion}
			if err := tx.SaveAccount(a); err != nil {
				return err
			}
			if err := writeFinanceLedger(tx, &a, "grant", key, "first participation", "", fgb.InitialGrant()); err != nil {
				return err
			}
		case err != nil:
			return err
		case join && !a.Joined:
			a.Joined, a.JoinedAt, a.ConsentVersion = true, tx.Now(), FGBConsentVersion
			day := tx.Now().In(financeJST).Format(financeDate)
			midnight, err := time.ParseInLocation(financeDate, day, financeJST)
			if err != nil {
				return err
			}
			if permission.CanLend(midnight) {
				if err := financeLoan(tx, &a, day); err != nil {
					return err
				}
			}
		case join:
			a.ConsentVersion = FGBConsentVersion
		case !join && a.Joined:
			before := a.Role
			a.Joined, a.Role = false, a.Role.Leave()
			if before.Desired {
				if err := recordWeeklyRole(tx, key, racing.WeekStart(tx.Now()).Format(financeDate), a, before, "leave"); err != nil {
					return err
				}
			}
		}
		if changed {
			kind := "leave"
			if join {
				kind = "join"
			}
			if err := writeFinanceLedger(tx, &a, kind, key, "participation change", "", fgb.Delta{}); err != nil {
				return err
			}
		}
		if err := tx.SaveAccount(a); err != nil {
			return err
		}
		return saveFinanceReceipt(tx, key, fingerprint, nil)
	})
}

func financeLoan(tx RacingFinanceTx, a *FinanceAccount, day string) error {
	return financeLoanAmount(tx, a, day, fgb.Loan(a.Balance).Available)
}

func financeLoanAmount(tx RacingFinanceTx, a *FinanceAccount, day string, amount int64) error {
	key := "loan:" + day + ":" + a.User
	if amount == 0 {
		return nil
	}
	if replay, err := financeReplay(tx, key, "minimum balance", nil); replay || err != nil {
		return err
	}
	if err := writeFinanceLedger(tx, a, "loan", key, "minimum balance", "", fgb.Delta{Available: amount, Debt: amount}); err != nil {
		return err
	}
	return saveFinanceReceipt(tx, key, "minimum balance", nil)
}

// DailyLoans accepts today's JST key only. A delayed same-day invocation
// evaluates activity at midnight while honoring subsequent opt-out. Positive
// loans and reactivation share a key. A same-day delay uses the midnight
// balance, without replaying a prior date.
func (s *RacingFinance) DailyLoans(ctx context.Context, day string) error {
	midnight, err := time.ParseInLocation(financeDate, day, financeJST)
	if err != nil {
		return ErrFinanceState
	}
	return s.store.Transact(ctx, func(tx RacingFinanceTx) error {
		key := "daily:" + day
		if replay, err := financeReplay(tx, key, "daily loans", nil); replay || err != nil {
			return err
		}
		if day != tx.Now().In(financeJST).Format(financeDate) {
			return ErrFinanceState
		}
		permission, err := racingPermission(tx)
		if err != nil {
			return err
		}
		if !permission.CanLend(midnight) {
			return ErrFinanceState
		}
		if err := ensureFinanceWeekCurrent(tx); err != nil {
			return err
		}
		accounts, err := tx.Accounts()
		if err != nil {
			return err
		}
		for _, a := range accounts {
			if !a.Joined || a.Opened.After(midnight) {
				continue
			}
			if a.JoinedAt.After(midnight) {
				joined, err := tx.JoinedAt(a.User, midnight)
				if err != nil {
					return err
				}
				if !joined {
					continue
				}
			}
			last := a.LastPurchase
			if last.After(midnight) {
				last, err = tx.LastPurchaseAt(a.User, midnight)
				if err != nil {
					return err
				}
			}
			if !fgb.Active(a.Joined, a.Opened, last, midnight) {
				continue
			}
			balance, err := tx.BalanceAt(a.User, midnight)
			if err != nil {
				return err
			}
			if err := financeLoanAmount(tx, &a, day, fgb.Loan(balance).Available); err != nil {
				return err
			}
			if err := tx.SaveAccount(a); err != nil {
				return err
			}
		}
		return saveFinanceReceipt(tx, key, "daily loans", nil)
	})
}

type FinanceCorrection struct {
	User, Request, Actor, Reason string
	Available, Debt              int64
}

// Correct is an administrative operation. The composition root must authorize
// Actor. Held funds are derived from open tickets and cannot be corrected here.
func (s *RacingFinance) Correct(ctx context.Context, c FinanceCorrection) error {
	if !snowflake(c.User) || !snowflake(c.Actor) || !snowflake(c.Request) || strings.TrimSpace(c.Reason) == "" || len(c.Reason) > 512 || c.Available == 0 && c.Debt == 0 {
		return ErrFinanceState
	}
	key := "interaction:" + c.Request
	fingerprint := fmt.Sprintf("correction:%s:%s:%d:%d:%s", c.User, c.Actor, c.Available, c.Debt, c.Reason)
	return s.store.Transact(ctx, func(tx RacingFinanceTx) error {
		if replay, err := financeReplay(tx, key, fingerprint, nil); replay || err != nil {
			return err
		}
		if err := requireRaceProcessing(tx); err != nil {
			return err
		}
		if err := ensureFinanceWeekCurrent(tx); err != nil {
			return err
		}
		a, err := tx.Account(c.User)
		if err != nil {
			return err
		}
		delta := fgb.Delta{Available: c.Available, Debt: c.Debt}
		if _, err := fgb.Apply(a.Balance, delta); err != nil {
			return ErrFinanceState
		}
		if err := writeFinanceLedger(tx, &a, "correction", key, c.Reason, c.Actor, delta); err != nil {
			return err
		}
		if err := tx.SaveAccount(a); err != nil {
			return err
		}
		return saveFinanceReceipt(tx, key, fingerprint, nil)
	})
}

func (s *RacingFinance) Audit(ctx context.Context) (FinanceAudit, error) {
	var report FinanceAudit
	err := s.store.Transact(ctx, func(tx RacingFinanceTx) (err error) {
		report, err = tx.Audit()
		if err != nil {
			return err
		}
		if report.BalanceMismatches != 0 || report.HeldMismatches != 0 || report.SettlementMismatches != 0 {
			return ErrFinanceInvariant
		}
		return nil
	})
	return report, err
}
