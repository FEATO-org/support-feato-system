package usecase

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// 1買い目ごとに独立した10 F$の架空口座。実精算関数を通すが、永続化先を持たない。
// 結果だけでなく精算前後の残高・仕訳・券の終端も照合する。
type laneSettlement struct {
	RacingFinanceTx
	account          FinanceAccount
	ledger           FinanceLedgerEntry
	id, payout       int64
	status, resultID string
}

func (s *laneSettlement) Now() time.Time { return time.Time{} }
func (s *laneSettlement) Account(user string) (FinanceAccount, error) {
	return FinanceAccount{User: user, Balance: fgb.Balances{Held: fgb.StakeUnit}}, nil
}
func (s *laneSettlement) SaveAccount(a FinanceAccount) error      { s.account = a; return nil }
func (s *laneSettlement) AppendLedger(l FinanceLedgerEntry) error { s.ledger = l; return nil }
func (s *laneSettlement) FinishTicket(id int64, status string, payout int64, resultID string) error {
	s.id, s.status, s.payout, s.resultID = id, status, payout, resultID
	return nil
}

const laneProfile racing.StandardProfile = "r4x1-b-v1"

type laneControl struct {
	input, result, prices []byte
	finish                []int
	legacy, certified     racing.OddsSnapshot
}

func lanePrices(in racing.EngineInput) (racing.OddsSnapshot, racing.OddsSnapshot, []byte, error) {
	legacy, err := racing.CalculateOdds(in)
	certified := legacy
	if err == nil {
		sales := racing.StandardSales{Profile: laneProfile, ProfileDigest: racing.StandardProfileDigest(laneProfile), MultiWin: true, Place: true, Quinella: true, Exacta: true}
		err = racing.FreezeCertifiedOdds(&certified, sales, laneProfile)
	}
	if err != nil {
		return legacy, certified, nil, err
	}
	prices, err := json.Marshal([2]racing.OddsSnapshot{legacy, certified})
	return legacy, certified, prices, err
}

func newLaneControl(in racing.EngineInput) (laneControl, error) {
	var c laneControl
	var err error
	c.input, err = json.Marshal(in)
	if err != nil {
		return c, err
	}
	c.legacy, c.certified, c.prices, err = lanePrices(in)
	if err != nil {
		return c, err
	}
	out, err := racing.RunRace(in)
	if err != nil {
		return c, err
	}
	c.result, err = json.Marshal(out)
	if err != nil {
		return c, err
	}
	c.finish, err = FinanceFinishOrder(FinanceRace{ID: in.RaceID, Input: &in, Result: &out, ResultID: "result:" + in.RaceID})
	return c, err
}

func (c laneControl) verify(in racing.EngineInput, result racing.EngineResult) (int, error) {
	frozen, err := json.Marshal(in)
	if err != nil || !bytes.Equal(c.input, frozen) {
		return 0, fmt.Errorf("R1 changed frozen input")
	}
	actual, err := json.Marshal(result)
	if err != nil || !bytes.Equal(c.result, actual) {
		return 0, fmt.Errorf("R1 changed engine result")
	}
	legacy, certified, prices, err := lanePrices(in)
	if err != nil || !bytes.Equal(c.prices, prices) {
		return 0, fmt.Errorf("R1 changed prices")
	}
	rid := "result:" + in.RaceID
	finish, err := FinanceFinishOrder(FinanceRace{ID: in.RaceID, Input: &in, Result: &result, ResultID: rid})
	if err != nil {
		return 0, err
	}
	var a, b laneSettlement
	count := 0
	check := func(rule racing.StandardRule, selection []int, left, right int, limit int64) error {
		count++
		t := FinanceTicket{ID: int64(count), RaceID: in.RaceID, User: "1", Stake: fgb.StakeUnit, Status: TicketOpen, Kind: rule.Kind, Selection: selection, OddsTenths: left}
		if err := settleFinanceTicket(&a, t, rid, rule, c.finish, limit); err != nil {
			return err
		}
		t.OddsTenths = right
		if err := settleFinanceTicket(&b, t, rid, rule, finish, limit); err != nil {
			return err
		}
		if a != b || a.id != t.ID || a.account.Balance.Held != 0 || a.ledger.After != a.account.Balance {
			return fmt.Errorf("R1 changed settlement %s %v", rule.Kind, selection)
		}
		return nil
	}
	for i, e := range legacy.Entries {
		if err := check(racing.LegacyWinRule(), []int{e.HorseID}, c.legacy.Entries[i].Tenths, e.Tenths, legacy.PurchaseLimit()); err != nil {
			return 0, err
		}
	}
	for i, p := range certified.Standard.Prices {
		rule, _, ok := certified.StandardQuote(p.Kind, p.Key)
		if !ok {
			return 0, fmt.Errorf("missing frozen price")
		}
		if err := check(rule, p.Selection, c.certified.Standard.Prices[i].Tenths, p.Tenths, certified.PurchaseLimit()); err != nil {
			return 0, err
		}
	}
	return count, nil
}
