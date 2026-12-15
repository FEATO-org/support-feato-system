package interfaces

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type racingCourseGuide struct {
	short, title, overview, styles, abilities string
}

var racingCourseGuides = map[int]racingCourseGuide{
	1: {"連邦", "末脚と瞬発力", "全6競馬場の中で最も長い直線を有する競馬場。コーナーが緩やかで、各馬が持ち味を発揮しやすいコースとなっています。\n\n長い直線では後方からでも挽回する余地が大きく、優れた末脚を持つ差し馬や追込馬にも注目したい舞台。逃げ・先行馬には最後までスピードを維持する力が求められます。\n\n直線には緩い坂もあり、瞬発力だけでなく、最後まで伸び続けるための余力も重要です。", "差し・追込", "スピード・パワー・スタミナ"},
	2: {"皇国", "急坂と底力", "ゴール前に全6競馬場の中で最も厳しい坂を備える競馬場。ゴール前の坂は追加の体力消耗に関係します。\n\n直線に入るまでの展開や、最後まで脚を使うための余力に注目したい舞台。パワーや粘り強さを備えた馬にも目を向けたいところです。\n\n最長3600mの競走も開催され、長距離戦ではスタミナが一層重要となります。", "先行・差し（余力重視）", "パワー・スタミナ・根性"},
	3: {"八洲", "小回りと器用さ", "急なコーナーと短い直線を特徴とする小回りの競馬場。コーナーを巧みに立ち回り、直線に入るまでに好位置を確保することが重要です。\n\n最終直線が短く、後方からの挽回には工夫が必要。逃げ馬や先行馬に注目しつつ、コーナーへの対応に優れた馬の動きも見たい舞台です。\n\n坂がない一方で、急なコーナーへの対応が求められるため、器用さとパワーを兼ね備えた馬に注目したいところです。", "逃げ・先行", "賢さ・パワー・スピード"},
	4: {"アメスト", "先行力と位置取り", "全6競馬場の中で最も短い最終直線を持つ競馬場。急なコーナーと平坦なコースを特徴としています。\n\n直線での位置変動の幅が小さく、直線に入る前の位置取りに注目です。差し馬や追込馬の進出も見たいところです。\n\n唯一1000mの競走が開催される競馬場でもあり、短距離戦では序盤のスピードにも注目したい舞台です。", "逃げ・先行", "スピード・賢さ・パワー"},
	5: {"東亜", "スピードと総合力", "標準的なコーナーと平坦なコースを備える競馬場。急坂や急カーブといった特殊な要素が少なく、各馬の基礎能力に注目したい舞台です。\n\n直線はやや短めですが、後方からの挽回も可能です。前方でスピードを維持する馬と、直線で末脚を繰り出す馬の双方に注目したいところです。\n\nコース固有の特徴だけでなく、距離や当日の馬場状態、各馬の調子、出走馬の脚質構成を総合的に判断したい舞台です。", "特定脚質への偏りは小さい想定", "スピード・距離に応じた総合力"},
	6: {"東日本", "持久力と持続力", "レース中盤に坂を備え、さらに比較的長い最終直線を有する競馬場。序盤から中盤にかけての体力配分と、直線でのスピードの持続が重要です。\n\n中盤の坂で体力を消耗した馬は、長い直線で失速する可能性があります。前半から積極的に飛ばす馬にはスタミナが求められ、後方で脚を温存した馬にも注目です。\n\n中長距離戦では、瞬間的な速さだけでなく、長く良い脚を使える馬に注目したいところです。", "先行・差し（持続力重視）", "スタミナ・パワー・スピード"},
}

const racingCourseNote = "脚質・能力の解説はコース特性に基づく参考情報です。実際の勝率を示すものではありません。"

type racingCourseReader interface {
	Courses(context.Context) ([]usecase.RacingCourse, error)
	CourseForRace(context.Context, string) (usecase.RacingCourseContext, error)
}

