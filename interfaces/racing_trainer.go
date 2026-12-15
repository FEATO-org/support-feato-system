package interfaces

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

const (
	trainerSummary  = "trainer:summary"
	trainerRoster   = "trainer:roster"
	trainerTrack    = "trainer:track"
	trainerRest     = "trainer:rest"
	trainerComments = "trainer:comments"
)

type racingTrainerReader interface {
	TrainerProfiles(context.Context, string) (usecase.RacingTrainerProfiles, error)
}

func (s *RacingDiscord) showTrainer(ctx context.Context, p racingPrompt) (string, []discordgo.MessageComponent, error) {
	reader, ok := s.reader.(racingTrainerReader)
	if !ok || p.trainer < 1 || p.race != "" && !validRacingPublicRace(p.race) ||
		p.alias != horseAll && p.alias != horseRecent {
		return "", nil, usecase.ErrFinanceState
	}
	batch, err := reader.TrainerProfiles(ctx, p.race)
	if err != nil {
		return "", nil, err
	}
	return s.renderTrainer(batch, p)
}

// 競馬新聞や出走表からも同じ公開バッチをそのまま渡せる。名前ではなく担当IDを照合する。
func (s *RacingDiscord) renderTrainer(batch usecase.RacingTrainerProfiles, p racingPrompt) (string, []discordgo.MessageComponent, error) {
	t, found := batch.Trainer(p.trainer)
	if !found || batch.RaceID != p.race {
		return "", nil, usecase.ErrFinanceMissing
	}
	body, pages, err := racingTrainerText(batch, t, p)
	if err != nil {
		return "", nil, err
	}
	var controls []discordgo.MessageComponent
	add := func(action, label, period string, page int64) error {
		id, err := s.flowToken(racingPrompt{actor: p.actor, action: action, race: batch.RaceID, trainer: t.ID, alias: period, cursor: page, paper: p.paper})
		if err != nil {
			return err
		}
		controls = append(controls, discordgo.Button{Label: label, Style: discordgo.SecondaryButton, CustomID: id})
		return nil
	}
	for _, tab := range []struct{ action, label string }{
		{trainerSummary, "近走・ゲート"}, {trainerRoster, "担当馬別"}, {trainerTrack, "距離・馬場"},
		{trainerRest, "競馬場・間隔"}, {trainerComments, "調子コメント別"},
	} {
		if tab.action != p.action {
			if err := add(tab.action, tab.label, p.alias, 0); err != nil {
				return "", nil, err
			}
		}
	}
	other := horseRecent
	if p.alias == horseRecent {
		other = horseAll
	}
	if err := add(p.action, other+"に切替", other, 0); err != nil {
		return "", nil, err
	}
	rows := entryTabRows(p, controls)
	controls = nil
	if p.cursor > 0 {
		if err := add(p.action, "前のページ", p.alias, p.cursor-1); err != nil {
			return "", nil, err
		}
	}
	if p.cursor+1 < int64(pages) {
		if err := add(p.action, "次のページ", p.alias, p.cursor+1); err != nil {
			return "", nil, err
		}
	}
	if len(controls) > 0 {
		rows = append(rows, discordgo.ActionsRow{Components: controls})
	}
	if p.paper != nil {
		// 「担当馬別」の過去の所属馬も、当該競走で担当していなければ選べない。
		batch.Horses = batch.Assigned(t.ID)
		menu, err := s.entryMenu(p, entryAssigned, "今回の担当馬を選択", racingEntryOptions(batch, false))
		if err != nil {
			return "", nil, err
		}
		rows = append(rows, menu)
	}
	return s.withEntryLinks(p, body, rows)
}

