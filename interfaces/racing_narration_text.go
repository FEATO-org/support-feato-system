package interfaces

import (
	"fmt"
	"hash/fnv"
	"strings"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

type narrationEventKey struct{ phase, kind string }

// Each template describes only facts exposed by PublicEngineEvent.
var narrationTemplates = map[narrationEventKey][]string{
	{"start", "start_delay"}:      {"%s、出遅れています。", "%sはスタートで後手を踏みました。"},
	{"early", "recovery_success"}: {"出遅れた%s、立て直してきました。", "%sはスタートの遅れから立て直しに成功。"},
	{"early", "recovery_failure"}: {"%sは立て直しを図りますが、うまくいきません。", "%sは出遅れからの立て直しに失敗しました。"},
	{"early", "flow"}:             {"%sは無理に挽回せず、流れに乗っていきます。", "%s、無理に取り戻さず流れに任せます。"},
	{"early", "drop"}:             {"%sは位置を下げています。", "%s、序盤で控える形になりました。"},
	{"early", "fall_back"}:        {"%sは後方へ下がっていきます。", "%s、後方へ下がりました。"},
	{"early", "pulling"}:          {"%s、掛かっています。", "%sは折り合いを欠く場面が見られます。"},
	{"middle", "runaway"}:         {"%sが大逃げを打っています。", "%sが大きくリードを広げる展開です。"},
	{"middle", "move_up"}:         {"%sが中盤で進出してきます。", "%s、中盤でまくっていきます。"},
	{"straight", "early"}:         {"%sが早めに仕掛けました。", "%sは早めのスパートに出ます。"},
	{"straight", "standard"}:      {"%sが追い出しにかかりました。", "%sが仕掛けていきます。"},
	{"straight", "late"}:          {"%sは仕掛けを遅らせる形です。", "%s、遅めの仕掛けになります。"},
	{"straight", "blocked"}:       {"%s、前が壁になっています。", "%sは進路が塞がれてしまいました。"},
	// #76 試験用の確定イベントにも同じ公開投影を使う。進路の内部情報は不要。
	{"straight", "boxed_inside"}:     {"%s、内で包まれます。"},
	{"straight", "route_obstructed"}: {"%s、進路が狭くなっています。"},
	{"straight", "move_out"}:         {"%sは外に持ち出しました。"},
	{"straight", "split_pack"}:       {"%s、馬群を割って抜け出します。"},
	{"straight", "held_up"}:          {"%s、すぐには抜け出せません。"},
	{"straight", "caught_fader"}:     {"%s、前の馬の失速に巻き込まれます。"},
	{"straight", "fade"}:             {"%s、脚色が鈍ります。", "%sは失速しています。"},
	{"finish", "duel"}:               {"%sが競り合っています！", "%s、ゴール前で競り合いです。"},
}

var narrationPhases = []struct {
	key, title    string
	introductions []string
}{
	{"start", "発走", []string{"スタートしました！", "さあ、スタートです。"}},
	{"early", "序盤", []string{"レースは序盤へ。", "序盤の攻防です。"}},
	{"middle", "中盤", []string{"レースは中盤に入ります。", "中盤を迎えました。"}},
	{"straight", "最後の直線", []string{"最後の直線です。", "レースは直線へ。"}},
	{"finish", "ゴール前", []string{"まもなくゴールです。", "ゴールが近づきます。"}},
}

func narrationChoice(race, phase, kind string, horse, occurrence, size int) int {
	h := fnv.New32a()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%d\x00%d", race, phase, kind, horse, occurrence)
	return int(h.Sum32() % uint32(size))
}

// racingNarrationBlocks builds independent phase blocks from the saved public snapshot.
func racingNarrationBlocks(c usecase.PublicRacingCard) []string {
	return racingPhaseBlocks(c, false)
}

func narrationUnknownEvent(event racing.PublicEngineEvent) string {
	return fmt.Sprintf("公開イベントを表示できません（区間 %s・種別 %s・馬ID %d）。", event.Phase, event.Type, event.HorseID)
}

// legacyEvidence は #119 以前の投稿との完全一致照合専用。送信・照会には使わない。
func racingPhaseBlocks(c usecase.PublicRacingCard, legacyEvidence bool) []string {
	if c.Cancelled || c.Result == nil {
		return nil
	}
	names := make(map[int]string, len(c.Entries))
	for _, e := range c.Entries {
		names[e.HorseID] = fmt.Sprintf("%d番%s", e.Number, e.Name)
	}
	blocks := make([]string, 0, len(narrationPhases))
	seen := make(map[narrationEventKey]int)
	for _, phase := range narrationPhases {
		if phase.key == "start" && !legacyEvidence {
			blocks = append(blocks, "**"+phase.title+"**\n"+racingStartNarration(c))
			continue
		}
		introductions := phase.introductions
		if c.Grade != "" && c.Grade != "none" {
			introductions = map[string][]string{
				"start":    {"重賞のスタートが切られました！", "いよいよ重賞がスタートしました！"},
				"early":    {"重賞の序盤、それぞれの動きを見ていきます。", "序盤を迎えた重賞、各馬の動きに注目です。"},
				"middle":   {"重賞は中盤へ、レースが進んでいきます。", "中盤を迎えた重賞、各馬の動きをお伝えします。"},
				"straight": {"重賞は最後の直線へ入ります。", "いよいよ最後の直線、仕掛けに注目です。"},
				"finish":   {"重賞のゴールが近づいてきました。", "まもなく重賞のゴールを迎えます。"},
			}[phase.key]
		}
		intro := introductions[narrationChoice(c.ID, phase.key, "intro", 0, 0, len(introductions))]
		lines := []string{"**" + phase.title + "**", intro}
		if phase.key == "middle" {
			pace := map[string]string{"slow": "スローペース", "middle": "平均ペース", "high": "ハイペース"}[c.Result.Pace]
			if pace != "" {
				lines = append(lines, "レースは"+pace+"です。")
			}
		}
		count := 0
		lastHorse := -1
		for _, event := range c.Result.Events {
			if event.Phase != phase.key {
				continue
			}
			count++
			key := narrationEventKey{event.Phase, event.Type}
			templates, known := narrationTemplates[key]
			name, horseKnown := names[event.HorseID]
			if !known || !horseKnown {
				lines = append(lines, narrationUnknownEvent(event))
				lastHorse = -1
				continue
			}
			if event.HorseID == lastHorse {
				name = "同馬"
			}
			lastHorse = event.HorseID
			occurrence := seen[key]
			seen[key]++
			lines = append(lines, fmt.Sprintf(templates[narrationChoice(c.ID, event.Phase, event.Type, event.HorseID, occurrence, len(templates))], name))
		}
		if count == 0 && legacyEvidence {
			lines = append(lines, "この区間の公開イベント記録はありません。")
		}
		// 見出しと導入文だけなら空にする。公開ペースだけの中盤は残す。
		if len(lines) == 2 {
			blocks = append(blocks, "")
			continue
		}
		blocks = append(blocks, strings.Join(lines, "\n"))
	}
	for _, event := range c.Result.Events {
		knownPhase := false
		for _, phase := range narrationPhases {
			if event.Phase == phase.key {
				knownPhase = true
				break
			}
		}
		if !knownPhase {
			last := len(blocks) - 1
			if blocks[last] != "" {
				blocks[last] += "\n"
			}
			blocks[last] += narrationUnknownEvent(event)
		}
	}
	return blocks
}

// Public messages retain the complete finish order by dropping whole narration
// blocks when Discord's aggregate embed limit would otherwise be exceeded.
func racingPublicNarration(stage string, card usecase.PublicRacingCard, final bool) string {
	const maxUnits = 5900
	if card.Cancelled || card.Result == nil {
		return stage
	}

	// Reserve space using the same final result at every stage. This keeps
	// earlier visible blocks in place even when the final result is long.
	stages := racingNarrationStages(card)
	complete := stages[len(stages)-1]
	resultStart := strings.LastIndex(complete, "\n\n**確定着順**\n")
	if resultStart < 0 {
		return stage
	}
	result := complete[resultStart:]
	heading := fmt.Sprintf("**%s** | %s", card.Name, card.ID)
	omission := "\n\n実況の一部を省略しました。競走 `" + card.ID + "` の全実況は /race result で確認できます。"
	budget := maxUnits - len(utf16.Encode([]rune(heading+omission+result)))

	out := heading
	omitted := false
	for _, block := range strings.Split(stage, "\n\n")[1:] {
		if strings.HasPrefix(block, "**確定着順**") {
			break
		}
		units := len(utf16.Encode([]rune("\n\n" + block)))
		if units > budget {
			omitted = true
			break
		}
		out += "\n\n" + block
		budget -= units
	}
	if omitted {
		out += omission
	}
	if final {
		out += result
	}
	return out
}

// racingNarrationPages chunks the complete deterministic result for private
// interaction responses without splitting UTF-16 surrogate pairs.
func racingNarrationPages(card usecase.PublicRacingCard) []string {
	stages := racingNarrationStages(card)
	if len(stages) == 0 {
		return []string{racingResult(card)}
	}
	text := stages[len(stages)-1]
	var pages []string
	var part strings.Builder
	units := 0
	for _, r := range text {
		size := 1
		if r > 0xffff {
			size = 2
		}
		if units+size > 1700 {
			pages = append(pages, part.String())
			part.Reset()
			units = 0
		}
		part.WriteRune(r)
		units += size
	}
	if part.Len() > 0 {
		pages = append(pages, part.String())
	}
	return pages
}
