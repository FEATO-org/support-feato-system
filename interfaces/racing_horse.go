package interfaces

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

const (
	horseAll     = "通算"
	horseRecent  = "直近4週"
	horseSummary = "horse:summary"
	horseTrack   = "horse:track"
	horseRest    = "horse:rest"
)

type racingHorseReader interface {
	HorseProfiles(context.Context, string) (usecase.RacingHorseProfiles, error)
}

func (s *RacingDiscord) showHorse(ctx context.Context, p racingPrompt) (string, []discordgo.MessageComponent, error) {
	reader, ok := s.reader.(racingHorseReader)
	if !ok || p.horse < 1 || p.race != "" && !validRacingPublicRace(p.race) ||
		p.alias != horseAll && p.alias != horseRecent {
		return "", nil, usecase.ErrFinanceState
	}
	var batch usecase.RacingHorseProfiles
	var err error
	if current, ok := reader.(interface {
		CurrentHorseProfiles(context.Context) (usecase.RacingHorseProfiles, error)
	}); ok && p.race == "" {
		batch, err = current.CurrentHorseProfiles(ctx)
	} else {
		batch, err = reader.HorseProfiles(ctx, p.race)
	}
	if err != nil {
		return "", nil, err
	}
	h, found := batch.Horse(p.horse)
	if !found || batch.RaceID != p.race {
		return "", nil, usecase.ErrFinanceMissing
	}
	return s.renderHorse(batch.RacingAsOf, h, p)
}

// All controls share the same actor, horse, period and original race. A fresh
// read on a provisional page automatically adopts the opening boundary.
func (s *RacingDiscord) renderHorse(scope usecase.RacingAsOf, h usecase.RacingProfile, p racingPrompt) (string, []discordgo.MessageComponent, error) {
	body, err := racingHorseText(scope, h, p.action, p.alias)
	if err != nil {
		return "", nil, err
	}
	other := horseRecent
	if p.alias == horseRecent {
		other = horseAll
	}
	var buttons []discordgo.MessageComponent
	if h.Owner.ID > 0 {
		token, err := s.flowToken(racingPrompt{actor: p.actor, action: "owner:page", horse: h.Owner.ID, cursor: 1})
		if err != nil {
			return "", nil, err
		}
		buttons = append(buttons, discordgo.Button{Label: "馬主詳細（現在）", Style: discordgo.SecondaryButton, CustomID: token})
	}
	for _, tab := range []struct{ action, label, period string }{
		{horseSummary, "近走・脚質", p.alias}, {horseTrack, "距離・馬場", p.alias},
		{horseRest, "競馬場・間隔", p.alias}, {p.action, other + "に切替", other},
		{pedigreeByRaceHorse, "血統表（現在）", ""},
	} {
		if _, ok := s.reader.(pedigreeReader); tab.action == pedigreeByRaceHorse && !ok {
			continue
		}
		if tab.action == p.action && tab.period == p.alias {
			continue
		}
		id, err := s.flowToken(racingPrompt{actor: p.actor, action: tab.action, race: scope.RaceID, horse: h.ID, alias: tab.period})
		if err != nil {
			return "", nil, err
		}
		buttons = append(buttons, discordgo.Button{Label: tab.label, Style: discordgo.SecondaryButton, CustomID: id})
	}
	return body, []discordgo.MessageComponent{discordgo.ActionsRow{Components: buttons}}, nil
}

func horseSample(n int) string {
	if n < 5 {
		return "・参考"
	}
	return ""
}

func horseRecord(r usecase.RacingRecord) string {
	if r.Starts == 0 {
		return "未出走（N/A）"
	}
	source := fmt.Sprintf("%d走%s", r.Starts, horseSample(r.Starts))
	if r.Generated != 0 {
		source += fmt.Sprintf("（通常%d・生成%d）", r.Starts-r.Generated, r.Generated)
	}
	rates := r.Rates()
	place := racingRate(rates.Place)
	if r.PlaceStarts != 0 {
		place += fmt.Sprintf("（%d/%d%s）", r.PlaceHits, r.PlaceStarts, horseSample(r.PlaceStarts))
	}
	return fmt.Sprintf("%s｜%d-%d-%d-%d\n%s / %s / %s / %s", source,
		r.Wins, r.Seconds, r.Thirds, r.Others, racingRate(rates.Win), racingRate(rates.TopTwo), racingRate(rates.TopThree), place)
}

var horseRestLabels = []struct {
	key   racing.RestInterval
	label string
}{
	{racing.RestDebut, "初出走"}, {racing.RestShort, "2日未満"}, {racing.RestStandard, "2〜5日"},
	{racing.RestMedium, "5日超〜7日"}, {racing.RestLong, "7日超〜14日"}, {racing.RestExtended, "14日超"}, {"", "不明"},
}

