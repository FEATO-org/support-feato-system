package interfaces

import (
	"context"

	"github.com/FEATO-org/support-feato-system/usecase"
)

func (s *RacingDiscord) racingDMSettingsCommand(ctx context.Context, call racingInvocation, actor racingActor, request string) (string, error) {
	if s.dmSettings == nil {
		return "", usecase.ErrFinanceState
	}
	action := call.text("action")
	switch action {
	case "on", "off":
		if err := s.dmSettings.SetRacingDMSetting(ctx, actor.User, request, action == "on"); err != nil {
			return "", err
		}
	case "status":
	default:
		return "", usecase.ErrFinanceState
	}
	enabled, err := s.dmSettings.RacingDMSetting(ctx, actor.User)
	if err != nil {
		return "", err
	}
	if enabled {
		return "馬券結果の本人DMは有効です。有効化前の結果は通知されません。", nil
	}
	return "馬券結果の本人DMは無効です。", nil
}
