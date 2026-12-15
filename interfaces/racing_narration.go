package interfaces

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

var (
	ErrRacingNarrationMissing   = errors.New("racing narration message was deleted")
	ErrRacingNarrationUncertain = errors.New("racing narration send outcome is uncertain")
	ErrRacingNarrationBusy      = errors.New("racing narration is already in progress")
	ErrRacingDeliveryPermission = errors.New("racing Discord destination is inaccessible")
)

type RacingNarrationClient interface {
	SendRacingMessage(context.Context, string, string) (string, error)
	EditRacingMessage(context.Context, string, string, string) error
}

type racingNarrationReader interface {
	Card(context.Context, string) (usecase.PublicRacingCard, error)
}

type RacingNarrationProgress struct {
	RaceID, Channel, MessageID string
	NextStage                  int
	Complete, SendUncertain    bool
}

// RacingNarrator only reads confirmed results. P5 can persist the progress
// returned on success or failure and resume it with the same message ID.
type RacingNarrator struct {
	Reader         racingNarrationReader
	Client         RacingNarrationClient
	Channel        string
	Normal, Graded time.Duration
	// Summary sends only the final result when replaying an old event.
	Summary bool
	Wait    func(context.Context, time.Duration) error
	// Checkpoint can persist a send intent before its outcome is known, then
	// the message ID and stage after each successful Discord operation.
	Checkpoint func(context.Context, RacingNarrationProgress) error
	// BeforeSend revalidates the destination immediately before every API attempt.
	BeforeSend func(context.Context) error
	mu         sync.Mutex
	active     map[string]bool
	recent     map[string]RacingNarrationProgress
	order      []string
}

func racingWait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func racingNarrationStages(r usecase.PublicRacingCard) []string {
	return racingStagesFromBlocks(r, racingNarrationBlocks(r))
}

func racingStagesFromBlocks(r usecase.PublicRacingCard, blocks []string) []string {
	if r.Cancelled {
		return []string{racingResult(r)}
	}
	if r.Result == nil {
		return nil
	}
	out := make([]string, 0, 6)
	text := fmt.Sprintf("**%s** | %s", r.Name, r.ID)
	for _, block := range blocks {
		// 空区間でも演出の待機と配送 checkpoint は同じ地点に残す。
		if block != "" {
			text += "\n\n" + block
		}
		out = append(out, text)
	}
	winner := ""
	var first []int
	for _, finish := range r.Result.Finish {
		if finish.Rank == 1 {
			first = append(first, finish.HorseID)
		}
	}
	if len(first) == 1 {
		for _, entry := range r.Entries {
			if entry.HorseID == first[0] {
				winner = fmt.Sprintf("%d番%sが1着でゴールイン！\n", entry.Number, entry.Name)
				break
			}
		}
	}
	return append(out, text+"\n\n**確定着順**\n"+winner+racingResult(r))
}

type racingRateLimit struct{ delay time.Duration }

func (r *racingRateLimit) Error() string { return "racing Discord rate limited" }

func racingDiscordRetry(ctx context.Context, wait func(context.Context, time.Duration) error, f func() error) error {
	err := f()
	var limited *racingRateLimit
	if errors.As(err, &limited) && limited.delay >= 0 && limited.delay <= 30*time.Second {
		if err := wait(ctx, limited.delay); err != nil {
			return err
		}
		return f()
	}
	return err
}