func horseInterval(t usecase.RacingTerms) string {
	if t.Rest == racing.RestDebut {
		return "初出走"
	}
	if t.Interval <= 0 {
		return "間隔不明"
	}
	d := t.Interval
	return fmt.Sprintf("前走から%d日%d時間%d分", d/(24*time.Hour), d/time.Hour%24, d/time.Minute%60)
}

func horseRaceText(name, grade string, t usecase.RacingTerms) string {
	if name == "" {
		name = "名称なし"
	}
	if grade != "" && grade != "none" {
		name += "（" + grade + "）"
	}
	weather := t.Weather
	if weather == "" {
		weather = "不明"
	}
	return fmt.Sprintf("%s DIV.%d｜%s %dm %s %s｜天候%s", name, t.RaceDivision, t.Course,
		t.Distance, racingCourseDirection(t.Direction), racingGoing(t.Going), weather)
}

func horsePriceText(t usecase.RacingTerms) string {
	odds := "N/A"
	if t.OddsTenths >= 10 && t.OddsRank > 0 {
		odds = fmt.Sprintf("%s倍（%d位）", racingOdds(t.OddsTenths), t.OddsRank)
	}
	evaluation, comment := t.Evaluation, t.Comment
	if evaluation == "" {
		evaluation = "不明"
	}
	if comment == "" {
		comment = "コメントなし"
	}
	return fmt.Sprintf("評価%s｜%s｜単勝 %s", evaluation, comment, odds)
}

var horseStyles = [...]string{"逃げ", "先行", "差し", "追込"}

func horseStyleText(stats usecase.RacingPerformance) string {
	s := stats.Styles
	if s.Observed == 0 {
		return fmt.Sprintf("序盤脚質：未観測（対象%d走）", stats.Starts)
	}
	var leaders, counts []string
	for _, i := range s.Leaders() {
		leaders = append(leaders, horseStyles[i])
	}
	for i, n := range s.Counts {
		counts = append(counts, fmt.Sprintf("%s%d", horseStyles[i], n))
	}
	tie := ""
	if len(leaders) > 1 {
		tie = "（同率）"
	}
	return fmt.Sprintf("序盤脚質：最多 %s%s｜観測%d走%s・未観測%d走\n%s。今回の脚質予測ではありません。",
		strings.Join(leaders, "・"), tie, s.Observed, horseSample(s.Observed), stats.Starts-s.Observed, strings.Join(counts, " / "))
}

const horseLegend = "1着-2着-3着-4着以下｜勝率 / 連対率 / 3着内率 / 複勝率\n複勝率は発売時の対象着順に入った回数/判定可能な出走数。5走未満は参考。"

