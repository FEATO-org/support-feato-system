package interfaces

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

func racingOwnerAdminOption() *discordgo.ApplicationCommandOption {
	return racingSlash("owner", "馬主の照会・非金融の名義管理（変更はプレビュー後に確定）",
		racingTextOption("action", "操作", true, "list", "show", "register", "edit", "assign", "generate", "allocate", "generate-allocate"),
		racingTextOption("reason", "変更理由（変更操作は必須、100文字まで）", false),
		racingIntOption("id", "詳細・編集・手動割当先の馬主ID（運営は1）", false, 1, 10000),
		racingTextOption("name", "登録・編集する公開名（2〜24文字）", false),
		racingTextOption("crown", "冠名（9文字まで）", false),
		racingTextOption("placement", "冠名の前置・後置・解除", false, "prefix", "suffix", "clear"),
		racingTextOption("horses", "登録と同時または手動で割り当てる馬IDをカンマ区切りで指定", false),
		racingIntOption("owners", "追加生成する馬主数", false, 1, racing.MaxGeneratedOwners),
		racingTextOption("targets", "自動配分先：new（生成分のみ）・all（全NPC）・既存NPCのIDをカンマ区切り", false),
		racingIntOption("count", "FRAから配分する頭数。省略で全対象、0で配分なし", false, 0, 10000),
		racingTextOption("seed", "馬主生成の再現用整数（任意）", false),
		racingTextOption("replace", "生成順=名前|冠名|prefix または 生成順=名前。複数は ; 区切り", false),
		ownerSearchOption(), ownerPageOption())
}

type ownerAdminStore interface {
	racingOwnerReader
	PreviewOwnerChange(context.Context, racing.OwnerRequest, usecase.RacingAdminActor) (usecase.RacingOwnerConfirmation, error)
	ApplyOwnerChange(context.Context, usecase.RacingOwnerConfirmation, usecase.RacingAdminActor) error
}

func parseOwnerIDs(s string) ([]int, error) {
	var ids []int
	for _, v := range strings.Split(s, ",") {
		v = strings.TrimSpace(v)
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 10000 || strconv.Itoa(n) != v {
			return nil, racing.ErrOwnerInput
		}
		ids = append(ids, n)
	}
	return ids, nil
}

func ownerOptions(sub *discordgo.ApplicationCommandInteractionDataOption) (racingInvocation, error) {
	call := racingInvocation{options: map[string]*discordgo.ApplicationCommandInteractionDataOption{}}
	for _, o := range sub.Options {
		if o == nil || call.options[o.Name] != nil {
			return call, racing.ErrOwnerInput
		}
		call.options[o.Name] = o
		switch o.Name {
		case "id", "page", "owners", "count":
			n, ok := adminInteger(o)
			if !ok || n < 0 || n == 0 && o.Name != "count" || n > 10000 {
				return call, racing.ErrOwnerInput
			}
		case "action", "search", "reason", "name", "crown", "placement", "horses", "targets", "seed", "replace":
			if call.text(o.Name) == "" {
				return call, racing.ErrOwnerInput
			}
		default:
			return call, racing.ErrOwnerInput
		}
	}
	allowed := map[string]string{
		"list": "search page", "show": "id page",
		"register": "name crown placement horses reason", "edit": "id name crown placement reason",
		"assign": "id horses reason", "generate": "owners seed replace reason",
		"allocate": "targets count reason", "generate-allocate": "owners seed replace targets count reason",
	}
	fields, ok := allowed[call.text("action")]
	if !ok {
		return call, racing.ErrOwnerInput
	}
	for name := range call.options {
		if name != "action" && !strings.Contains(" "+fields+" ", " "+name+" ") {
			return call, racing.ErrOwnerInput
		}
	}
	return call, nil
}

