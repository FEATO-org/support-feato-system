package interfaces

import (
	"context"
	"fmt"

	"github.com/FEATO-org/support-feato-system/usecase"
)

type racingTipsAdmin interface {
	RacingTipsStatus(context.Context, string) (usecase.RacingTipStatus, error)
	SetRacingTips(context.Context, string, usecase.RacingAdminActor) error
}

func racingTipsChange(mode string, done bool) string {
	label := map[string]string{usecase.TipsSequential: "順繰り", usecase.TipsRandom: "ランダム", usecase.TipsOff: "停止"}[mode]
	action := "に変更します。"
	if done {
		action = "に変更しました。"
	}
	note := "次の09:00 JSTから反映し、今の巡回を引き継ぎます。即時投稿はありません。"
	if mode == usecase.TipsOff {
		note = "未送信分は停止し、再開時も巡回履歴を引き継ぎます。送信処理に入った投稿は取り消せません。"
	}
	return "予想Tipsを「" + label + "」" + action + "\n" + note
}

func racingTipsStatusText(s usecase.RacingTipStatus) string {
	last := "なし"
	if s.Last != 0 {
		last = fmt.Sprintf("No.%03d（%s JST）", s.Last, s.LastAt.In(usecase.RacingJST()).Format("2006-01-02 15:04"))
	}
	return fmt.Sprintf("予想Tips：%s\n次回定時：%s JST（停止・通知OFF時は投稿なし）\n登録 %d件／投稿可能 %d件\n第%d巡：投稿済み %d/%d件・照合保留 %d件\n直近：%s\n本日：%s",
		s.Mode, s.Next.Format("2006-01-02 15:04"), s.Registered, s.Active, s.Cycle, s.Posted, s.Active, s.Held, last, s.Today)
}