func (n *RacingNarrator) Narrate(ctx context.Context, id string, previous RacingNarrationProgress) (p RacingNarrationProgress, err error) {
	if ctx.Err() != nil {
		return previous, ctx.Err()
	}
	if !validRacingDiscordID(n.Channel) || id == "" || (previous.RaceID != "" && previous.RaceID != id) ||
		(previous.Channel != "" && previous.Channel != n.Channel) || previous.NextStage < 0 ||
		previous.Complete && previous.MessageID == "" {
		return previous, usecase.ErrFinanceState
	}
	n.mu.Lock()
	if n.active == nil {
		n.active = map[string]bool{}
		n.recent = map[string]RacingNarrationProgress{}
	}
	if n.active[id] {
		n.mu.Unlock()
		return previous, ErrRacingNarrationBusy
	}
	p = previous
	if stored, ok := n.recent[id]; ok {
		if p.MessageID == "" || p.MessageID == stored.MessageID &&
			(stored.NextStage >= p.NextStage || stored.Complete) {
			p = stored
		}
	}
	if p.Complete {
		n.mu.Unlock()
		return p, nil
	}
	n.active[id] = true
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		delete(n.active, id)
		if p.MessageID == "" && !p.SendUncertain {
			return
		}
		if _, ok := n.recent[id]; !ok {
			n.order = append(n.order, id)
		}
		n.recent[id] = p
		if len(n.order) > 512 {
			delete(n.recent, n.order[0])
			n.order = n.order[1:]
		}
	}()
	if p.SendUncertain && p.MessageID == "" {
		return p, ErrRacingNarrationUncertain
	}
	race, err := n.Reader.Card(ctx, id)
	if err != nil {
		return p, err
	}
	if race.ID != id || (n.Checkpoint != nil && !racingPublicationReady(race)) {
		return p, usecase.ErrFinanceInvariant
	}
	stages := racingNarrationStages(race)
	if len(stages) > 0 && len(utf16.Encode([]rune(racingPublicNarration(stages[len(stages)-1], race, true)))) > 5900 {
		return p, errors.New("racing result exceeds Discord embed limits")
	}
	if n.Summary && len(stages) > 0 {
		// Existing stage numbers came from older versions; a recovery edit is
		// always the full final message and gets a new final checkpoint.
		if p.MessageID != "" {
			p.NextStage = len(stages) - 1
		} else {
			stages = stages[len(stages)-1:]
		}
	}
	if len(stages) == 0 || p.NextStage >= len(stages) || p.NextStage != 0 && p.MessageID == "" {
		return p, usecase.ErrFinanceState
	}
	p.RaceID, p.Channel = id, n.Channel
	duration := n.Normal
	if duration <= 0 {
		duration = 20 * time.Second
	}
	if race.Grade != "" && race.Grade != "none" {
		duration = n.Graded
		if duration <= 0 {
			duration = 40 * time.Second
		}
	}
	wait := n.Wait
	if wait == nil {
		wait = racingWait
	}
	for p.NextStage < len(stages) {
		if err := ctx.Err(); err != nil {
			return p, err
		}
		if p.NextStage > 0 && !n.Summary {
			if err := wait(ctx, duration/time.Duration(len(stages)-1)); err != nil {
				return p, err
			}
		}
		stage := racingPublicNarration(stages[p.NextStage], race, p.NextStage == len(stages)-1)
		if len(utf16.Encode([]rune(stage))) > 5900 {
			return p, errors.New("racing result exceeds Discord embed limits")
		}
		components := []discordgo.MessageComponent{}
		if p.NextStage == len(stages)-1 {
			components = racingResultButtons(id)
		}
		notice, structured := n.Client.(interface {
			SendRacingNarration(context.Context, string, string, []discordgo.MessageComponent) (string, error)
			EditRacingNarration(context.Context, string, string, string, []discordgo.MessageComponent) error
		})
		if p.MessageID == "" {
			if n.Checkpoint != nil {
				p.SendUncertain = true
				if err := n.Checkpoint(ctx, p); err != nil {
					p.SendUncertain = false
					return p, err
				}
			}
			if err := racingDiscordRetry(ctx, wait, func() (e error) {
				if n.BeforeSend != nil {
					if e = n.BeforeSend(ctx); e != nil {
						return e
					}
				}
				if structured {
					p.MessageID, e = notice.SendRacingNarration(ctx, n.Channel, stage, components)
				} else {
					p.MessageID, e = n.Client.SendRacingMessage(ctx, n.Channel, stage)
				}
				return e
			}); err != nil {
				p.SendUncertain = errors.Is(err, ErrRacingNarrationUncertain)
				if n.Checkpoint != nil && !p.SendUncertain {
					return p, errors.Join(err, n.Checkpoint(ctx, p))
				}
				return p, err
			}
			if p.MessageID == "" {
				p.SendUncertain = true
				return p, ErrRacingNarrationUncertain
			}
		} else if err := racingDiscordRetry(ctx, wait, func() error {
			if n.BeforeSend != nil {
				if err := n.BeforeSend(ctx); err != nil {
					return err
				}
			}
			if structured {
				return notice.EditRacingNarration(ctx, n.Channel, p.MessageID, stage, components)
			}
			return n.Client.EditRacingMessage(ctx, n.Channel, p.MessageID, stage)
		}); err != nil {
			return p, err
		}
		p.SendUncertain = false
		p.NextStage++
		p.Complete = p.NextStage == len(stages)
		if n.Checkpoint != nil {
			if err := n.Checkpoint(ctx, p); err != nil {
				return p, err
			}
		}
	}
	return p, nil
}