func racingTrainerText(batch usecase.RacingTrainerProfiles, t usecase.RacingTrainerProfile, p racingPrompt) (string, int, error) {
	stats, all := t.Total, batch.AllStables.Total
	if p.alias == horseRecent {
		stats, all = t.FourWeeks, batch.AllStables.FourWeeks
	}
	horses := batch.Assigned(t.ID)
	var b strings.Builder
	fmt.Fprintf(&b, "**%s**（調教師ID %d）｜%s\n", racingSafeDisplayName(t.Name), t.ID, t.Type.Label())
	boundary := "現在のプロフィール"
	if batch.RaceID != "" {
		boundary = "発売時点"
		if batch.Provisional {
			boundary = "未発売・暫定"
		}
		var numbers []string
		for _, h := range horses {
			if h.Target == nil {
				return "", 0, usecase.ErrFinanceMissing
			}
			numbers = append(numbers, fmt.Sprintf("%d番", h.Target.Number))
		}
		if len(numbers) == 0 {
			return "", 0, usecase.ErrFinanceMissing
		}
		fmt.Fprintf(&b, "**対象 %s**｜今回担当 %s\n%s\n", batch.RaceID, strings.Join(numbers, "・"),
			horseRaceText(racingSafeDisplayName(batch.RaceName), batch.Grade, *horses[0].Target))
	}
	fmt.Fprintf(&b, "%s：%s｜**%s**", boundary, batch.AsOf.In(usecase.RacingJST()).Format("2006/01/02 15:04 JST"), p.alias)
	if p.alias == horseRecent {
		fmt.Fprintf(&b, "（%sから）", batch.FourWeeks.From.In(usecase.RacingJST()).Format("01/02"))
	}
	if batch.MissingConfirmation > 0 {
		fmt.Fprintf(&b, "\n確定時刻不明の旧競走を%d件除外（全体）。", batch.MissingConfirmation)
	}
	b.WriteString("\n\n" + horseLegend + "\n")
	if p.action == trainerSummary {
		if p.cursor != 0 {
			return "", 0, errRacingPrompt
		}
		writeTrainerSummary(&b, t, stats, all, p.alias, batch.RacingAsOf)
		return b.String(), 1, nil
	}
	header, lines, err := trainerStatLines(p.action, batch.RacingAsOf, horses, stats)
	if err != nil {
		return "", 0, err
	}
	// 同一馬・コメントを途中で分割せず、将来の転厩・コメント版追加でも省略しない。
	pages := []string{""}
	units := 0
	for _, line := range lines {
		n := len(utf16.Encode([]rune(line)))
		if n > 3200 {
			return "", 0, usecase.ErrFinanceInvariant
		}
		if units+n > 3200 {
			pages = append(pages, "")
			units = 0
		}
		pages[len(pages)-1] += line
		units += n
	}
	if p.cursor < 0 || p.cursor >= int64(len(pages)) {
		return "", 0, errRacingPrompt
	}
	fmt.Fprintf(&b, "\n**%s**", header)
	if len(pages) > 1 {
		fmt.Fprintf(&b, "　%d / %d ページ", p.cursor+1, len(pages))
	}
	if batch.RaceID != "" && p.action != trainerRoster {
		b.WriteString("\n★は今回の担当馬に該当する条件。各項目は独立した集計です。")
	}
	if len(lines) == 0 {
		b.WriteString("\n記録はありません。")
	}
	b.WriteString("\n" + pages[p.cursor])
	return b.String(), len(pages), nil
}

