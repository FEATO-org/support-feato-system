package infrastructure

import (
	"time"

	"github.com/FEATO-org/support-feato-system/db/sqlc"
	"github.com/FEATO-org/support-feato-system/usecase"
)

var _ usecase.RacingHistorySource = (*racingFinanceTx)(nil)

// 通常の WalkRaces とは別の予想情報専用入口。発売時点の照会では、
// 後から公開されたバッチをSQLでも除外し、古い新聞のために全履歴を転送しない。
func (t *racingFinanceTx) WalkRacingHistory(visit func(usecase.RacingHistoryRace) error) error {
	return t.WalkRacingHistoryAsOf(t.now, visit)
}

func (t *racingFinanceTx) WalkRacingHistoryAsOf(asOf time.Time, visit func(usecase.RacingHistoryRace) error) error {
	if !t.readOnly || asOf.After(t.now) {
		return usecase.ErrFinanceState
	}
	rows, err := sqlc.New(t.tx).ListRacingHistory(t.ctx, asOf.UnixMicro())
	if err != nil {
		return err
	}
	for _, row := range rows {
		race, err := decodeRacingHistory(row)
		if err != nil {
			return err
		}
		if err = visit(race); err != nil {
			return err
		}
	}
	return nil
}

func (t *racingFinanceTx) RacingHistoryResult(id string) (usecase.RacingHistoryRace, error) {
	if !t.readOnly {
		return usecase.RacingHistoryRace{}, usecase.ErrFinanceState
	}
	row, err := sqlc.New(t.tx).ReadRacingHistoryRace(t.ctx, sqlc.ReadRacingHistoryRaceParams{ID: id, AsOfUs: t.now.UnixMicro()})
	if err != nil {
		return usecase.RacingHistoryRace{}, financeRowError(err)
	}
	return decodeRacingHistory(sqlc.ListRacingHistoryRow(row))
}

func decodeRacingHistory(row sqlc.ListRacingHistoryRow) (usecase.RacingHistoryRace, error) {
	var out usecase.RacingHistoryRace
	frozen, result := []byte(row.Frozen), []byte(row.Result)
	if row.InputDigest != usecase.RacingHistoryDigest(frozen) || row.ResultDigest != usecase.RacingHistoryDigest(result) {
		return out, errHistoryCorrupt
	}
	// 欠測とゼロを区別する既存の読み取りデコーダを使う。開催状態は付与しない。
	var evidence usecase.FinanceRace
	if err := decodeRacingReadEvidence(&evidence, frozen, result); err != nil {
		return out, err
	}
	if evidence.Input == nil || evidence.Result == nil || evidence.Input.RaceID != row.ID ||
		evidence.Result.RaceID != row.ID || evidence.Input.Race.Start.UnixMicro() != row.StartedUs {
		return out, errHistoryCorrupt
	}
	return usecase.RacingHistoryRace{ID: row.ID, Start: financeTime(row.StartedUs), ImportedAt: financeTime(row.ImportedUs),
		Input: evidence.Input, Conditions: evidence.Conditions, Odds: evidence.Odds, Result: evidence.Result}, nil
}
