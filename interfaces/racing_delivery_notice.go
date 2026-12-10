package interfaces

import (
	"context"
	"strings"

	"github.com/bwmarrin/discordgo"

	"github.com/FEATO-org/support-feato-system/usecase"
)

func racingCheckpointedNotice(kind string) bool {
	return kind == "open" || kind == "close" || kind == "race_pnl" || kind == "race_pnl_page"
}

func (w *RacingDeliveryWorker) beforeRacingNotice(ctx context.Context, j usecase.RacingDeliveryJob) error {
	if gate, ok := w.Store.(interface {
		CheckDeliveryLease(context.Context, usecase.RacingDeliveryJob) error
	}); ok {
		if err := gate.CheckDeliveryLease(ctx, j); err != nil {
			return err
		}
	}
	if j.Kind == "open" || j.Kind == "reminder" || j.Kind == "close" {
		if gate, ok := w.Store.(interface {
			RaceNoticeEligibility(context.Context, usecase.RacingDeliveryJob, string) error
		}); ok {
			return gate.RaceNoticeEligibility(ctx, j, w.Guild)
		}
		if j.Kind == "close" {
			return usecase.ErrFinanceState
		}
		if j.Kind == "reminder" {
			gate, ok := w.Store.(interface {
				ReminderEligible(context.Context, usecase.RacingDeliveryJob) (bool, error)
			})
			if !ok {
				return usecase.ErrFinanceState
			}
			eligible, err := gate.ReminderEligible(ctx, j)
			if err != nil {
				return err
			}
			if !eligible {
				return usecase.ErrDeliveryOutOfScope
			}
		}
	}
	if j.Kind == "race_pnl" || j.Kind == "race_pnl_page" {
		gate, ok := w.Store.(interface {
			RacePNLEligible(context.Context, usecase.RacingDeliveryJob, string) (bool, error)
		})
		if !ok {
			return usecase.ErrFinanceState
		}
		eligible, err := gate.RacePNLEligible(ctx, j, w.Guild)
		if err != nil {
			return err
		}
		if !eligible {
			return usecase.ErrDeliveryOutOfScope
		}
		return nil
	}
	if gate, ok := w.Store.(interface {
		MessageEligible(context.Context, usecase.RacingDeliveryJob, string) (bool, error)
	}); ok {
		eligible, err := gate.MessageEligible(ctx, j, w.Guild)
		if err != nil {
			return err
		}
		if !eligible {
			return usecase.ErrDeliveryOutOfScope
		}
	}
	return nil
}

// VerifyRacingNoticeMessage checks an operator-reconciled message before the
// worker edits it. Narration continues to render from the saved race snapshot.
func (s RacingDiscordSession) VerifyRacingNoticeMessage(ctx context.Context, channel, id, race string) error {
	message, err := s.Session.ChannelMessage(channel, id, discordgo.WithContext(ctx),
		discordgo.WithRetryOnRatelimit(false), discordgo.WithRestRetries(0))
	if err != nil {
		return narrationAPIError(err, false)
	}
	if message == nil || message.ID != id || message.ChannelID != channel || message.Author == nil || message.Author.ID != s.ApplicationID {
		return ErrRacingDeliveryPermission
	}
	for _, embed := range message.Embeds {
		if embed != nil && strings.Contains(embed.Description, race) {
			return nil
		}
	}
	return ErrRacingDeliveryPermission
}
