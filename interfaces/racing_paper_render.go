package interfaces

import (
	"fmt"
	"strings"

	"github.com/FEATO-org/support-feato-system/usecase"
)

// 新聞が受け取るのは馬・調教師詳細と同じ公開投影だけ。全馬を馬番順に縦に並べ、
// 長い横表や成績による並べ替えはしない。
func racingPaperText(b usecase.RacingTrainerProfiles, view racingPaperView, period string) (string, error) {
	var out strings.Builder
	t := *b.Horses[0].Target
	t.Course = racingSafeDisplayName(t.Course)
	boundary := "発売時点"
	if b.Provisional {
		boundary = "未発売・暫定"
	}
	compare := view.Section == paperCompare || view.Section == paperStable
	fmt.Fprintf(&out, "**競馬新聞｜%s", view.Section)
	if compare {
		fmt.Fprintf(&out, "・%s", view.Metric)
	}
	fmt.Fprintf(&out, "**　%s\n%s｜%d頭\n%s 発走予定\n%s：%s", b.RaceID,
		horseRaceText(racingSafeDisplayName(b.RaceName), b.Grade, t), len(b.Horses), racingTime(b.Scheduled), boundary,
		b.AsOf.In(usecase.RacingJST()).Format("2006/01/02 15:04 JST"))
	if view.Section == paperCourse {
		// 別の時点でマスターを引き直さず、対象競走の公開諸元と現在の一般解説を分ける。
		course := b.Course
		course.Name = racingSafeDisplayName(course.Name)
		detail, err := racingCourseDetail(course, &usecase.RacingCourseContext{Course: course, RaceID: b.RaceID,
			Distance: t.Distance, Going: t.Going, Frozen: !b.Provisional})
		if err != nil {
			return "", err
		}
		return out.String() + "\n\n今回の諸元は現在の一般ガイドと異なる場合があります。\n" + detail, nil
	}
	fmt.Fprintf(&out, "｜**%s**", period)
	if period == horseRecent {
		fmt.Fprintf(&out, "（%sから）", b.FourWeeks.From.In(usecase.RacingJST()).Format("01/02"))
	}
	if b.MissingConfirmation > 0 {
		fmt.Fprintf(&out, "\n確定時刻不明の旧競走を%d件除外（全体）。", b.MissingConfirmation)
	}
	out.WriteByte('\n')
	switch view.Section {
	case paperCompare, paperStable:
		out.WriteString("条件ごとに別々に集計。全条件一致の成績ではありません。\n率（母数）｜N/A＝該当なし。5走未満は参考。\n")
		if view.Metric == paperPlace {
			out.WriteString("複勝率は発売時の対象着順を確認できた通常開催のみ。3着内率とは異なります。\n")
		}
		if view.Section == paperStable {
			writePaperTrainers(&out, b, view.Metric, period)
			return out.String(), nil
		}
	case paperBasic:
		out.WriteString("近5走は新しい順に着順/頭数を表示。\n")
	case paperForm:
		out.WriteString(horseLegend + "\n")
	case paperStyles:
		out.WriteString(paperStyleField(b, period))
	default:
		return "", errRacingPrompt
	}
	for _, h := range b.Horses {
		terms := *h.Target
		stats := paperPerformance(h, period)
		fmt.Fprintf(&out, "\n**%d番　%s**", terms.Number, racingSafeDisplayName(h.Name))
		switch view.Section {
		case paperCompare:
			if !b.Provisional {
				if terms.Evaluation == "" {
					terms.Evaluation = "不明"
				}
				price := "N/A"
				if terms.OddsTenths >= 10 && terms.OddsRank > 0 {
					price = racingOdds(terms.OddsTenths) + "倍"
				}
				fmt.Fprintf(&out, "｜評価%s・単勝 %s", terms.Evaluation, price)
			}
			out.WriteString("\n" + paperConditions(stats, terms, view.Metric) + "\n")
		case paperBasic:
			if !b.Provisional {
				terms.Comment = racingSafeDisplayName(terms.Comment)
				out.WriteString("\n" + horsePriceText(terms))
			}
			fmt.Fprintf(&out, "\n%s｜近5走 %s\n", horseInterval(terms), paperRecent(h, b.RacingAsOf, period))
		case paperForm:
			out.WriteString("\n" + horseRecord(stats.RacingRecord) + "\n")
		case paperStyles:
			if stats.Generated != 0 {
				fmt.Fprintf(&out, "｜通常%d・生成%d", stats.Starts-stats.Generated, stats.Generated)
			}
			out.WriteString("\n" + horseStyleObservation(stats) + "\n")
		}
	}
	return out.String(), nil
}

func paperPerformance(h usecase.RacingProfile, period string) usecase.RacingPerformance {
	if period == horseRecent {
		return h.FourWeeks
	}
	return h.Total
}

func paperRecent(h usecase.RacingProfile, scope usecase.RacingAsOf, period string) string {
	var ranks []string
	for _, r := range h.Recent {
		if period == horseRecent && r.Start.Before(scope.FourWeeks.From) {
			continue
		}
		label := fmt.Sprintf("%d着/%d頭", r.Rank, r.Field)
		if r.Generated {
			label = "生成" + label
		}
		ranks = append(ranks, label)
	}
	if len(ranks) == 0 {
		return "未出走（N/A）"
	}
	return strings.Join(ranks, "・")
}

