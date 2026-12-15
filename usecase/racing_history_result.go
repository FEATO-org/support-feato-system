package usecase

import (
	"context"
	"strings"
)

// 履歴IDを通常開催の Card、購入・払戻や通知の入口には渡さない。
// 保存済みの当時の名前と条件、公開イベントと着順だけで結果表示を作る。
func (s *RacingRead) HistoryResult(ctx context.Context, id string) (PublicRacingCard, error) {
	suffix, ok := strings.CutPrefix(id, RacingHistoryIDPrefix)
	if !ok {
		return PublicRacingCard{}, ErrFinanceMissing
	}
	if _, _, err := splitFinanceRaceID(suffix); err != nil {
		return PublicRacingCard{}, ErrFinanceMissing
	}
	var card PublicRacingCard
	err := s.store.View(ctx, func(tx RacingReadSnapshot) error {
		source, ok := tx.(interface {
			RacingHistoryResult(string) (RacingHistoryRace, error)
		})
		if !ok {
			return ErrFinanceMissing
		}
		h, err := source.RacingHistoryResult(id)
		if err != nil {
			return err
		}
		in := h.Input
		if h.ID != id || h.ImportedAt.IsZero() || h.ImportedAt.After(tx.Now()) || h.Start.IsZero() ||
			h.Start.After(h.ImportedAt) || in == nil || in.RaceID != id || in.Race.Cancelled ||
			!h.Start.Equal(in.Race.Start) || !racingFieldValid(in) {
			return ErrFinanceMissing
		}
		if _, err = racingFinishOrder(id, in, h.Result); err != nil {
			return err
		}
		result := h.Result.Public()
		card.PublicFinanceRace = PublicFinanceRace{ID: id, Name: in.Race.Name, Course: in.Course.Name, Direction: in.Course.Direction,
			Going: in.Race.Going, Grade: in.Race.Grade, Distance: in.Race.Distance, Division: in.Race.Division,
			Scheduled: h.Start, ActualStart: h.Start, Result: &result}
		for _, e := range in.Entries {
			card.Entries = append(card.Entries, PublicFinanceEntry{HorseID: e.Horse.ID, Number: e.Number, Name: e.Horse.Name,
				TrainerID: e.Trainer.ID, Trainer: e.Trainer.Name, Division: e.Horse.Division, Sex: e.Horse.Sex})
		}
		return nil
	})
	return card, err
}
