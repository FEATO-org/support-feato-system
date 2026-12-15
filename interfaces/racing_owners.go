package interfaces

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
	"golang.org/x/text/unicode/norm"
)

type racingOwnerReader interface {
	RacingOwners(context.Context, bool) (usecase.RacingOwnerList, error)
}

func ownerPageOption() *discordgo.ApplicationCommandOption {
	return racingIntOption("page", "ページ番号", false, 1, 1250)
}

func ownerSearchOption() *discordgo.ApplicationCommandOption {
	return racingTextOption("search", "馬主名・冠名・所有馬名の一部、または馬主ID", false)
}

func ownerLabel(kind string) string {
	if kind == racing.OwnerSystem {
		return "運営"
	}
	return "架空馬主（NPC）"
}

func crownText(crown, side string) string {
	if crown == "" {
		return "なし"
	}
	if side == "suffix" {
		return "後置「" + crown + "」"
	}
	return "前置「" + crown + "」"
}

type ownerPage struct {
	text    string
	total   int
	options []discordgo.SelectMenuOption
	ids     []int
}

func (p *ownerPage) option(id int, name string) {
	p.ids = append(p.ids, id)
	p.options = append(p.options, discordgo.SelectMenuOption{Label: fmt.Sprintf("%d｜%s", id, name), Value: strconv.Itoa(id)})
}

// 管理画面も公開画面と同じ射影。表示用検索語をそのまま出力しない。
func readOwnerPage(ctx context.Context, reader racingOwnerReader, id, page int, search string) (ownerPage, error) {
	var out ownerPage
	search = strings.ToLower(norm.NFKC.String(strings.TrimSpace(search)))
	if utf8.RuneCountInString(search) > 24 || page < 1 || page > 1250 || id < 0 || id > 10000 || id > 0 && search != "" {
		return out, usecase.ErrFinanceState
	}
	data, err := reader.RacingOwners(ctx, id != 0)
	if err != nil {
		return out, err
	}
	if !data.Initialized {
		out.text = "競走馬マスターは未初期化です。運営馬主 FRA の所有馬は0頭です。"
		return out, nil
	}
	if id == 0 {
		var owners []usecase.RacingOwnerProfile
		for _, o := range data.Owners {
			if search == "" || strconv.Itoa(o.ID) == search || strings.Contains(strings.ToLower(o.Name), search) || strings.Contains(strings.ToLower(o.Crown), search) ||
				slices.ContainsFunc(o.Horses, func(h usecase.RacingOwnedHorse) bool { return strings.Contains(strings.ToLower(h.Name), search) }) {
				owners = append(owners, o)
			}
		}
		items, heading := racingPages(owners, page)
		out.total = len(owners)
		lines := []string{"**馬主一覧**｜" + heading}
		for _, o := range items {
			lines = append(lines, fmt.Sprintf("ID %d　%s｜%s｜現在%d頭", o.ID, o.Name, ownerLabel(o.Kind), len(o.Horses)))
			out.option(o.ID, o.Name)
		}
		out.text = strings.Join(lines, "\n")
		return out, nil
	}
	for _, o := range data.Owners {
		if o.ID != id {
			continue
		}
		items, heading := racingPages(o.Horses, page)
		out.total = len(o.Horses)
		if len(o.Horses) == 0 {
			heading = "所有馬なし"
		}
		lines := []string{
			fmt.Sprintf("**%s**（馬主ID %d）｜%s｜冠名 %s", o.Name, o.ID, ownerLabel(o.Kind), crownText(o.Crown, o.Placement)),
			fmt.Sprintf("発走時の名義による戦績（記録開始後のみ）：%d走 %d勝、うち重賞%d勝", o.Starts, o.Wins, o.GradedWins),
			fmt.Sprintf("**現在の所有馬 %d頭**｜%s", len(o.Horses), heading),
		}
		for _, h := range items {
			lines = append(lines, fmt.Sprintf("馬ID %d　%s｜所属D%d｜調教師 %s（ID %d）", h.ID, h.Name, h.Division, h.Trainer, h.TrainerID))
			out.option(h.ID, h.Name)
		}
		out.text = strings.Join(lines, "\n")
		return out, nil
	}
	return out, usecase.ErrFinanceMissing
}

func (s *RacingDiscord) showOwners(ctx context.Context, actor racingActor, id, page int, search string) (string, []discordgo.MessageComponent, error) {
	reader, ok := s.reader.(racingOwnerReader)
	if !ok {
		return "", nil, usecase.ErrFinanceState
	}
	p, err := readOwnerPage(ctx, reader, id, page, search)
	if err != nil {
		return "", nil, err
	}
	var controls []discordgo.MessageComponent
	if len(p.ids) > 0 {
		kind, label := "owner:select", "馬主詳細へ"
		if id > 0 {
			kind, label = "owner:horse", "競走馬詳細へ"
		}
		token, err := s.flowToken(racingPrompt{actor: actor, action: kind, selection: p.ids})
		if err != nil {
			return "", nil, err
		}
		controls = append(controls, discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{CustomID: token, Placeholder: label, MaxValues: 1, Options: p.options}}})
	}
	pages := (p.total + usecase.RacingPageSize - 1) / usecase.RacingPageSize
	var buttons []discordgo.MessageComponent
	for _, link := range []struct {
		label       string
		owner, page int
	}{{"前へ", id, page - 1}, {"次へ", id, page + 1}, {"馬主一覧", 0, 1}} {
		if link.label == "馬主一覧" && id == 0 || link.page < 1 || link.owner == id && link.page > pages {
			continue
		}
		token, err := s.flowToken(racingPrompt{actor: actor, action: "owner:page", horse: link.owner, cursor: int64(link.page), alias: search})
		if err != nil {
			return "", nil, err
		}
		buttons = append(buttons, discordgo.Button{Label: link.label, Style: discordgo.SecondaryButton, CustomID: token})
	}
	if len(buttons) > 0 {
		controls = append(controls, discordgo.ActionsRow{Components: buttons})
	}
	return p.text, controls, nil
}

func (s *RacingDiscord) ownerPrompt(ctx context.Context, p racingPrompt, value string) (string, []discordgo.MessageComponent, error) {
	if p.action == "owner:page" {
		return s.showOwners(ctx, p.actor, p.horse, int(p.cursor), p.alias)
	}
	id, err := strconv.Atoi(value)
	if err != nil || id <= 0 || !slices.Contains(p.selection, id) {
		return "", nil, errRacingPrompt
	}
	switch p.action {
	case "owner:select":
		return s.showOwners(ctx, p.actor, id, 1, "")
	case "owner:horse":
		return s.showHorse(ctx, racingPrompt{actor: p.actor, horse: id, action: horseSummary, alias: horseAll})
	}
	return "", nil, errRacingPrompt
}
