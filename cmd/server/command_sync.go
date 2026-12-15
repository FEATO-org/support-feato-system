package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/FEATO-org/support-feato-system/config"
	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

// 1つの RacingTimer だけが更新し、全ワーカー停止後にのみ削除処理が読む。
// API に渡した内容ではなく、応答で確認できた所有範囲だけを保持する。
type commandReceipt struct {
	key                    commandKey
	application, guild, id string
}

type commandSync struct {
	registry  *commandRegistry
	client    interfaces.RacingDiscordSession
	allowed   []string
	settings  func(context.Context) (usecase.RacingSettings, error)
	applied   map[string][]commandReceipt
	notBefore time.Time
	halted    bool
	unmanaged bool
}

var (
	errUnmanaged      = errors.New("unmanaged application command")
	errCommandReceipt = errors.New("invalid command response")
	errScopeChanged   = errors.New("racing guild changed")
)

func guildRef(guild string) string {
	digest := sha256.Sum256([]byte(guild))
	return fmt.Sprintf("%x", digest[:6])
}

func (s *commandSync) target(ctx context.Context) (string, error) {
	settings, err := s.settings(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("discord job=command_sync operation=settings %s", racingFailureFields(err))
		}
		return "", err
	}
	if settings.GuildID != "" && !config.ValidDiscordID(settings.GuildID) {
		log.Print("discord job=command_sync operation=settings failure=invalid_guild")
		return "", errRegistry
	}
	// 行なし・空・許可外は正常な読み取り。許可外そのものは操作しない。
	if !slices.Contains(s.allowed, settings.GuildID) {
		return "", nil
	}
	return settings.GuildID, nil
}

