package interfaces

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

// ErrRacingLegacyResultMismatch leaves an unrecognised result unproven.
var ErrRacingLegacyResultMismatch = errors.New("racing legacy result evidence mismatch")

// VerifyLegacyRacingResult reads the existing message without editing it.
func (s RacingDiscordSession) VerifyLegacyRacingResult(ctx context.Context, guild, channel, id string, card usecase.PublicRacingCard) error {
	if s.Session == nil || !validRacingDiscordID(s.BotUserID) || !validRacingDiscordID(guild) ||
		!validRacingDiscordID(channel) || !validRacingDiscordID(id) {
		return ErrRacingLegacyResultMismatch
	}
	// DiscordGo の共有バケット待機は context を監視しない。照合専用の
	// REST セッションを各読取に使い、通常配送のバケットを占有しない。
	reader, err := racingLegacyReadSession(s.Session)
	if err != nil {
		return ErrRacingDiscordRequest
	}
	ch, err := reader.Channel(channel, discordgo.WithContext(ctx), discordgo.WithRetryOnRatelimit(false), discordgo.WithRestRetries(0))
	if err != nil {
		return racingLegacyReadError(err, false)
	}
	if ch == nil || ch.ID != channel || ch.GuildID != guild {
		return ErrRacingLegacyResultMismatch
	}
	reader, err = racingLegacyReadSession(s.Session)
	if err != nil {
		return ErrRacingDiscordRequest
	}
	message, err := reader.ChannelMessage(channel, id, discordgo.WithContext(ctx), discordgo.WithRetryOnRatelimit(false), discordgo.WithRestRetries(0))
	if err != nil {
		return racingLegacyReadError(err, true)
	}
	if !racingLegacyResultMatches(message, channel, id, s.BotUserID, card) ||
		(message.GuildID != "" && message.GuildID != guild) {
		return ErrRacingLegacyResultMismatch
	}
	return nil
}

func racingLegacyReadSession(shared *discordgo.Session) (*discordgo.Session, error) {
	reader, err := discordgo.New(shared.Token)
	if err != nil {
		return nil, err
	}
	reader.Client = shared.Client
	reader.UserAgent = shared.UserAgent
	reader.StateEnabled = false
	return reader, nil
}

func racingLegacyReadError(err error, message bool) error {
	var rest *discordgo.RESTError
	if errors.As(err, &rest) && rest.Response != nil {
		if rest.Response.StatusCode == http.StatusTooManyRequests {
			return &racingRateLimit{delay: time.Minute}
		}
		if message && rest.Response.StatusCode == http.StatusNotFound {
			return ErrRacingNarrationMissing
		}
	}
	return narrationAPIError(err, false)
}

func racingLegacyResultMatches(message *discordgo.Message, channel, id, bot string, card usecase.PublicRacingCard) bool {
	if !racingBotPublication(message, channel, bot) || message.ID != id || !racingPublicationReady(card) ||
		(card.State != usecase.Settled && card.State != usecase.Refunded) {
		return false
	}
	// 旧版は最終ステージ、Summary、既存メッセージの復旧編集のいずれも
	// racingResult を使用する。切詰めで着順が欠ける場合は同一性を証明できない。
	states := []usecase.FinanceRaceState{usecase.ResultConfirmed, usecase.Settled}
	if card.Cancelled {
		states = []usecase.FinanceRaceState{usecase.Cancelled, usecase.Refunded}
	}
	for _, state := range states {
		atPublication := card
		atPublication.State = state
		legacy := racingResult(atPublication)
		if legacy == limitRacingText(legacy) && racingPublicationText(message, legacy) {
			return true
		}
		stages := racingNarrationStages(atPublication)
		if len(stages) > 0 && racingPublicationText(message, racingPublicNarration(stages[len(stages)-1], atPublication, true)) {
			return true
		}
		// #79 以降、#119 より前の投稿も当時の発走・空区間を含めて照合する。
		// 末尾の着順だけで照合すると、異なる実況まで証明済みになってしまう。
		if !card.Cancelled {
			old := racingStagesFromBlocks(atPublication, racingPhaseBlocks(atPublication, true))
			if racingPublicationText(message, racingPublicNarration(old[len(old)-1], atPublication, true)) {
				return true
			}
		}
	}
	// 導入前の投稿に限り、旧版の「記録なし」行のない本文とも完全一致で照合する。
	if card.Owners.Legacy {
		card.Owners = usecase.RacingCardOwners{}
		return racingLegacyResultMatches(message, channel, id, bot, card)
	}
	return false
}
