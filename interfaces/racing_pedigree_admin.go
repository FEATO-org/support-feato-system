package interfaces

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/domain/repository"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
	"golang.org/x/text/unicode/norm"
)

func racingPedigreeAdminOption() *discordgo.ApplicationCommandOption {
	return racingSlash("pedigree", "血統馬の検索・登録・父母の訂正（変更は要確認）",
		racingTextOption("action", "操作", true, "list", "show", "register", "edit"),
		racingTextOption("id", "表示・編集する血統ID（例：P1）", false),
		racingTextOption("name", "血統専用馬の登録名・訂正名（カタカナ2〜9文字）", false),
		racingTextOption("sex", "登録する性別、または候補の絞り込み（父 male、母 female）", false, "male", "female"),
		racingTextOption("sire", "父：血統ID（P41）・新規（new:ホシゾラ）・解除（clear）。省略は維持", false),
		racingTextOption("dam", "母：血統ID（P42）・新規（new:ユウナギ）・解除（clear）。省略は維持", false),
		racingTextOption("reason", "変更理由（登録・編集は必須、100文字以内）", false),
		racingTextOption("search", "馬名の一部または血統ID（例：P41）", false),
		racingIntOption("page", "一覧のページ番号", false, 1, racing.MaxPedigreeHorses/usecase.RacingPageSize))
}

type pedigreeAdminStore interface {
	pedigreeReader
	PreviewPedigreeChange(context.Context, racing.PedigreeRequest, usecase.RacingAdminActor) (usecase.RacingPedigreeConfirmation, error)
	ApplyPedigreeChange(context.Context, usecase.RacingPedigreeConfirmation, usecase.RacingAdminActor) error
}

func pedigreeAdminOptions(sub *discordgo.ApplicationCommandInteractionDataOption) (racingInvocation, error) {
	call := racingInvocation{options: map[string]*discordgo.ApplicationCommandInteractionDataOption{}}
	for _, o := range sub.Options {
		if o == nil || call.options[o.Name] != nil {
			return call, racing.ErrPedigreeInput
		}
		call.options[o.Name] = o
		if o.Name == "page" {
			n := call.integer("page")
			if n < 1 || n > racing.MaxPedigreeHorses/usecase.RacingPageSize {
				return call, racing.ErrPedigreeInput
			}
		} else if call.text(o.Name) == "" {
			return call, racing.ErrPedigreeInput
		}
	}
	fields, ok := map[string]string{
		"list": "sex search page", "show": "id", "register": "name sex sire dam reason", "edit": "id name sire dam reason",
	}[call.text("action")]
	if !ok {
		return call, racing.ErrPedigreeInput
	}
	for key := range call.options {
		if key != "action" && !slices.Contains(strings.Fields(fields), key) {
			return call, racing.ErrPedigreeInput
		}
	}
	if sex := call.text("sex"); sex != "" && sex != "male" && sex != "female" {
		return call, racing.ErrPedigreeInput
	}
	return call, nil
}

func pedigreeParentValue(raw string) (racing.PedigreeParent, error) {
	switch raw {
	case "":
		return racing.PedigreeParent{}, nil
	case "clear":
		return racing.PedigreeParent{Clear: true}, nil
	}
	if v, ok := strings.CutPrefix(raw, "new:"); ok && v != "" {
		return racing.PedigreeParent{NewName: v}, nil
	}
	id, err := parsePedigreeID(raw)
	return racing.PedigreeParent{ID: id}, err
}

func pedigreeRequest(call racingInvocation) (racing.PedigreeRequest, error) {
	r := racing.PedigreeRequest{Action: call.text("action"), Name: call.text("name"), Sex: call.text("sex"), Reason: call.text("reason")}
	var err error
	if r.Action == "edit" || r.Action == "show" {
		r.ID, err = parsePedigreeID(call.text("id"))
		if err != nil {
			return r, err
		}
	}
	r.Sire, err = pedigreeParentValue(call.text("sire"))
	if err != nil {
		return r, err
	}
	r.Dam, err = pedigreeParentValue(call.text("dam"))
	return r, err
}

func pedigreeError(err error) string {
	switch {
	case errors.Is(err, racing.ErrPedigreeName):
		return "血統専用馬名はカタカナ2〜9文字で指定してください。"
	case errors.Is(err, racing.ErrPedigreeInput):
		return "操作と項目を確認してください。変更には理由と差分が必要です。競走馬の改名はできません。父母は P41 などの血統ID、new:馬名、clear で指定します。"
	case errors.Is(err, racing.ErrPedigreeCycle):
		return "祖先に循環が生じるため登録できません。"
	case errors.Is(err, racing.ErrPedigreeParent):
		return "父は牡、母は牝の別個体を指定してください。自身、同じ父母、未知の血統IDは指定できません。"
	case errors.Is(err, racing.ErrPedigreeIntegrity):
		return "血統の整合性を確認できません。マスターと移行状態を確認してください。"
	case errors.Is(err, racing.ErrPedigreeFull):
		return "血統馬の登録上限に達しました。"
	case errors.Is(err, repository.ErrRacingMasterMissing):
		return "競走馬マスターは未初期化です。先に /race-admin init を実行してください。"
	case errors.Is(err, usecase.ErrFinanceMissing):
		return "指定した血統馬が見つかりません。"
	case errors.Is(err, usecase.ErrRacingConfirmationChanged), errors.Is(err, errRacingPrompt), errors.Is(err, usecase.ErrFinanceConflict):
		return "期限切れ・操作済み、または登録内容が変わりました。一覧を確認して再度プレビューしてください。"
	default:
		return "操作結果を確認できません。/race-admin pedigree action:list で最新の状態を確認してください。"
	}
}