func writeTrainerSummary(b *strings.Builder, t usecase.RacingTrainerProfile, stats, all usecase.RacingTrainerPerformance, period string, scope usecase.RacingAsOf) {
	b.WriteString("同じ競走の担当2頭は延べ2走です。\n")
	for _, row := range []struct {
		label string
		stats usecase.RacingTrainerPerformance
	}{{horseAll, t.Total}, {"当週を含む直近4週", t.FourWeeks}} {
		fmt.Fprintf(b, "\n**%s**　%s\n", row.label, horseRecord(row.stats.RacingRecord))
		fmt.Fprintf(b, "重賞：G1 %d勝・G2 %d勝・G3 %d勝\n", row.stats.Grades["G1"], row.stats.Grades["G2"], row.stats.Grades["G3"])
	}
	fmt.Fprintf(b, "\n**ゲート（%s）**\n%s\n", period, trainerGateText(stats))
	fmt.Fprintf(b, "\n**全厩舎の延べ出走（%s）**　%s\n%s\n", period, horseRecord(all.RacingRecord), trainerGateText(all))
	b.WriteString("所属馬や階級の構成が異なるため、差をそのまま調教師の効果とはみなせません。\n")
	fmt.Fprintf(b, "\n**直近5走（%s）**\n", period)
	if stats.Starts == 0 {
		b.WriteString("成立した出走はありません。")
	}
	for _, r := range t.Recent {
		if period == horseRecent && r.Start.Before(scope.FourWeeks.From) {
			continue
		}
		prefix := ""
		if r.Generated {
			prefix = "生成履歴・"
		} else if r.ScheduledOnly {
			prefix = "予定時刻・"
		}
		fmt.Fprintf(b, "%s%s %s｜%s（馬ID %d、D%d） %d着/%d頭 %s\n",
			prefix, racingTime(r.Start), r.RaceID, racingSafeDisplayName(r.Horse), r.HorseID, r.HorseDivision, r.Rank, r.Field, r.Gap)
	}
}

// 新聞の簡易表示にも同じ分母と欠測表示を使う。
func trainerDelayText(stats usecase.RacingTrainerPerformance) string {
	g := stats.Gate
	if g.Observed == 0 {
		return fmt.Sprintf("出遅れ率 N/A（観測0走）・未観測%d走", stats.Starts)
	}
	source := ""
	if g.Generated != 0 {
		source = fmt.Sprintf("（通常%d・生成%d）", g.Observed-g.Generated, g.Generated)
	}
	return fmt.Sprintf("出遅れ率 %s（%d/%d走%s）%s・未観測%d走", racingRate(g.DelayRate()),
		g.Delayed, g.Observed, horseSample(g.Observed), source, stats.Starts-g.Observed)
}

func trainerGateText(stats usecase.RacingTrainerPerformance) string {
	g := stats.Gate
	mean, recovery := "N/A（秒数有効0走）", "N/A（判定0走）"
	if seconds := g.MeanDelaySeconds(); seconds != nil {
		mean = fmt.Sprintf("%.2f秒（秒数有効%d走%s）", *seconds, g.Timed, horseSample(g.Timed))
	}
	if rate := g.RecoveryRate(); rate != nil {
		recovery = fmt.Sprintf("%s（成功%d/判定%d走%s）", racingRate(rate), g.Recovered, g.RecoveryAttempts, horseSample(g.RecoveryAttempts))
	}
	return trainerDelayText(stats) + "\n平均出遅れ " + mean + "｜復帰率 " + recovery
}