func narrationAPIError(err error, sending bool) error {
	if err == nil {
		return nil
	}
	var limited *discordgo.RateLimitError
	if errors.As(err, &limited) && limited.RateLimit != nil {
		return &racingRateLimit{delay: limited.RetryAfter}
	}
	if racingRESTCode(err) == discordgo.ErrCodeUnknownMessage {
		return ErrRacingNarrationMissing
	}
	var rest *discordgo.RESTError
	if errors.As(err, &rest) && rest.Response != nil && (rest.Response.StatusCode == 403 || rest.Response.StatusCode == 404) {
		return ErrRacingDeliveryPermission
	}
	if sending {
		if !errors.As(err, &rest) || rest.Response == nil || rest.Response.StatusCode >= 500 {
			return ErrRacingNarrationUncertain
		}
	}
	if rest != nil && rest.Response != nil && rest.Response.StatusCode >= 500 {
		return errors.Join(ErrRacingDiscordRequest, ErrRacingDiscordServer)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return ErrRacingDiscordRequest
}

func (s RacingDiscordSession) SendRacingMessage(ctx context.Context, channel, content string) (string, error) {
	return s.SendRacingNotice(ctx, channel, content, nil)
}

func (s RacingDiscordSession) EditRacingMessage(ctx context.Context, channel, id, content string) error {
	return s.EditRacingNotice(ctx, channel, id, content, []discordgo.MessageComponent{})
}

// SendRacingNotice sends a structured notice while preserving the same
// uncertain-send classification used by narration.
func (s RacingDiscordSession) SendRacingNotice(ctx context.Context, channel, content string, components []discordgo.MessageComponent) (string, error) {
	m, err := s.Session.ChannelMessageSendComplex(channel, &discordgo.MessageSend{Embeds: []*discordgo.MessageEmbed{{Description: limitRacingText(content)}}, Components: components, AllowedMentions: racingMentions()}, discordgo.WithContext(ctx), discordgo.WithRetryOnRatelimit(false), discordgo.WithRestRetries(0))
	if err != nil {
		return "", narrationAPIError(err, true)
	}
	return m.ID, nil
}

func (s RacingDiscordSession) EditRacingNotice(ctx context.Context, channel, id, content string, components []discordgo.MessageComponent) error {
	msg := discordgo.NewMessageEdit(channel, id)
	empty := ""
	msg.Content = &empty
	embeds := []*discordgo.MessageEmbed{{Description: limitRacingText(content)}}
	msg.Embeds = &embeds
	msg.Components = &components
	msg.AllowedMentions = racingMentions()
	_, err := s.Session.ChannelMessageEditComplex(msg, discordgo.WithContext(ctx), discordgo.WithRetryOnRatelimit(false), discordgo.WithRestRetries(0))
	return narrationAPIError(err, false)
}

// SendRacingNarration and EditRacingNarration keep the final component and
// the full rendered text in the same Discord operation.
func (s RacingDiscordSession) SendRacingNarration(ctx context.Context, channel, content string, components []discordgo.MessageComponent) (string, error) {
	if !validRacingDiscordID(s.BotUserID) {
		return "", ErrRacingDeliveryPermission
	}
	m, err := s.Session.ChannelMessageSendComplex(channel, &discordgo.MessageSend{Embeds: racingNarrationEmbeds(content), Components: components, AllowedMentions: racingMentions()}, discordgo.WithContext(ctx), discordgo.WithRetryOnRatelimit(false), discordgo.WithRestRetries(0))
	if err != nil {
		return "", narrationAPIError(err, true)
	}
	if !racingNarrationReceipt(m, channel, "", s.BotUserID, content, components) {
		// HTTP 成功だけでは投稿を確定しない。再 POST せず管理者照合を待つ。
		return "", ErrRacingNarrationUncertain
	}
	return m.ID, nil
}

func (s RacingDiscordSession) EditRacingNarration(ctx context.Context, channel, id, content string, components []discordgo.MessageComponent) error {
	if !validRacingDiscordID(s.BotUserID) || !validRacingDiscordID(id) {
		return ErrRacingDeliveryPermission
	}
	msg := discordgo.NewMessageEdit(channel, id)
	empty := ""
	msg.Content = &empty
	embeds := racingNarrationEmbeds(content)
	msg.Embeds = &embeds
	msg.Components = &components
	msg.AllowedMentions = racingMentions()
	m, err := s.Session.ChannelMessageEditComplex(msg, discordgo.WithContext(ctx), discordgo.WithRetryOnRatelimit(false), discordgo.WithRestRetries(0))
	if err != nil {
		return narrationAPIError(err, false)
	}
	if !racingNarrationReceipt(m, channel, id, s.BotUserID, content, components) {
		return ErrRacingNarrationUncertain
	}
	return nil
}

// Phase boundaries make long commentary easier to read across embeds.
func racingNarrationEmbeds(content string) []*discordgo.MessageEmbed {
	units := utf16.Encode([]rune(content))
	var embeds []*discordgo.MessageEmbed
	for len(units) > 4000 {
		end := 4000
		if units[end-1] >= 0xd800 && units[end-1] <= 0xdbff {
			end--
		}
		phaseEnd := 0
		lineEnd := 0
		for i := 1; i < end; i++ {
			if units[i-1] == '\n' && units[i] == '\n' {
				phaseEnd = i + 1
			}
			if units[i] == '\n' {
				lineEnd = i + 1
			}
		}
		if phaseEnd > 0 {
			end = phaseEnd
		} else if lineEnd > 0 {
			end = lineEnd
		}
		embeds = append(embeds, &discordgo.MessageEmbed{Description: string(utf16.Decode(units[:end]))})
		units = units[end:]
	}
	if len(units) > 0 {
		embeds = append(embeds, &discordgo.MessageEmbed{Description: string(utf16.Decode(units))})
	}
	return embeds
}