func ownerRequest(call racingInvocation) (racing.OwnerRequest, error) {
	r := racing.OwnerRequest{Action: call.text("action"), Reason: call.text("reason"), ID: call.integer("id"), Generate: call.integer("owners"),
		Identity: racing.OwnerIdentity{Name: call.text("name"), Crown: call.text("crown"), Placement: call.text("placement")}}
	if r.Identity.Placement == "clear" {
		r.Identity.Placement = ""
		r.ClearCrown = true
	}
	if v := call.text("horses"); v != "" {
		ids, err := parseOwnerIDs(v)
		if err != nil {
			return r, err
		}
		r.Horses = ids
	}
	if call.options["count"] != nil {
		n := call.integer("count")
		r.Count = &n
	}
	switch v := call.text("targets"); v {
	case "new":
		r.NewOnly = true
	case "":
		r.NewOnly = r.Action == "generate-allocate"
	case "all":
	default:
		ids, err := parseOwnerIDs(v)
		if err != nil {
			return r, err
		}
		r.Targets = ids
	}
	if raw := call.text("seed"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return r, racing.ErrOwnerInput
		}
		r.Seed = n
	} else if r.Generate > 0 {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			return r, err
		}
		r.Seed = int64(binary.LittleEndian.Uint64(b[:]))
	}
	if raw := call.text("replace"); raw != "" {
		r.Replacements = map[int]racing.OwnerIdentity{}
		for _, part := range strings.Split(raw, ";") {
			index, text, ok := strings.Cut(part, "=")
			n, err := strconv.Atoi(index)
			if !ok || err != nil || n <= 0 || n > r.Generate {
				return r, racing.ErrOwnerInput
			}
			if _, exists := r.Replacements[n]; exists {
				return r, racing.ErrOwnerInput
			}
			fields := strings.Split(text, "|")
			v := racing.OwnerIdentity{Name: fields[0]}
			switch len(fields) {
			case 1:
			case 3:
				v.Crown, v.Placement = fields[1], fields[2]
			default:
				return r, racing.ErrOwnerInput
			}
			r.Replacements[n] = v
		}
	}
	return r, nil
}

func ownerError(err error) string {
	switch {
	case errors.Is(err, racing.ErrOwnerInput):
		return "操作と指定項目を確認してください。変更理由は必須です。馬・馬主のID重複、対象外のID、配分可能数を超える指定、変更なしは受け付けません。"
	case errors.Is(err, racing.ErrOwnerName):
		return "馬主名または冠名が不正です。馬主名は重複しない2〜24文字、冠名は9文字以内で指定してください。"
	case errors.Is(err, racing.ErrOwnerLocked):
		return "対象馬に発売済みの未精算競走があります。精算・返還後にやり直してください。"
	case errors.Is(err, racing.ErrOwnerCandidates):
		return "生成できる馬主名が不足しています。件数を減らすか手動で登録してください。"
	case errors.Is(err, racing.ErrOwnerIntegrity):
		return "所有履歴または競走の馬主記録に不整合があります。管理者は移行状態を確認してください。"
	case errors.Is(err, usecase.ErrRacingConfirmationChanged), errors.Is(err, errRacingPrompt), errors.Is(err, usecase.ErrFinanceConflict):
		return "期限切れ・操作済み、または内容が変わりました。馬主一覧を確認してから再度プレビューしてください。"
	case errors.Is(err, usecase.ErrFinanceMissing):
		return "指定した馬主が見つかりません。"
	default:
		return "操作結果を確認できません。/race-admin owner action:list で最新の状態を確認してください。"
	}
}

