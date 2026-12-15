package interfaces

import (
	"fmt"
	"strings"

	"github.com/FEATO-org/support-feato-system/usecase"
)

// 出走時点の馬番順に並べる。欠損・重複のある馬だけは名前を断定しない。
func narrationStartField(entries []usecase.PublicFinanceEntry) ([]usecase.PublicFinanceEntry, map[int]int) {
	ids, numbers := make(map[int]int), make(map[int]int)
	for _, entry := range entries {
		ids[entry.HorseID]++
		numbers[entry.Number]++
	}
	field := make([]usecase.PublicFinanceEntry, len(entries))
	byID := make(map[int]int, len(entries))
	for _, entry := range entries {
		if entry.HorseID <= 0 || entry.Number < 1 || entry.Number > len(entries) || strings.TrimSpace(entry.Name) == "" ||
			ids[entry.HorseID] != 1 || numbers[entry.Number] != 1 {
			continue
		}
		field[entry.Number-1] = entry
		byID[entry.HorseID] = entry.Number
	}
	return field, byID
}

// 「出遅れの記録がない」を好スタートと読めるのは、公開結果が揃った場合のみ。
// EngineResult.Public は空のイベント列も nil にするため、nil からは推定しない。
func completeNarrationStart(c usecase.PublicRacingCard, byID map[int]int, delayed map[int]bool) bool {
	n := len(c.Entries)
	if c.PreActivationSkip || (c.State != usecase.ResultConfirmed && c.State != usecase.Settled) ||
		c.ID == "" || c.Result.RaceID != c.ID || c.Result.Events == nil ||
		n < 4 || n > 8 || len(byID) != n || len(c.Result.Finish) != n {
		return false
	}
	finished := make(map[int]bool, n)
	hasFirst := false
	for _, f := range c.Result.Finish {
		if f.Number < 1 || byID[f.HorseID] != f.Number || finished[f.HorseID] || f.Rank < 1 || f.Rank > n {
			return false
		}
		finished[f.HorseID] = true
		hasFirst = hasFirst || f.Rank == 1
	}
	for _, e := range c.Result.Events {
		if _, known := narrationTemplates[narrationEventKey{e.Phase, e.Type}]; !known || byID[e.HorseID] == 0 {
			return false
		}
		// 序盤の立て直しだけが残る場合も、欠けた出遅れを好スタートにしない。
		if e.Phase == "early" && (e.Type == "recovery_success" || e.Type == "recovery_failure" || e.Type == "flow") && !delayed[e.HorseID] {
			return false
		}
	}
	return hasFirst
}

func racingStartNarration(c usecase.PublicRacingCard) string {
	if c.Result.RaceID != "" && c.Result.RaceID != c.ID {
		return "この競走の発走記録を確認できません。"
	}
	field, byID := narrationStartField(c.Entries)
	delayed := make(map[int]bool)
	var notices []string
	for _, e := range c.Result.Events {
		if e.Phase != "start" {
			continue
		}
		if e.Type != "start_delay" || byID[e.HorseID] == 0 {
			notices = append(notices, narrationUnknownEvent(e))
			continue
		}
		delayed[e.HorseID] = true
	}

	n, d := len(field), len(delayed)
	complete := len(notices) == 0 && completeNarrationStart(c, byID, delayed)
	var lead string
	switch {
	case !complete:
		lead = "発走時の全体の様子は確認できません。"
	case d == 0:
		return "各馬揃ったスタートです！"
	case d == n:
		return "全馬がスタートで後手を踏みました。"
	case 4*d <= n:
		lead = "おおむね揃ったスタートとなりました。"
	case 4*d >= 3*n:
		lead = "多くの馬が出遅れる波乱のスタートとなりました。"
	default:
		lead = "ばらけたスタートとなりました。"
	}

	// 半数ちょうどは好スタート側。記録が不完全なら確認できた出遅れだけを伝える。
	good := complete && 2*d >= n
	var names []string
	for _, entry := range field {
		if entry.HorseID != 0 && delayed[entry.HorseID] != good {
			names = append(names, fmt.Sprintf("%d番%s", entry.Number, entry.Name))
		}
	}
	if len(names) > 0 {
		suffix := "が出遅れました。"
		if good {
			suffix = "が好スタートを切りました。"
			if 4*d >= 3*n {
				suffix = "は好スタートを切りました。"
			}
		}
		lead += strings.Join(names, "、") + suffix
	}
	return strings.Join(append([]string{lead}, notices...), "\n")
}
