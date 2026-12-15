package interfaces

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type pedigreeReader interface {
	Pedigree(context.Context, racing.PedigreeID, int) (usecase.RacingPedigree, error)
}

const (
	pedigreeByRaceHorse = "pedigree:race"
	pedigreeTree        = "pedigree:tree"
	pedigreeList        = "pedigree:list"
	pedigreeChildren    = "pedigree:children"
	pedigreeSiblings    = "pedigree:siblings"
)

func parsePedigreeID(value string) (racing.PedigreeID, error) {
	raw, ok := strings.CutPrefix(value, "P")
	n, err := strconv.Atoi(raw)
	if !ok || err != nil || n < 1 || n > racing.MaxPedigreeHorses || strconv.Itoa(n) != raw {
		return 0, racing.ErrPedigreeInput
	}
	return racing.PedigreeID(n), nil
}

func pedigreeLabel(h usecase.RacingPedigreeRef) string {
	if h.ID == 0 {
		return "不明"
	}
	return fmt.Sprintf("P%d %s", h.ID, h.Name)
}

func pedigreeIdentity(h usecase.RacingPedigreeRef) string {
	kind := "血統専用・競走記録対象外"
	if h.RaceHorseID > 0 {
		kind = fmt.Sprintf("競走馬ID %d", h.RaceHorseID)
	}
	return fmt.Sprintf("%s（%s｜%s）", pedigreeLabel(h), racingSex(h.Sex), kind)
}

type pedigreePage struct {
	body    string
	total   int
	ids     []int
	options []discordgo.SelectMenuOption
}

// 同じ祖先が複数枠に現れても Discord の選択値は一意にする。
func (p *pedigreePage) option(h usecase.RacingPedigreeRef, label string) {
	if h.ID == 0 || slices.Contains(p.ids, int(h.ID)) {
		return
	}
	p.ids = append(p.ids, int(h.ID))
	p.options = append(p.options, discordgo.SelectMenuOption{Label: label + pedigreeLabel(h), Value: fmt.Sprintf("P%d", h.ID)})
}

func pedigreeTreePage(d usecase.RacingPedigree) pedigreePage {
	p := pedigreeAncestorPage(d.Ancestors)
	p.body = fmt.Sprintf("**3代血統表（現在の登録）**\n%s\n直接産駒 %d頭｜兄弟・片親共通 %d頭\n", pedigreeIdentity(d.Subject), len(d.Offspring), len(d.Siblings)) + p.body
	return p
}

func pedigreeAncestorPage(ancestors [14]usecase.RacingPedigreeRef) pedigreePage {
	p := pedigreePage{}
	var b strings.Builder
	paths := [14]string{"父", "母", "父父", "父母", "母父", "母母", "父父父", "父父母", "父母父", "父母母", "母父父", "母父母", "母母父", "母母母"}
	for i, h := range ancestors {
		switch i {
		case 0:
			b.WriteString("\n**父母**\n")
		case 2:
			b.WriteString("\n**祖父母**\n")
		case 6:
			b.WriteString("\n**曾祖父母**\n")
		}
		fmt.Fprintf(&b, "%s %s", paths[i], pedigreeLabel(h))
		if i%2 == 0 {
			b.WriteString("｜")
		} else {
			b.WriteByte('\n')
		}
		p.option(h, paths[i]+"｜")
	}
	p.body = b.String()
	return p
}

func pedigreeListPage(horses []usecase.RacingPedigreeRef, page int, title string) pedigreePage {
	items, header := racingPages(horses, page)
	p := pedigreePage{total: len(horses)}
	lines := []string{fmt.Sprintf("**%s**（現在の登録・%d頭）｜%s", title, p.total, header)}
	for _, h := range items {
		lines = append(lines, pedigreeIdentity(h))
		p.option(h, "")
	}
	p.body = strings.Join(lines, "\n")
	return p
}

func pedigreeSiblingPage(d usecase.RacingPedigree, page int) pedigreePage {
	items, header := racingPages(d.Siblings, page)
	p := pedigreePage{total: len(d.Siblings)}
	lines := []string{fmt.Sprintf("**%s の兄弟・片親共通**（現在の登録・%d頭）｜%s", pedigreeLabel(d.Subject), p.total, header)}
	for _, item := range items {
		lines = append(lines, item.Relation+"｜"+pedigreeIdentity(item.Horse))
		p.option(item.Horse, "")
	}
	p.body = strings.Join(lines, "\n")
	return p
}