func ownerPlanPages(c usecase.RacingOwnerConfirmation) []string {
	p := c.Plan
	title := fmt.Sprintf("**馬主変更の確認**｜%s｜2分以内\n理由：%s\n移動 %d頭・運営残り %d頭", c.Request.Action, c.Request.Reason, len(p.Moves), p.Remaining)
	if c.Request.Action == "allocate" || c.Request.Action == "generate-allocate" {
		title += fmt.Sprintf("・配分可能 %d頭", p.Eligible)
	}
	if c.Request.Generate > 0 {
		title += fmt.Sprintf("\n生成 %s・seed %d（同じseedとreplaceで候補を再確認）", p.Version, c.Request.Seed)
	}
	var lines []string
	for i, o := range p.Changes {
		prefix := fmt.Sprintf("追加 %d｜ID %d ", i+1, o.ID)
		if len(p.Before) > 0 {
			old := p.Before[0]
			prefix = fmt.Sprintf("編集 ID %d｜%s（冠名%s）→ ", o.ID, old.Name, crownText(old.Crown, old.Placement))
		}
		lines = append(lines, fmt.Sprintf("%s%s（冠名%s）", prefix, o.Name, crownText(o.Crown, o.Placement)))
	}
	if len(p.Suggestions) > 0 {
		var words []string
		for _, o := range p.Suggestions[:min(5, len(p.Suggestions))] {
			words = append(words, crownText(o.Crown, o.Placement))
		}
		lines = append(lines, "共通語幹候補："+strings.Join(words, "、")+"。候補変更は replace で再確認。")
	}
	for _, m := range p.Moves {
		note := "冠名不一致・未設定"
		if m.Match {
			note = "冠名一致"
		}
		if m.Candidates > 1 {
			note += fmt.Sprintf("・競合%d名", m.Candidates)
		}
		lines = append(lines, fmt.Sprintf("馬%d %s｜馬主ID %d → %d（%s）", m.Horse.ID, m.Horse.Name, m.Horse.OwnerID, m.To, note))
	}
	for _, item := range p.Counts {
		lines = append(lines, fmt.Sprintf("ID %d %s：%d → %d頭", item.Owner.ID, item.Owner.Name, item.Before, item.After))
	}
	for _, h := range p.Excluded {
		reason := fmt.Sprintf("運営以外の所有 ID %d", h.OwnerID)
		if h.LockedRace != "" {
			reason = "未精算 " + h.LockedRace
		}
		lines = append(lines, fmt.Sprintf("除外 馬%d %s：%s", h.ID, h.Name, reason))
	}
	// 行の途中やDiscordの切り詰め位置で差分を落とさない。全ページで同じ確認を共有。
	pages := []string{title}
	for _, line := range lines {
		i := len(pages) - 1
		if len(utf16.Encode([]rune(pages[i]+"\n"+line))) > 1870 {
			pages = append(pages, title)
			i++
		}
		pages[i] += "\n" + line
	}
	return pages
}

const ownerPromptPrefix = adminPromptPrefix + "owner:"

type ownerPreview struct {
	actor       racingActor
	expires     time.Time
	confirm     usecase.RacingOwnerConfirmation
	pages       []string
	interaction string
	seen        int
}

type ownerPromptCache struct {
	mu    sync.Mutex
	items map[string]*ownerPreview
}

// プレビューはDB書込ゼロ。期限切れ・再起動・別レプリカは再確認を要求し、
// 確定後の冪等性は管理監査とDBトランザクションで保証する。
func (s *ownerPromptCache) add(actor racingActor, c usecase.RacingOwnerConfirmation, pages []string) (string, error) {
	var b [18]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	key := base64.RawURLEncoding.EncodeToString(b[:])
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.items == nil {
		s.items = map[string]*ownerPreview{}
	}
	for k, p := range s.items {
		if !now.Before(p.expires) {
			delete(s.items, k)
		}
	}
	if len(s.items) >= 128 {
		return "", errRacingPrompt
	}
	s.items[key] = &ownerPreview{actor: actor, expires: now.Add(2 * time.Minute), confirm: c, pages: pages}
	return key, nil
}

func ownerButtons(token string, page, total int, canApply bool) []discordgo.MessageComponent {
	var buttons []discordgo.MessageComponent
	button := func(action, label string, style discordgo.ButtonStyle) {
		buttons = append(buttons, discordgo.Button{CustomID: ownerPromptPrefix + token + ":" + action, Label: label, Style: style})
	}
	if page > 0 {
		button(strconv.Itoa(page-1), "前へ", discordgo.SecondaryButton)
	}
	if page+1 < total {
		button(strconv.Itoa(page+1), "次へ", discordgo.PrimaryButton)
	} else if canApply {
		button("apply", "確認して実行", discordgo.PrimaryButton)
	}
	button("cancel", "取り消す", discordgo.SecondaryButton)
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: buttons}}
}

