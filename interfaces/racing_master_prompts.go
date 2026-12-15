package interfaces

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
)

// 名義と血統は型・確認キー空間を分け、本人確認、期限、全ページ確認の契約だけを共有する。
type masterPreview[T any] struct {
	actor       racingActor
	expires     time.Time
	confirm     T
	pages       []string
	interaction string
	seen        int
	canApply    bool
}

type masterPromptCache[T any] struct {
	mu    sync.Mutex
	items map[string]*masterPreview[T]
}

// プレビューはDB書込ゼロ。期限切れ・再起動・別レプリカは再確認を要求し、
// 確定後の冪等性は管理監査とDBトランザクションで保証する。
func (s *masterPromptCache[T]) add(actor racingActor, c T, pages []string, canApply bool) (string, error) {
	var b [18]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	key := base64.RawURLEncoding.EncodeToString(b[:])
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.items == nil {
		s.items = map[string]*masterPreview[T]{}
	}
	for k, p := range s.items {
		if !now.Before(p.expires) {
			delete(s.items, k)
		}
	}
	if len(s.items) >= 128 || len(pages) == 0 {
		return "", errRacingPrompt
	}
	s.items[key] = &masterPreview[T]{actor: actor, expires: now.Add(2 * time.Minute), confirm: c, pages: pages, canApply: canApply}
	return key, nil
}

func masterButtons(prefix, token string, page, total int, canApply bool) []discordgo.MessageComponent {
	var buttons []discordgo.MessageComponent
	button := func(action, label string, style discordgo.ButtonStyle) {
		buttons = append(buttons, discordgo.Button{CustomID: prefix + token + ":" + action, Label: label, Style: style})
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

func masterPreviewPage(prefix string, pages []string, key string, page int, canApply bool) (string, []discordgo.MessageComponent, error) {
	return fmt.Sprintf("%s\n（%d / %d ページ）", pages[page], page+1, len(pages)), masterButtons(prefix, key, page, len(pages), canApply), nil
}

func (s *masterPromptCache[T]) claim(key, action string, actor racingActor, id string) (masterPreview[T], int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.items[key]
	if p == nil || p.actor != actor || !time.Now().Before(p.expires) || !validRacingDiscordID(id) || p.interaction != "" && (p.interaction != id || action != "apply") {
		return masterPreview[T]{}, 0, errRacingPrompt
	}
	switch action {
	case "apply":
		if p.seen+1 != len(p.pages) || !p.canApply {
			return masterPreview[T]{}, 0, errRacingPrompt
		}
		p.interaction = id
	case "cancel":
		delete(s.items, key)
	default:
		page, err := strconv.Atoi(action)
		if err != nil || page < 0 || page >= len(p.pages) || page > p.seen+1 {
			return masterPreview[T]{}, 0, errRacingPrompt
		}
		p.seen = max(p.seen, page)
		return *p, page, nil
	}
	return *p, 0, nil
}