func racingCourseReaderFor(s *RacingDiscord) (racingCourseReader, error) {
	reader, ok := s.reader.(racingCourseReader)
	if !ok {
		return nil, usecase.ErrFinanceState
	}
	return reader, nil
}

func racingCourseDirection(direction string) string {
	switch direction {
	case "left":
		return "左回り"
	case "right":
		return "右回り"
	default:
		return "不明"
	}
}

func racingCourseFeatures(course usecase.RacingCourse) (string, string) {
	corner := map[string]string{"gentle": "緩やか", "normal": "標準", "sharp": "急"}[course.Corner]
	slope := map[string]string{"straight_weak": "直線に弱い坂", "finish_strong": "ゴール前に強い坂", "flat": "平坦", "middle_medium": "中盤に中程度の坂"}[course.Slope]
	if corner == "" {
		corner = "不明"
	}
	if slope == "" {
		slope = "不明"
	}
	return corner, slope
}

func racingCourseDetail(course usecase.RacingCourse, race *usecase.RacingCourseContext) (string, error) {
	guide, ok := racingCourseGuides[course.ID]
	if !ok {
		return "", usecase.ErrFinanceMissing
	}
	corner, slope := racingCourseFeatures(course)
	distances := make([]string, 0, len(course.Distances))
	for _, d := range course.Distances {
		distances = append(distances, strconv.Itoa(d))
	}
	if len(distances) == 0 {
		distances = []string{"不明"}
	}
	name, surface, straight := course.Name, course.Surface, "不明"
	if name == "" {
		name = "名称不明"
	}
	if surface == "" {
		surface = "馬場種別 不明"
	}
	if course.Straight > 0 {
		straight = fmt.Sprintf("%dm", course.Straight)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "**%s — %s**\n%s｜%s｜最終直線 %s\nコーナー %s｜坂 %s\n開催距離 %s m\n\n**現在の一般ガイド**\n%s\n\n注目脚質（参考） %s\n注目能力（参考） %s\n\n%s", name, guide.title, surface, racingCourseDirection(course.Direction), straight, corner, slope, strings.Join(distances, "・"), guide.overview, guide.styles, guide.abilities, racingCourseNote)
	if race != nil {
		distance := "不明"
		if race.Distance > 0 {
			distance = fmt.Sprintf("%dm", race.Distance)
		}
		fmt.Fprintf(&b, "\n\n**対象競走** %s\n距離 %s｜馬場 %s", race.RaceID, distance, racingGoing(race.Going))
		if !race.Frozen {
			b.WriteString("\n当時の競馬場諸元の保存がないため、番組に紐づくマスターを表示しています。")
		}
		if race.DiffersFromCurrent {
			b.WriteString("\nこの競走の競馬場諸元は現在のガイドと異なります。")
		}
	}
	return b.String(), nil
}

func (s *RacingDiscord) courseList(ctx context.Context, actor racingActor, race string) (string, []discordgo.MessageComponent, error) {
	reader, err := racingCourseReaderFor(s)
	if err != nil {
		return "", nil, err
	}
	courses, err := reader.Courses(ctx)
	if err != nil {
		return "", nil, err
	}
	var lines []string
	var options []discordgo.SelectMenuOption
	for _, course := range courses {
		guide, ok := racingCourseGuides[course.ID]
		if !ok {
			continue
		}
		lines = append(lines, fmt.Sprintf("%s｜%s｜直線 %dm｜%s", course.Name, racingCourseDirection(course.Direction), course.Straight, guide.title))
		options = append(options, discordgo.SelectMenuOption{Label: course.Name, Value: strconv.Itoa(course.ID)})
	}
	if len(options) == 0 {
		return "", nil, usecase.ErrFinanceMissing
	}
	id, err := s.flowToken(racingPrompt{actor: actor, action: "course:select", race: race})
	if err != nil {
		return "", nil, err
	}
	menu := discordgo.SelectMenu{CustomID: id, Placeholder: "競馬場を選択", MaxValues: 1, Options: options}
	return "**競馬場ガイド**\n" + strings.Join(lines, "\n") + "\n\n" + racingCourseNote,
		[]discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{menu}}}, nil
}