func ownerPreviewPage(pages []string, key string, page int, canApply bool) (string, []discordgo.MessageComponent, error) {
	return fmt.Sprintf("%s\n（%d / %d ページ）", pages[page], page+1, len(pages)), ownerButtons(key, page, len(pages), canApply), nil
}

func (s *ownerPromptCache) claim(key, action string, actor racingActor, id string) (ownerPreview, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.items[key]
	if p == nil || p.actor != actor || !time.Now().Before(p.expires) || !validRacingDiscordID(id) || p.interaction != "" && (p.interaction != id || action != "apply") {
		return ownerPreview{}, 0, errRacingPrompt
	}
	switch action {
	case "apply":
		if p.seen+1 != len(p.pages) || !ownerHasChange(p.confirm) {
			return ownerPreview{}, 0, errRacingPrompt
		}
		p.interaction = id
	case "cancel":
		delete(s.items, key)
	default:
		page, err := strconv.Atoi(action)
		if err != nil || page < 0 || page >= len(p.pages) || page > p.seen+1 {
			return ownerPreview{}, 0, errRacingPrompt
		}
		p.seen = max(p.seen, page)
		return *p, page, nil
	}
	return *p, 0, nil
}

func ownerHasChange(c usecase.RacingOwnerConfirmation) bool {
	return len(c.Plan.Changes) > 0 || len(c.Plan.Moves) > 0
}

func (a *RacingAdminDiscord) ownerAdmin(ctx context.Context, sub *discordgo.ApplicationCommandInteractionDataOption, custom string, actor racingActor, admin usecase.RacingAdminActor) (string, []discordgo.MessageComponent, error) {
	store, ok := a.store.(ownerAdminStore)
	if !ok || !validRacingDiscordID(actor.Channel) || !validRacingDiscordID(admin.InteractionID) {
		return "", nil, usecase.ErrFinanceState
	}
	if custom != "" {
		token, action, ok := strings.Cut(strings.TrimPrefix(custom, ownerPromptPrefix), ":")
		if !ok {
			return "", nil, errRacingPrompt
		}
		item, page, err := a.ownerPrompts.claim(token, action, actor, admin.InteractionID)
		if err != nil {
			return "", nil, err
		}
		switch action {
		case "apply":
			if err = store.ApplyOwnerChange(ctx, item.confirm, admin); err != nil {
				return "", nil, err
			}
			return fmt.Sprintf("馬主情報を確定しました。移動%d頭、運営残り%d頭。", len(item.confirm.Plan.Moves), item.confirm.Plan.Remaining), nil, nil
		case "cancel":
			return "取り消しました。変更はありません。", nil, nil
		default:
			return ownerPreviewPage(item.pages, token, page, ownerHasChange(item.confirm))
		}
	}
	call, err := ownerOptions(sub)
	if err != nil {
		return "", nil, err
	}
	if action := call.text("action"); action == "list" || action == "show" {
		if action == "show" && call.integer("id") == 0 {
			return "", nil, racing.ErrOwnerInput
		}
		p, err := readOwnerPage(ctx, store, call.integer("id"), max(1, call.integer("page")), call.text("search"))
		return p.text, nil, err
	}
	request, err := ownerRequest(call)
	if err != nil {
		return "", nil, err
	}
	c, err := store.PreviewOwnerChange(ctx, request, admin)
	if err != nil {
		return "", nil, err
	}
	pages := ownerPlanPages(c)
	if !ownerHasChange(c) {
		pages[len(pages)-1] += "\n変更はありません。"
		if len(pages) == 1 {
			return pages[0], nil, nil
		}
	}
	key, err := a.ownerPrompts.add(actor, c, pages)
	if err != nil {
		return "", nil, err
	}
	return ownerPreviewPage(pages, key, 0, ownerHasChange(c))
}