func pedigreePlanText(c usecase.RacingPedigreeConfirmation) string {
	p := c.Plan
	label := func(h racing.PedigreeHorse) string {
		if h.ID == 0 {
			return "不明"
		}
		return fmt.Sprintf("P%d %s（%s）", h.ID, h.Name, racingSex(h.Sex))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "**血統変更の確認（現在の登録）**｜2分以内\n理由：%s\n", c.Request.Reason)
	for _, h := range p.Created {
		fmt.Fprintf(&b, "新規・血統専用：%s\n", label(h))
	}
	if p.Before.ID != 0 {
		fmt.Fprintf(&b, "対象：%s → %s", label(p.Before), label(p.After))
		if p.After.RaceHorseID != 0 {
			fmt.Fprintf(&b, "｜競走馬ID %d", p.After.RaceHorseID)
		}
	} else {
		fmt.Fprintf(&b, "対象：%s", label(p.After))
	}
	for i, role := range []string{"父", "母"} {
		fmt.Fprintf(&b, "\n%s：%s → %s", role, label(p.OldParents[i]), label(p.NewParents[i]))
	}
	b.WriteString("\n\n**変更後の3代血統表**")
	b.WriteString(pedigreeAncestorPage(c.Ancestors).body)
	b.WriteString("\n過去の出走表・結果や競走能力は変更しません。")
	return b.String()
}

func adminPedigreeRead(ctx context.Context, store pedigreeReader, call racingInvocation, r racing.PedigreeRequest) (string, error) {
	search := norm.NFKC.String(strings.TrimSpace(call.text("search")))
	if utf8.RuneCountInString(search) > 24 {
		return "", racing.ErrPedigreeInput
	}
	data, err := store.Pedigree(ctx, r.ID, 0)
	if err != nil {
		return "", err
	}
	if !data.Initialized {
		return "競走馬マスターは未初期化です。先に /race-admin init を実行してください。", nil
	}
	if r.Action == "show" {
		return pedigreeTreePage(data).body, nil
	}
	var matches []usecase.RacingPedigreeRef
	for _, v := range data.Directory {
		if r.Sex != "" && v.Sex != r.Sex {
			continue
		}
		if search == "" || strings.Contains(v.Name, search) || fmt.Sprintf("P%d", v.ID) == search {
			matches = append(matches, v)
		}
	}
	return pedigreeListPage(matches, max(1, call.integer("page")), "血統馬一覧").body, nil
}

const pedigreePromptPrefix = adminPromptPrefix + "pedigree:"

func (a *RacingAdminDiscord) pedigreeAdmin(ctx context.Context, sub *discordgo.ApplicationCommandInteractionDataOption, custom string, actor racingActor, admin usecase.RacingAdminActor) (string, []discordgo.MessageComponent, error) {
	store, ok := a.store.(pedigreeAdminStore)
	if !ok || !validRacingDiscordID(actor.Channel) || !validRacingDiscordID(admin.InteractionID) {
		return "", nil, usecase.ErrFinanceState
	}
	if custom != "" {
		token, action, ok := strings.Cut(strings.TrimPrefix(custom, pedigreePromptPrefix), ":")
		if !ok || action != "apply" && action != "cancel" {
			return "", nil, errRacingPrompt
		}
		item, _, err := a.pedigreePrompts.claim(token, action, actor, admin.InteractionID)
		if err != nil {
			return "", nil, err
		}
		if action == "cancel" {
			return "取り消しました。変更はありません。", nil, nil
		}
		if err = store.ApplyPedigreeChange(ctx, item.confirm, admin); err != nil {
			return "", nil, err
		}
		h := item.confirm.Plan.After
		return fmt.Sprintf("P%d %s の血統情報を確定しました。", h.ID, h.Name), nil, nil
	}
	call, err := pedigreeAdminOptions(sub)
	if err != nil {
		return "", nil, err
	}
	r, err := pedigreeRequest(call)
	if err != nil {
		return "", nil, err
	}
	if r.Action == "list" || r.Action == "show" {
		text, err := adminPedigreeRead(ctx, store, call, r)
		return text, nil, err
	}
	c, err := store.PreviewPedigreeChange(ctx, r, admin)
	if err != nil {
		return "", nil, err
	}
	pages := []string{pedigreePlanText(c)}
	key, err := a.pedigreePrompts.add(actor, c, pages, true)
	if err != nil {
		return "", nil, err
	}
	return masterPreviewPage(pedigreePromptPrefix, pages, key, 0, true)
}