// 担当馬が複数なら、今回該当する全ての間隔・所属D・コメントを独立に示す。
func trainerStatLines(tab string, scope usecase.RacingAsOf, horses []usecase.RacingProfile, stats usecase.RacingTrainerPerformance) (string, []string, error) {
	var lines []string
	add := func(label string, record usecase.RacingRecord, active bool) {
		if active {
			label = "★" + label
		}
		lines = append(lines, fmt.Sprintf("**%s**　%s\n", label, horseRecord(record)))
	}
	var target usecase.RacingTerms
	if scope.RaceID != "" {
		target = *horses[0].Target
	}
	switch tab {
	case trainerRoster:
		d := map[int]int{}
		seen := map[int]bool{}
		for _, h := range horses {
			d[h.Division]++
			seen[h.ID] = true
			label := fmt.Sprintf("%s（馬ID %d、D%d）", racingSafeDisplayName(h.Name), h.ID, h.Division)
			if h.Target != nil {
				label = fmt.Sprintf("%d番 %s｜%s", h.Target.Number, label, horseInterval(*h.Target))
			}
			add(label, stats.ByHorse[h.ID].RacingRecord, false)
		}
		for _, id := range horseSortedKeys(stats.ByHorse) {
			if !seen[id] {
				h := stats.ByHorse[id]
				add(fmt.Sprintf("ほかの担当歴：%s（馬ID %d）", racingSafeDisplayName(h.Name), id), h.RacingRecord, false)
			}
		}
		label := "現在の所属馬"
		if scope.RaceID != "" {
			label = "今回の担当馬"
		}
		return fmt.Sprintf("%s %d頭（D1 %d頭・D2 %d頭）｜当厩舎での戦績", label, len(horses), d[1], d[2]), lines, nil
	case trainerTrack:
		for i, name := range []string{"短距離", "マイル", "中距離", "長距離"} {
			add(name, stats.ByDistance[i], target.DistanceGroup() == i)
		}
		for _, k := range []string{"left", "right"} {
			add(racingCourseDirection(k), stats.ByDirection[k], k == target.Direction)
		}
		for _, k := range []string{"good", "yielding", "soft", "heavy"} {
			add(racingGoing(k), stats.ByGoing[k], k == target.Going)
		}
		for _, row := range []struct {
			label  string
			record usecase.RacingRecord
		}{{"距離不明", stats.ByDistance[-1]}, {"回り不明", stats.ByDirection[""]}, {"馬場不明", stats.ByGoing[""]}} {
			if row.record.Starts > 0 {
				add(row.label, row.record, false)
			}
		}
		add("天候不明", stats.ByWeather[""], false)
		meters := horseSortedKeys(stats.ByMeters)
		if target.Distance > 0 && !slices.Contains(meters, target.Distance) {
			meters = append(meters, target.Distance)
			slices.Sort(meters)
		}
		for _, m := range meters {
			if m > 0 {
				add(fmt.Sprintf("%dm", m), stats.ByMeters[m], m == target.Distance)
			}
		}
		return "距離・回り・馬場・天候", lines, nil
	case trainerRest:
		for _, id := range horseSortedKeys(scope.CourseNames) {
			add(racingSafeDisplayName(scope.CourseNames[id]), stats.ByCourse[id], id == target.CourseID)
		}
		for _, div := range []int{1, 2} {
			add(fmt.Sprintf("競走DIV.%d", div), stats.ByDivision[div], div == target.RaceDivision)
			add(fmt.Sprintf("当時の所属D%d", div), stats.ByHorseDivision[div], slices.ContainsFunc(horses, func(h usecase.RacingProfile) bool {
				return h.Target != nil && h.Division == div
			}))
		}
		for _, rest := range horseRestLabels {
			add("間隔："+rest.label, stats.ByRest[rest.key], rest.key != "" && slices.ContainsFunc(horses, func(h usecase.RacingProfile) bool {
				return h.Target != nil && h.Target.Rest == rest.key
			}))
		}
		return "競馬場・階級・出走間隔", lines, nil
	case trainerComments:
		// 今回初めて出た文言も、対応する版の未出走として表示する。
		type comment struct{ version, text string }
		matched := map[comment]bool{}
		for version, texts := range stats.ByComment {
			for text := range texts {
				matched[comment{version, text}] = false
			}
		}
		for _, h := range horses {
			if h.Target != nil && h.Target.Comment != "" {
				matched[comment{h.Target.CommentVersion, h.Target.Comment}] = true
			}
		}
		keys := slices.SortedFunc(maps.Keys(matched), func(a, b comment) int {
			if a.version != b.version {
				return strings.Compare(a.version, b.version)
			}
			return strings.Compare(a.text, b.text)
		})
		for _, key := range keys {
			label := "コメント未記録"
			if key.text != "" {
				v := "版不明"
				if key.version != "" {
					v = "版" + racingSafeDisplayName(key.version)
				}
				label = racingSafeDisplayName(key.text) + "（" + v + "）"
			}
			add(label, stats.ByComment[key.version][key.text], matched[key])
		}
		return "当時の公開コメント別", lines, nil
	default:
		return "", nil, errRacingPrompt
	}
}
