package interfaces

import (
	"fmt"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

const (
	entryHorses   = "paper:horses"
	entryTrainers = "paper:trainers"
	entryCoach    = "paper:coach"
	entryAssigned = "paper:assigned"
)

// 本人・ギルド・チャンネルの照合に加え、単一選択とボタンを区別する。
// モーダル入力や複数値を、ページ操作や担当馬の選択として受け取らない。
func validEntryInteraction(i *discordgo.Interaction, action string) bool {
	d, ok := i.Data.(discordgo.MessageComponentInteractionData)
	if !ok || i.Type != discordgo.InteractionMessageComponent {
		return false
	}
	if !racingSourceMessage(i) || i.Message.Flags&discordgo.MessageFlagsEphemeral == 0 {
		return false
	}
	switch action {
	case "paper:horse", "paper:trainer", "paper:section", entryAssigned:
		return d.ComponentType == discordgo.SelectMenuComponent && len(d.Values) == 1
	default:
		return d.ComponentType == discordgo.ButtonComponent && len(d.Values) == 0
	}
}

// 遷移先の状態だけを保存し、例えば担当馬のセレクトに調教師戦績の
// ページ番号を引き継がない。対象の再照合は handlePaperPrompt に集約する。
func (s *RacingDiscord) entryMenu(p racingPrompt, action, label string, options []discordgo.SelectMenuOption) (discordgo.ActionsRow, error) {
	next := racingPrompt{actor: p.actor, race: p.race, alias: p.alias, paper: p.paper, action: action}
	if action == entryAssigned {
		next.trainer = p.trainer
	}
	id, err := s.flowToken(next)
	if err != nil {
		return discordgo.ActionsRow{}, err
	}
	return discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.SelectMenu{CustomID: id, Placeholder: label, MaxValues: 1, Options: options},
	}}, nil
}

func (s *RacingDiscord) entryList(b usecase.RacingTrainerProfiles, p racingPrompt) (string, []discordgo.MessageComponent, error) {
	trainers := p.action == entryTrainers
	options := racingEntryOptions(b, trainers)
	view := *p.paper
	view.List = p.action
	p.paper = &view
	if trainers && len(options) == 0 {
		return s.withEntryLinks(p, "競走 `"+b.RaceID+"` の担当調教師は記録されていません。", nil)
	}
	title, target, action := "馬詳細", "出走馬を選択", "paper:horse"
	if trainers {
		title, target, action = "調教師詳細", "調教師を選択", "paper:trainer"
	}
	menu, err := s.entryMenu(p, action, target, options)
	if err != nil {
		return "", nil, err
	}
	boundary := "発売時点"
	if b.Provisional {
		boundary = "未発売・暫定"
	}
	body := fmt.Sprintf("**%s｜%s**　%s\n%s｜%d頭｜%s 発走予定\n%s：%s｜%s",
		title, target, b.RaceID, racingSafeDisplayName(b.RaceName), len(b.Horses), racingTime(b.Scheduled),
		boundary, b.AsOf.In(usecase.RacingJST()).Format("2006/01/02 15:04 JST"), p.alias)
	return s.withEntryLinks(p, body, []discordgo.MessageComponent{menu})
}

// 詳細タブを最大3個ずつに分ける。5タブの場合でもページ送り・担当馬・
// 戻る操作を含めて5行に収める。単独コマンドのレイアウトは変更しない。
func entryTabRows(p racingPrompt, tabs []discordgo.MessageComponent) []discordgo.MessageComponent {
	if p.paper != nil && len(tabs) > 3 {
		at := (len(tabs) + 1) / 2
		return []discordgo.MessageComponent{discordgo.ActionsRow{Components: tabs[:at]}, discordgo.ActionsRow{Components: tabs[at:]}}
	}
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: tabs}}
}

// 既存の詳細タブ・ページとは行を分け、新聞の指標・直近4週などの選択を保つ。
// 単独コマンドには出走表用の導線を付けない。
func (s *RacingDiscord) withEntryLinks(p racingPrompt, body string, rows []discordgo.MessageComponent) (string, []discordgo.MessageComponent, error) {
	if p.paper == nil {
		return body, rows, nil
	}
	var buttons []discordgo.MessageComponent
	add := func(action, label string) error {
		next := racingPrompt{actor: p.actor, race: p.race, alias: p.alias, paper: p.paper, action: action}
		switch action {
		case entryCoach:
			next.horse, next.trainer = p.horse, p.trainer
		case "paper:show":
			next.paper = &racingPaperView{Section: p.paper.Section, Metric: p.paper.Metric}
		}
		id, err := s.flowToken(next)
		if err != nil {
			return err
		}
		buttons = append(buttons, discordgo.Button{CustomID: id, Label: label, Style: discordgo.SecondaryButton})
		return nil
	}
	if p.horse > 0 && p.trainer > 0 {
		if err := add(entryCoach, "担当調教師"); err != nil {
			return "", nil, err
		}
	}
	list, label := p.paper.List, "選択一覧に戻る"
	switch p.action {
	case entryHorses:
		list, label = entryTrainers, "調教師詳細"
	case entryTrainers:
		list, label = entryHorses, "馬詳細"
	default:
		if list == "" {
			list, label = entryHorses, "馬を選び直す"
			if p.horse == 0 {
				list, label = entryTrainers, "調教師を選び直す"
			}
		}
	}
	if list != entryHorses && list != entryTrainers {
		return "", nil, errRacingPrompt
	}
	if err := add(list, label); err != nil {
		return "", nil, err
	}
	paperLabel := "競馬新聞に戻る"
	if p.paper.List != "" {
		paperLabel = "競馬新聞"
	}
	if err := add("paper:show", paperLabel); err != nil {
		return "", nil, err
	}
	return body, append(rows, discordgo.ActionsRow{Components: buttons}), nil
}