func (s *RacingDiscord) showCourse(ctx context.Context, actor racingActor, id int, race string) (string, []discordgo.MessageComponent, error) {
	reader, err := racingCourseReaderFor(s)
	if err != nil {
		return "", nil, err
	}
	if _, ok := racingCourseGuides[id]; !ok {
		return "", nil, usecase.ErrFinanceState
	}
	var course usecase.RacingCourse
	var raceContext *usecase.RacingCourseContext
	if race != "" {
		saved, e := reader.CourseForRace(ctx, race)
		if e != nil {
			return "", nil, e
		}
		if saved.Course.ID == id {
			course, raceContext = saved.Course, &saved
		}
	}
	if course.ID == 0 {
		courses, e := reader.Courses(ctx)
		if e != nil {
			return "", nil, e
		}
		for _, current := range courses {
			if current.ID == id {
				course = current
				break
			}
		}
	}
	if course.ID == 0 {
		return "", nil, usecase.ErrFinanceMissing
	}
	return s.renderCourse(actor, course, raceContext, race)
}

func (s *RacingDiscord) renderCourse(actor racingActor, course usecase.RacingCourse, raceContext *usecase.RacingCourseContext, race string) (string, []discordgo.MessageComponent, error) {
	body, err := racingCourseDetail(course, raceContext)
	if err != nil {
		return "", nil, err
	}
	token, err := s.flowToken(racingPrompt{actor: actor, action: "course:list", race: race})
	if err != nil {
		return "", nil, err
	}
	buttons := []discordgo.MessageComponent{discordgo.Button{Label: "競馬場一覧", Style: discordgo.SecondaryButton, CustomID: token}}
	// 新聞導入前の出走表にも「競馬場詳細」はある。投稿を書き換えず、
	// 当該場の競走指定画面からだけ元の競走の新聞へ進めるようにする。
	if raceContext != nil && raceContext.RaceID == race && validRacingPublicRace(race) {
		id, err := s.flowToken(paperStart(actor, race))
		if err != nil {
			return "", nil, err
		}
		buttons = append(buttons, discordgo.Button{Label: "競馬新聞", Style: discordgo.SecondaryButton, CustomID: id})
	}
	return body, []discordgo.MessageComponent{discordgo.ActionsRow{Components: buttons}}, nil
}

func (s *RacingDiscord) raceCourse(ctx context.Context, actor racingActor, race string) (string, []discordgo.MessageComponent, error) {
	reader, err := racingCourseReaderFor(s)
	if err != nil {
		return "", nil, err
	}
	saved, err := reader.CourseForRace(ctx, race)
	if err != nil {
		return "", nil, err
	}
	return s.renderCourse(actor, saved.Course, &saved, race)
}

func (s *RacingDiscord) handleCoursePrompt(ctx context.Context, p racingPrompt, value string) (string, []discordgo.MessageComponent, error) {
	switch p.action {
	case "course:list":
		return s.courseList(ctx, p.actor, p.race)
	case "course:select":
		id, err := strconv.Atoi(value)
		if err != nil || strconv.Itoa(id) != value {
			return "", nil, errRacingPrompt
		}
		return s.showCourse(ctx, p.actor, id, p.race)
	default:
		return "", nil, errRacingPrompt
	}
}

func racingCourseOption() *discordgo.ApplicationCommandOption {
	option := &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionString, Name: "name", Description: "競馬場"}
	for id := 1; id <= 6; id++ {
		option.Choices = append(option.Choices, &discordgo.ApplicationCommandOptionChoice{Name: racingCourseGuides[id].short, Value: strconv.Itoa(id)})
	}
	return option
}