func (s *commandSync) reconcile(ctx context.Context) error {
	if s.halted || time.Now().Before(s.notBefore) || ctx.Err() != nil {
		return ctx.Err()
	}
	target, err := s.target(ctx)
	if err != nil {
		return err
	}
	// 定義はプロセス内で固定。Guild の状態は未確認・通常＋管理・公開込みの3種類。
	var pending []string
	if target != "" && len(s.applied[target]) != len(s.registry.all) {
		pending = append(pending, target)
	}
	for _, guild := range s.allowed {
		if guild != target && len(s.applied[guild]) != len(s.registry.core) {
			pending = append(pending, guild)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	// PUT は同一 Application の全種別を置換するため、書く前に対象全体を棚卸しする。
	for _, guild := range pending {
		err := s.request(ctx, guild, "list", "all", "", func(opts ...discordgo.RequestOption) error {
			current, err := s.client.Session.ApplicationCommands(s.client.ApplicationID, guild, opts...)
			if err != nil {
				return err
			}
			_, err = s.receipts(guild, current, nil)
			return err
		})
		if err != nil {
			return err
		}
	}
	for _, guild := range pending {
		// 再試行や API 待ちの間に設定が変わった場合、旧設定で削除を続けない。
		current, err := s.target(ctx)
		if err != nil {
			return err
		}
		if current != target {
			log.Print("discord job=command_sync status=deferred reason=scope_changed")
			return errScopeChanged
		}
		desired, name := s.registry.core, "core"
		if guild == target {
			desired, name = s.registry.all, "all"
		}
		if len(desired) == 0 {
			return errRegistry
		}
		err = s.request(ctx, guild, "overwrite", name, "", func(opts ...discordgo.RequestOption) error {
			// 送信後に応答を失うと旧IDの所有も不明。再確認まで終了時削除を禁じる。
			delete(s.applied, guild)
			result, err := s.client.Session.ApplicationCommandBulkOverwrite(s.client.ApplicationID, guild, desired, opts...)
			if err != nil {
				return err
			}
			confirmed, err := s.receipts(guild, result, desired)
			if err == nil {
				s.applied[guild] = confirmed
			}
			return err
		})
		if err != nil {
			// 公開先を先頭にしたため、成功するまで旧 Guild の公開定義は残る。
			return err
		}
	}
	log.Print("discord job=command_sync status=ok")
	return nil
}

// GET は管理下の既存定義の任意の部分集合、PUT は要求と完全に対応する集合だけを許可。
// ID が維持されることも、Discord が配列の順序を維持することも仮定しない。
func (s *commandSync) receipts(guild string, response, desired []*discordgo.ApplicationCommand) ([]commandReceipt, error) {
	if response == nil || desired != nil && len(response) != len(desired) {
		return nil, errCommandReceipt
	}
	seen, ids := map[commandKey]bool{}, map[string]bool{}
	var confirmed []commandReceipt
	for _, d := range response {
		if d == nil || d.ApplicationID != s.client.ApplicationID || d.GuildID != guild ||
			!config.ValidDiscordID(d.ID) || ids[d.ID] || seen[keyOf(d)] {
			return nil, errCommandReceipt
		}
		for other, receipts := range s.applied {
			if other != guild && slices.ContainsFunc(receipts, func(r commandReceipt) bool { return r.id == d.ID }) {
				return nil, errCommandReceipt
			}
		}
		key := keyOf(d)
		if s.registry.handlers[key] == nil {
			return nil, errUnmanaged
		}
		seen[key], ids[d.ID] = true, true
		confirmed = append(confirmed, commandReceipt{key: key, application: d.ApplicationID, guild: d.GuildID, id: d.ID})
	}
	for _, d := range desired {
		if !seen[keyOf(d)] {
			return nil, errCommandReceipt
		}
	}
	return confirmed, nil
}

// SDK は本文の retry_after を読むが Retry-After ヘッダーは返さない。
// コマンド単位で両者の長い方を採用し、他の Session 利用者の設定は変更しない。
type commandTransport struct {
	next       http.RoundTripper
	retryAfter time.Duration
}

func (t *commandTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.next.RoundTrip(req)
	if err == nil && resp.StatusCode == http.StatusTooManyRequests {
		seconds, parseErr := strconv.ParseFloat(resp.Header.Get("Retry-After"), 64)
		if parseErr == nil && seconds > 0 {
			t.retryAfter = time.Duration(seconds * float64(time.Second))
		}
	}
	return resp, err
}

// SDK v0.29.0 は429で context を見ずに sleep し、502では直ちに再送する。
// 当該リクエストに限り再送を同期ループに集約。SDK の既知の bucket 待ちも先に確認する。
func (s *commandSync) request(ctx context.Context, guild, operation, name, id string, call func(...discordgo.RequestOption) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	app, session := s.client.ApplicationID, s.client.Session
	if !config.ValidDiscordID(app) || !config.ValidDiscordID(guild) || !slices.Contains(s.allowed, guild) {
		return errRegistry
	}
	bucket := discordgo.EndpointApplicationGuildCommands(app, guild)
	if operation == "list" {
		bucket = "GET " + bucket
	} else if operation == "delete" {
		bucket = discordgo.EndpointApplicationGuildCommand(app, guild, id)
	}
	limiter := session.Ratelimiter
	b := limiter.GetBucket(bucket)
	b.Lock()
	wait := limiter.GetWaitTime(b, 1)
	b.Unlock()
	start := time.Now()
	var err error
	wait = max(wait, time.Until(s.notBefore))
	if wait <= 0 {
		client := *session.Client
		transport := &commandTransport{next: client.Transport}
		if transport.next == nil {
			transport.next = http.DefaultTransport
		}
		client.Transport = transport
		err = call(discordgo.WithContext(ctx), discordgo.WithClient(&client), discordgo.WithRetryOnRatelimit(false), discordgo.WithRestRetries(0))
		wait = transport.retryAfter
	}
	var limit *discordgo.RateLimitError
	if errors.As(err, &limit) && limit.RateLimit != nil && limit.TooManyRequests != nil {
		wait = max(wait, limit.RetryAfter)
	}
	var rest *discordgo.RESTError
	switch {
	case wait > 0:
		// retry_after は通常の backoff の上限よりも優先する。
		s.notBefore = time.Now().Add(wait + time.Millisecond)
		err = &discordgo.RateLimitError{RateLimit: &discordgo.RateLimit{TooManyRequests: &discordgo.TooManyRequests{RetryAfter: wait}}}
	case errors.As(err, &rest) && rest.Response != nil:
		status := rest.Response.StatusCode
		if operation == "delete" && status == http.StatusNotFound && rest.Message != nil && rest.Message.Code == discordgo.ErrCodeUnknownApplicationCommand {
			err = nil
		} else if operation != "delete" && status >= 400 && status < 500 && status != http.StatusTooManyRequests && status != http.StatusRequestTimeout {
			s.halted = true
		}
	case errors.Is(err, errUnmanaged):
		s.halted, s.unmanaged = true, true
	}
	job := "command_sync"
	if operation == "delete" {
		job = "command_cleanup"
	}
	fields := interfaces.DiscordCommandFields(operation, name, time.Since(start), err)
	if errors.Is(err, errUnmanaged) {
		fields += " reason=unmanaged"
	} else if errors.Is(err, errCommandReceipt) {
		fields += " reason=invalid_response"
	}
	if s.halted && operation != "delete" {
		fields += " retry=false"
	}
	log.Printf("discord job=%s guild_ref=%s %s", job, guildRef(guild), fields)
	return err
}