// 複勝率だけは当時の発売ルールを確認できた出走が分母。生成履歴は発売実績ではない。
func paperRate(r usecase.RacingRecord, metric string) string {
	rates := r.Rates()
	n, generated, rate := r.Starts, r.Generated, rates.Win
	switch metric {
	case paperTwo:
		rate = rates.TopTwo
	case paperThree:
		rate = rates.TopThree
	case paperPlace:
		n, generated, rate = r.PlaceStarts, 0, rates.Place
	}
	if n == 0 {
		return "N/A（0走）"
	}
	source := ""
	if generated != 0 {
		source = fmt.Sprintf("・通常%d・生成%d", n-generated, generated)
	}
	return fmt.Sprintf("%s（%d走%s%s）", racingRate(rate), n, source, horseSample(n))
}

func paperConditions(stats usecase.RacingPerformance, t usecase.RacingTerms, metric string) string {
	var lines []string
	add := func(label string, r usecase.RacingRecord) {
		lines = append(lines, label+" "+paperRate(r, metric))
	}
	if group := t.DistanceGroup(); group >= 0 {
		add([]string{"短距離", "マイル", "中距離", "長距離"}[group], stats.ByDistance[group])
	} else {
		lines = append(lines, "距離不明")
	}
	if direction := racingCourseDirection(t.Direction); direction != "不明" {
		add(direction, stats.ByDirection[t.Direction])
	} else {
		lines = append(lines, "回り不明")
	}
	if going := racingGoing(t.Going); going != "—" {
		add("馬場"+going, stats.ByGoing[t.Going])
	} else {
		lines = append(lines, "馬場不明")
	}
	// 天候未記録の競走を「天候不明で一致」とは数えない。
	if t.Weather != "" {
		add("天候"+t.Weather, stats.ByWeather[t.Weather])
	}
	return strings.Join(lines, "\n")
}

// 同率最多は1頭として独立に数える。多重加算で出走頭数を超えない。
func paperStyleField(b usecase.RacingTrainerProfiles, period string) string {
	var counts [4]int
	tied, unknown := 0, 0
	for _, h := range b.Horses {
		leaders := paperPerformance(h, period).Styles.Leaders()
		switch len(leaders) {
		case 0:
			unknown++
		case 1:
			counts[leaders[0]]++
		default:
			tied++
		}
	}
	return fmt.Sprintf("過去の序盤脚質の最多別（頭）\n逃げ%d・先行%d・差し%d・追込%d・同率%d・未観測%d\n観測5走未満は参考。今回の脚質予測ではありません。\n",
		counts[0], counts[1], counts[2], counts[3], tied, unknown)
}

func paperNumbers(horses []usecase.RacingProfile) string {
	var numbers []string
	for _, h := range horses {
		numbers = append(numbers, fmt.Sprintf("%d番", h.Target.Number))
	}
	return strings.Join(numbers, "・")
}

func writePaperTrainers(out *strings.Builder, b usecase.RacingTrainerProfiles, metric, period string) {
	out.WriteString("全厩舎は延べ出走で集計。担当馬の違いもあり、率だけで調教師の優劣は決まりません。\n")
	write := func(label string, horses []usecase.RacingProfile, periods usecase.RacingTrainerPeriods) {
		stats := periods.Total
		if period == horseRecent {
			stats = periods.FourWeeks
		}
		t := *horses[0].Target
		fmt.Fprintf(out, "\n**%s**\n全体 %s\n%s\n%s\n", label, paperRate(stats.RacingRecord, metric),
			trainerDelayText(stats), paperConditions(stats.RacingPerformance, t, metric))
		if t.CourseID > 0 {
			fmt.Fprintf(out, "当場 %s\n", paperRate(stats.ByCourse[t.CourseID], metric))
		}
		if t.RaceDivision > 0 {
			fmt.Fprintf(out, "DIV.%d %s\n", t.RaceDivision, paperRate(stats.ByDivision[t.RaceDivision], metric))
		}
		// 同じ担当者に間隔の異なる馬がいる場合も各馬がどの集計に対応するかを示す。
		for _, rest := range horseRestLabels {
			var matched []usecase.RacingProfile
			for _, h := range horses {
				if h.Target.Rest == rest.key {
					matched = append(matched, h)
				}
			}
			if len(matched) == 0 {
				continue
			}
			if rest.key == "" {
				fmt.Fprintf(out, "%s 間隔不明\n", paperNumbers(matched))
			} else {
				fmt.Fprintf(out, "%s 間隔%s %s\n", paperNumbers(matched), rest.label, paperRate(stats.ByRest[rest.key], metric))
			}
		}
	}
	write("全厩舎（延べ）", b.Horses, b.AllStables)
	for _, t := range b.Trainers {
		horses := b.Assigned(t.ID)
		if len(horses) > 0 {
			write(fmt.Sprintf("%s　%s（ID %d・%s）", paperNumbers(horses), racingSafeDisplayName(t.Name), t.ID, t.Type.Label()), horses, t.RacingTrainerPeriods)
		}
	}
	for _, h := range b.Horses {
		if _, ok := b.Trainer(h.TrainerID); !ok {
			fmt.Fprintf(out, "\n%d番　担当調教師不明\n", h.Target.Number)
		}
	}
}