func (s *RacingDiscord) pedigreeCommand(ctx context.Context, actor racingActor, call racingInvocation) (string, []discordgo.MessageComponent, error) {
	var id racing.PedigreeID
	horse := call.integer("horse-id")
	if call.options["id"] != nil {
		var err error
		id, err = parsePedigreeID(call.text("id"))
		if err != nil || call.options["horse-id"] != nil {
			return "血統ID（例：P41）か競走馬IDの一方だけを指定してください。", nil, nil
		}
	} else if call.options["horse-id"] != nil && horse == 0 {
		return "", nil, usecase.ErrFinanceState
	}
	view := pedigreeTree
	if horse == 0 && id == 0 {
		view = pedigreeList
	}
	return s.showPedigree(ctx, actor, id, horse, view, 1)
}

func (s *RacingDiscord) pedigreePrompt(ctx context.Context, p racingPrompt, value string) (string, []discordgo.MessageComponent, error) {
	switch p.action {
	case "pedigree:select":
		id, err := parsePedigreeID(value)
		if err != nil || !slices.Contains(p.selection, int(id)) {
			return "", nil, errRacingPrompt
		}
		return s.showPedigree(ctx, p.actor, id, 0, pedigreeTree, 1)
	case pedigreeByRaceHorse:
		return s.showPedigree(ctx, p.actor, 0, p.horse, pedigreeTree, 1)
	case "pedigree:horse":
		return s.showHorse(ctx, racingPrompt{actor: p.actor, horse: p.horse, action: horseSummary, alias: horseAll})
	case pedigreeTree, pedigreeList, pedigreeChildren, pedigreeSiblings:
		return s.showPedigree(ctx, p.actor, racing.PedigreeID(p.horse), 0, p.action, int(p.cursor))
	default:
		return "", nil, errRacingPrompt
	}
}

func (s *RacingDiscord) showPedigree(ctx context.Context, actor racingActor, id racing.PedigreeID, horse int, view string, page int) (string, []discordgo.MessageComponent, error) {
	reader, ok := s.reader.(pedigreeReader)
	if !ok || page < 1 || page > racing.MaxPedigreeHorses/usecase.RacingPageSize || (view == pedigreeList) != (id == 0 && horse == 0) {
		return "", nil, errRacingPrompt
	}
	d, err := reader.Pedigree(ctx, id, horse)
	if errors.Is(err, usecase.ErrFinanceMissing) {
		return "指定した血統馬が見つかりません。/race pedigree で一覧を確認してください。", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	if !d.Initialized {
		return "競走馬マスターは未初期化です。", nil, nil
	}
	var p pedigreePage
	switch view {
	case pedigreeTree:
		p = pedigreeTreePage(d)
	case pedigreeList:
		p = pedigreeListPage(d.Directory, page, "血統馬一覧")
	case pedigreeChildren:
		p = pedigreeListPage(d.Offspring, page, pedigreeLabel(d.Subject)+" の直接産駒")
	case pedigreeSiblings:
		p = pedigreeSiblingPage(d, page)
	default:
		return "", nil, errRacingPrompt
	}

	var rows, buttons []discordgo.MessageComponent
	if len(p.ids) > 0 {
		token, err := s.flowToken(racingPrompt{actor: actor, action: "pedigree:select", selection: p.ids})
		if err != nil {
			return "", nil, err
		}
		rows = append(rows, discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{
			CustomID: token, Placeholder: "選んだ馬の血統表へ", MaxValues: 1, Options: p.options,
		}}})
	}
	type link struct {
		label, action string
		id, page      int
	}
	var links []link
	subject := int(d.Subject.ID)
	if view == pedigreeTree {
		if len(d.Offspring) > 0 {
			links = append(links, link{"直接産駒", pedigreeChildren, subject, 1})
		}
		if len(d.Siblings) > 0 {
			links = append(links, link{"兄弟・片親共通", pedigreeSiblings, subject, 1})
		}
		if d.Subject.RaceHorseID > 0 {
			links = append(links, link{"競走馬詳細", "pedigree:horse", d.Subject.RaceHorseID, 1})
		}
	} else {
		if page > 1 {
			links = append(links, link{"前へ", view, subject, page - 1})
		}
		if page*usecase.RacingPageSize < p.total {
			links = append(links, link{"次へ", view, subject, page + 1})
		}
		if subject > 0 {
			links = append(links, link{"血統表へ", pedigreeTree, subject, 1})
		}
	}
	for _, item := range links {
		token, err := s.flowToken(racingPrompt{actor: actor, action: item.action, horse: item.id, cursor: int64(item.page)})
		if err != nil {
			return "", nil, err
		}
		buttons = append(buttons, discordgo.Button{Label: item.label, Style: discordgo.SecondaryButton, CustomID: token})
	}
	if len(buttons) > 0 {
		rows = append(rows, discordgo.ActionsRow{Components: buttons})
	}
	return p.body, rows, nil
}
