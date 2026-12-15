package usecase

import (
	"fmt"
	"slices"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// FinancePurchaseLimit reads only the already frozen race contract.
func FinancePurchaseLimit(r FinanceRace) int64 {
	if r.Odds == nil {
		return fgb.LegacyStakeLimit
	}
	return r.Odds.PurchaseLimit()
}

func ValidateFinanceOdds(r FinanceRace) error {
	if r.Input == nil || r.Odds == nil || r.Input.RaceID != r.ID || r.Odds.RaceID != r.ID {
		return ErrFinanceInvariant
	}
	ids := make([]int, 0, len(r.Input.Entries))
	for _, entry := range r.Input.Entries {
		ids = append(ids, entry.Horse.ID)
	}
	if err := r.Odds.ValidateStandardOdds(ids); err != nil {
		return fmt.Errorf("%w: frozen racing prices", ErrFinanceInvariant)
	}
	return nil
}

// ValidateFinanceTicket checks a persisted ticket against already validated
// frozen odds. Audit and settlement use the same lookup and validation.
func ValidateFinanceTicket(t FinanceTicket, r FinanceRace) (racing.StandardRule, error) {
	if r.Odds == nil || t.RaceID != r.ID || t.ID <= 0 || !fgb.ValidStakeForLimit(t.Stake, FinancePurchaseLimit(r)) {
		return racing.StandardRule{}, ErrFinanceInvariant
	}
	ids, key, err := racing.NormalizeStandardSelection(t.Kind, t.Selection)
	if err != nil || !slices.Equal(ids, t.Selection) || key != t.SelectionKey {
		return racing.StandardRule{}, ErrFinanceInvariant
	}
	if len(ids) == 1 && t.HorseID != ids[0] || len(ids) == 2 && t.HorseID != 0 {
		return racing.StandardRule{}, ErrFinanceInvariant
	}
	rule, odds, ok := r.Odds.StandardQuote(t.Kind, key)
	if !ok || t.OddsVersion != rule.ModelVersion || t.RuleVersion != rule.Version || t.OddsTenths != odds || !rule.Accepts(odds) {
		return racing.StandardRule{}, ErrFinanceInvariant
	}
	return rule, nil
}

func FinanceFinishOrder(r FinanceRace) ([]int, error) {
	if r.ResultID != "result:"+r.ID {
		return nil, ErrFinanceInvariant
	}
	return racingFinishOrder(r.ID, r.Input, r.Result)
}

// Shared structural check; generated history has no finance result ID.
func racingFinishOrder(id string, in *racing.EngineInput, result *racing.EngineResult) ([]int, error) {
	if in == nil || result == nil || result.RaceID != id ||
		result.EngineVersion != in.EngineVersion || result.ConfigVersion != in.ConfigVersion ||
		len(result.Finish) != len(in.Entries) || len(in.Entries) < 4 || len(in.Entries) > 8 {
		return nil, ErrFinanceInvariant
	}
	numbers := make(map[int]int, len(in.Entries))
	for _, entry := range in.Entries {
		if entry.Horse.ID <= 0 || entry.Number <= 0 || numbers[entry.Horse.ID] != 0 {
			return nil, ErrFinanceInvariant
		}
		numbers[entry.Horse.ID] = entry.Number
	}
	ids := make([]int, 0, len(result.Finish))
	for i, entry := range result.Finish {
		if entry.Rank != i+1 || numbers[entry.HorseID] == 0 || numbers[entry.HorseID] != entry.Number {
			return nil, ErrFinanceInvariant
		}
		delete(numbers, entry.HorseID)
		ids = append(ids, entry.HorseID)
	}
	return ids, nil
}