func racingHorseText(scope usecase.RacingAsOf, h usecase.RacingProfile, tab, period string) (string, error) {
	var b strings.Builder
	stats := h.Total
	if period == horseRecent {
		stats = h.FourWeeks
	}
	fmt.Fprintf(&b, "**%s**（馬ID %d）｜%s・所属D%d・調教師 %s（ID %d）\n", h.Name, h.ID, racingSex(h.Sex), h.Division, h.Trainer, h.TrainerID)
	when := "現在"
	if scope.RaceID != "" && !scope.Provisional {
		when = "発売時"
	}
	if h.Owner.ID > 0 {
		fmt.Fprintf(&b, "馬主（%s）：%s（ID %d）\n", when, h.Owner.Name, h.Owner.ID)
	} else if when == "発売時" {
		b.WriteString("馬主（発売時）：記録なし\n")
	}
	if scope.RaceID == "" && h.Parents.ID != 0 {
		fmt.Fprintf(&b, "血統（現在 P%d）：父 %s｜母 %s\n", h.Parents.ID, pedigreeLabel(h.Parents.Sire), pedigreeLabel(h.Parents.Dam))
	}
	boundary := "現在のプロフィール"
	if scope.RaceID != "" {
		if h.Target == nil {
			return "", usecase.ErrFinanceMissing
		}
		boundary = "発売時点"
		if scope.Provisional {
			boundary = "未発売・暫定"
		}
		t := *h.Target
		fmt.Fprintf(&b, "**対象 %s・%d番**｜%s\n%s｜%s\n", scope.RaceID, t.Number, racingTime(scope.Scheduled),
			horseRaceText(scope.RaceName, scope.Grade, t), horseInterval(t))
		if !scope.Provisional {
			b.WriteString(horsePriceText(t) + "\n")
		}
	}
	fmt.Fprintf(&b, "%s：%s｜**%s**", boundary, scope.AsOf.In(usecase.RacingJST()).Format("2006/01/02 15:04 JST"), period)
	if period == horseRecent {
		fmt.Fprintf(&b, "（%sから）", scope.FourWeeks.From.In(usecase.RacingJST()).Format("01/02"))
	}
	if scope.MissingConfirmation != 0 {
		fmt.Fprintf(&b, "\n確定時刻不明の旧競走を%d件除外（全体）。", scope.MissingConfirmation)
	}
	b.WriteString("\n\n" + horseLegend + "\n")
	if tab == horseSummary {
		for _, summary := range []struct {
			label string
			stats usecase.RacingPerformance
		}{
			{horseAll, h.Total}, {"当週を含む直近4週", h.FourWeeks},
		} {
			fmt.Fprintf(&b, "**%s**　%s", summary.label, horseRecord(summary.stats.RacingRecord))
			for _, grade := range []string{"G1", "G2", "G3"} {
				if n := summary.stats.Grades[grade]; n != 0 {
					fmt.Fprintf(&b, "｜%s %d勝", grade, n)
				}
			}
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "\n%s\n\n**直近5走（%s）**\n", horseStyleText(stats), period)
		if stats.Starts == 0 {
			b.WriteString("成立した出走はありません。")
		}
		for _, r := range h.Recent {
			if period == horseRecent && r.Start.Before(scope.FourWeeks.From) {
				continue
			}
			source, gap, style := "", r.Gap, "未観測"
			if r.Generated {
				source = "生成履歴・"
			} else if r.ScheduledOnly {
				source = "予定時刻・"
			}
			if gap == "" {
				gap = "—"
			}
			if r.ObservedStyle != nil && *r.ObservedStyle >= 0 && *r.ObservedStyle < len(horseStyles) {
				style = horseStyles[*r.ObservedStyle]
			}
			if r.Horse != "" && (r.Horse != h.Name || r.TrainerID != h.TrainerID || r.Trainer != h.Trainer || r.HorseDivision != h.Division) {
				fmt.Fprintf(&b, "当時：%s（D%d）・調教師 %s\n", r.Horse, r.HorseDivision, r.Trainer)
			}
			fmt.Fprintf(&b, "%s%s｜%s\n%s\n%d着/%d頭・着差%s｜%s｜%s\n%s\n\n",
				source, r.Start.In(usecase.RacingJST()).Format("2006/01/02 15:04"), r.RaceID,
				horseRaceText(r.Name, r.Grade, r.RacingTerms), r.Rank, r.Field, gap, style,
				horseInterval(r.RacingTerms), horsePriceText(r.RacingTerms))
		}
		b.WriteString("\n単勝順位は固定倍率の低い順（同倍率は1・1・3位）。実投票人気ではありません。")
		return b.String(), nil
	}
	var target usecase.RacingTerms
	if h.Target != nil {
		target = *h.Target
		b.WriteString("★は今回の条件。各項目は別々の集計です。\n")
	}
	line := func(label string, r usecase.RacingRecord, matches bool) {
		if h.Target != nil && matches {
			label = "★" + label
		}
		fmt.Fprintf(&b, "**%s**　%s\n", label, horseRecord(r))
	}
	switch tab {
	case horseTrack:
		for i, label := range []string{"短距離", "マイル", "中距離", "長距離"} {
			line(label, stats.ByDistance[i], i == target.DistanceGroup())
		}
		for _, k := range []string{"left", "right"} {
			line(racingCourseDirection(k), stats.ByDirection[k], k == target.Direction)
		}
		for _, k := range []string{"good", "yielding", "soft", "heavy"} {
			line(racingGoing(k), stats.ByGoing[k], k == target.Going)
		}
		line("天候不明", stats.ByWeather[""], false)
		if r := stats.ByDistance[-1]; r.Starts > 0 {
			line("距離不明", r, false)
		}
		if r := stats.ByGoing[""]; r.Starts > 0 {
			line("馬場不明", r, false)
		}
		if r := stats.ByDirection[""]; r.Starts > 0 {
			line("回り不明", r, false)
		}
		for _, meters := range horseSortedKeys(stats.ByMeters) {
			if meters > 0 {
				line(fmt.Sprintf("%dm", meters), stats.ByMeters[meters], meters == target.Distance)
			}
		}
	case horseRest:
		for _, id := range horseSortedKeys(scope.CourseNames) {
			line(scope.CourseNames[id], stats.ByCourse[id], id == target.CourseID)
		}
		for _, d := range []int{1, 2} {
			line(fmt.Sprintf("競走DIV.%d", d), stats.ByDivision[d], d == target.RaceDivision)
			line(fmt.Sprintf("所属D%d", d), stats.ByHorseDivision[d], d == h.Division)
		}
		for _, rest := range horseRestLabels {
			line("間隔："+rest.label, stats.ByRest[rest.key], rest.key != "" && rest.key == target.Rest)
		}
	default:
		return "", errRacingPrompt
	}
	return b.String(), nil
}

func horseSortedKeys[V any](items map[int]V) []int {
	keys := make([]int, 0, len(items))
	for k := range items {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	return keys
}
