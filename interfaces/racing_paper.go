package interfaces

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

const (
	paperCompare = "今回条件"
	paperBasic   = "基本情報"
	paperForm    = "戦績"
	paperStyles  = "展開"
	paperCourse  = "コース"
	paperStable  = "調教師"
	paperWin     = "勝率"
	paperTwo     = "連対率"
	paperThree   = "3着内率"
	paperPlace   = "複勝率"
)

var (
	paperSections = []string{paperCompare, paperBasic, paperForm, paperStyles, paperCourse, paperStable}
	paperMetrics  = []string{paperWin, paperTwo, paperThree, paperPlace}
)

// ページと指標はサーバー側の期限付きトークンに保存。期間は馬・調教師詳細と
// 同じ alias を使い、詳細で切り替えた期間を元の新聞に引き継ぐ。
type racingPaperView struct {
	Section, Metric string
	List            string `json:",omitempty"` // 馬・調教師を往復しても最初に開いた選択一覧を保持する。
}

// ボタンとセレクトは提供元の投稿で照合する。Discord の interaction に
// アプリ ID がある場合、別の Bot が作った同名の部品は受理しない。
func racingSourceMessage(i *discordgo.Interaction) bool {
	m := i.Message
	return m != nil && validRacingDiscordID(i.ChannelID) && m.ChannelID == i.ChannelID &&
		(m.GuildID == "" || m.GuildID == i.GuildID) &&
		(i.AppID == "" || m.Author != nil && m.Author.ID == i.AppID)
}

// 公開IDは長期有効なので、書式だけでなく実際の元投稿にあるボタンと照合する。
// SDKが復号したポインター形式と、送信前と同じ値形式の両方を受け付ける。
func racingSourceButton(i *discordgo.Interaction) bool {
	d, ok := i.Data.(discordgo.MessageComponentInteractionData)
	if !ok || d.ComponentType != discordgo.ButtonComponent || len(d.Values) != 0 || !racingSourceMessage(i) {
		return false
	}
	for _, component := range i.Message.Components {
		var row discordgo.ActionsRow
		switch c := component.(type) {
		case discordgo.ActionsRow:
			row = c
		case *discordgo.ActionsRow:
			if c != nil {
				row = *c
			}
		}
		for _, child := range row.Components {
			switch b := child.(type) {
			case discordgo.Button:
				if !b.Disabled && b.CustomID == d.CustomID {
					return true
				}
			case *discordgo.Button:
				if b != nil && !b.Disabled && b.CustomID == d.CustomID {
					return true
				}
			}
		}
	}
	return false
}

func paperStart(actor racingActor, race string) racingPrompt {
	return racingPrompt{actor: actor, race: race, alias: horseAll, action: "paper:show",
		paper: &racingPaperView{Section: paperCompare, Metric: paperWin}}
}

func (s *RacingDiscord) openPaper(ctx context.Context, actor racingActor, race string) (string, []discordgo.MessageComponent, error) {
	return s.handlePaperPrompt(ctx, paperStart(actor, race), "")
}

func (s *RacingDiscord) handlePaperPrompt(ctx context.Context, p racingPrompt, value string) (string, []discordgo.MessageComponent, error) {
	if !validRacingPublicRace(p.race) || p.paper == nil || !slices.Contains(paperSections, p.paper.Section) ||
		!slices.Contains(paperMetrics, p.paper.Metric) || p.alias != horseAll && p.alias != horseRecent {
		return "", nil, errRacingPrompt
	}
	var selected int
	switch p.action {
	case "paper:show", entryHorses, entryTrainers, entryCoach:
		if value != "" {
			return "", nil, errRacingPrompt
		}
	case "paper:section":
		if !slices.Contains(paperSections, value) {
			return "", nil, errRacingPrompt
		}
		p.paper = &racingPaperView{Section: value, Metric: p.paper.Metric}
	case "paper:horse", "paper:trainer", entryAssigned:
		id, err := parseRacingEntry(p.race, value)
		if err != nil {
			return "", nil, err
		}
		selected = id
	default:
		return "", nil, errRacingPrompt
	}

	// 1操作につき当該競走のバッチ1回。Next・現在の所属・馬券情報には触れない。
	reader, ok := s.reader.(racingTrainerReader)
	if !ok {
		return "", nil, usecase.ErrFinanceState
	}
	b, err := reader.TrainerProfiles(ctx, p.race)
	if err != nil {
		return "", nil, err
	}
	if b.RaceID != p.race || len(b.Horses) < 4 || len(b.Horses) > 8 {
		return "", nil, usecase.ErrFinanceMissing
	}
	for i, h := range b.Horses {
		if h.Target == nil || h.Target.Number != i+1 {
			return "", nil, usecase.ErrFinanceMissing
		}
	}
	switch p.action {
	case entryHorses, entryTrainers:
		return s.entryList(b, p)
	case "paper:horse", entryAssigned:
		h, found := b.Horse(selected)
		// 担当馬限定のセレクトでは同じ競走の別厩舎の馬も拒否する。
		if !found || p.action == entryAssigned && (p.trainer <= 0 || h.TrainerID != p.trainer) {
			return "", nil, errRacingPrompt
		}
		p.action, p.horse, p.trainer = horseSummary, h.ID, 0
		return s.renderHorse(b.RacingAsOf, h, p)
	case "paper:trainer", entryCoach:
		if p.action == entryCoach {
			h, found := b.Horse(p.horse)
			if !found || h.TrainerID != p.trainer {
				return "", nil, errRacingPrompt
			}
			selected = p.trainer
		}
		if len(b.Assigned(selected)) == 0 {
			return "", nil, errRacingPrompt
		}
		p.action, p.trainer, p.horse = trainerSummary, selected, 0
		return s.renderTrainer(b, p)
	}
	text, err := racingPaperText(b, *p.paper, p.alias)
	if err != nil {
		return "", nil, err
	}
	rows, err := s.paperControls(b, p)
	return text, rows, err
}

