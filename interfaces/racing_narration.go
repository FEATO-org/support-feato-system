package interfaces

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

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
	if r.Cancelled {
		return []string{racingResult(r)}
	}
	if r.Result == nil {
		return nil
	}
	names := map[int]string{}
	for _, e := range r.Entries {
		names[e.HorseID] = e.Name
	}
	titles := map[string]string{"start": "発走", "early": "序盤", "middle": "中盤", "straight": "最後の直線", "finish": "ゴール前"}
	labels := map[string]string{"start_delay": "出遅れ", "recovery_success": "立て直し", "recovery_failure": "立て直せず",
		"flow": "流れに任せる", "drop": "位置を下げる", "fall_back": "後方へ", "pulling": "掛かる",
		"runaway": "大きくリード", "move_up": "進出", "early": "早仕掛け", "standard": "仕掛け", "late": "遅仕掛け",
		"blocked": "進路が塞がる", "fade": "失速", "duel": "競り合い"}
	var out []string
	title := fmt.Sprintf("**%s** | %s", r.Name, r.ID)
	for _, key := range []string{"start", "early", "middle", "straight", "finish"} {
		var lines []string
		for _, e := range r.Result.Events {
			if e.Phase == key && labels[e.Type] != "" && names[e.HorseID] != "" {
				lines = append(lines, names[e.HorseID]+"　"+labels[e.Type])
			}
		}
		if len(lines) == 0 {
			lines = append(lines, "この区間の公開イベント記録はありません。")
		}
		out = append(out, limitRacingText(title+"\n**"+titles[key]+"**\n"+strings.Join(lines, "\n")))
	}
	return append(out, racingResult(r))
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
	stages := racingNarrationStages(race)
	if n.Summary && len(stages) > 0 && p.MessageID == "" {
		stages = stages[len(stages)-1:]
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
		if p.NextStage > 0 {
			if err := wait(ctx, duration/time.Duration(len(stages)-1)); err != nil {
				return p, err
			}
		}
		stage := limitRacingText(stages[p.NextStage])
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
				p.MessageID, e = n.Client.SendRacingMessage(ctx, n.Channel, stage)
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