// セレクト値にも競走IDを含め、別競走に同じIDの馬・担当者がいても取り違えない。
// 解析後は必ず競走指定のバッチから実際の出走・担当を再確認する。
func parseRacingEntry(race, value string) (int, error) {
	raw, ok := strings.CutPrefix(value, race+":")
	n, err := strconv.Atoi(raw)
	if !ok || err != nil || n < 1 || strconv.Itoa(n) != raw {
		return 0, errRacingPrompt
	}
	return n, nil
}

// 新聞と出走表で共用。担当馬が複数でも調教師IDごとに1件。同名でも区別できる。
func racingEntryOptions(b usecase.RacingTrainerProfiles, trainers bool) []discordgo.SelectMenuOption {
	var options []discordgo.SelectMenuOption
	add := func(id int, label, note string) {
		options = append(options, discordgo.SelectMenuOption{Label: limitRacingOption(label),
			Description: limitRacingOption(note), Value: b.RaceID + ":" + strconv.Itoa(id)})
	}
	if trainers {
		seen := map[int]bool{}
		for _, t := range b.Trainers {
			assigned := b.Assigned(t.ID)
			if len(assigned) != 0 && !seen[t.ID] {
				seen[t.ID] = true
				add(t.ID, fmt.Sprintf("ID %d　%s", t.ID, racingSafeDisplayName(t.Name)), t.Type.Label()+"｜担当 "+paperNumbers(assigned))
			}
		}
	} else {
		for _, h := range b.Horses {
			add(h.ID, fmt.Sprintf("%d番　%s", h.Target.Number, racingSafeDisplayName(h.Name)), fmt.Sprintf("馬ID %d", h.ID))
		}
	}
	return options
}

func (s *RacingDiscord) paperControls(b usecase.RacingTrainerProfiles, p racingPrompt) ([]discordgo.MessageComponent, error) {
	var rows []discordgo.MessageComponent
	menu := func(action, placeholder string, options []discordgo.SelectMenuOption) error {
		if len(options) == 0 {
			return nil
		}
		row, err := s.entryMenu(p, action, placeholder, options)
		if err != nil {
			return err
		}
		rows = append(rows, row)
		return nil
	}
	var pages []discordgo.SelectMenuOption
	for _, section := range paperSections {
		pages = append(pages, discordgo.SelectMenuOption{Label: section, Value: section, Default: section == p.paper.Section})
	}
	if err := menu("paper:section", "紙面を選択", pages); err != nil {
		return nil, err
	}

	if p.paper.Section != paperCourse {
		var buttons []discordgo.MessageComponent
		add := func(label, metric, period string) error {
			id, err := s.flowToken(racingPrompt{actor: p.actor, race: p.race, action: "paper:show", alias: period,
				paper: &racingPaperView{Section: p.paper.Section, Metric: metric}})
			if err != nil {
				return err
			}
			buttons = append(buttons, discordgo.Button{Label: label, Style: discordgo.SecondaryButton, CustomID: id})
			return nil
		}
		other := horseRecent
		if p.alias == horseRecent {
			other = horseAll
		}
		if err := add(other+"へ", p.paper.Metric, other); err != nil {
			return nil, err
		}
		if p.paper.Section == paperCompare || p.paper.Section == paperStable {
			for _, metric := range paperMetrics {
				if metric != p.paper.Metric {
					if err := add(metric, metric, p.alias); err != nil {
						return nil, err
					}
				}
			}
		}
		rows = append(rows, discordgo.ActionsRow{Components: buttons})
	}
	if err := menu("paper:horse", "馬詳細を開く", racingEntryOptions(b, false)); err != nil {
		return nil, err
	}
	if err := menu("paper:trainer", "調教師詳細を開く", racingEntryOptions(b, true)); err != nil {
		return nil, err
	}
	return rows, nil
}
