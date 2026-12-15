package interfaces

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

// ErrRacingLegacyResultMismatch leaves an unrecognised result unproven.
var ErrRacingLegacyResultMismatch = errors.New("racing legacy result evidence mismatch")

// VerifyLegacyRacingResult reads the existing message without editing it.
func (s RacingDiscordSession) VerifyLegacyRacingResult(ctx context.Context, guild, channel, id string, card usecase.PublicRacingCard) error {
	if s.Session == nil || !validRacingDiscordID(s.ApplicationID) || !validRacingDiscordID(guild) ||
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
	if !racingLegacyResultMatches(message, channel, id, s.ApplicationID, card) {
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
	if message == nil || message.ID != id || message.ChannelID != channel || message.Author == nil ||
		message.Author.ID != bot || !message.Author.Bot || card.ID == "" || card.PreActivationSkip {
		return false
	}
	if card.Cancelled {
		if card.State != usecase.Refunded {
			return false
		}
	} else if card.State != usecase.Settled || card.Result == nil || card.Result.RaceID != card.ID ||
		len(card.Entries) == 0 || len(card.Result.Finish) != len(card.Entries) {
		return false
	}
	if !card.Cancelled {
		entries := make(map[int]int, len(card.Entries))
		for _, entry := range card.Entries {
			if entry.HorseID <= 0 || entry.Number <= 0 || entries[entry.HorseID] != 0 {
				return false
			}
			entries[entry.HorseID] = entry.Number
		}
		for _, finish := range card.Result.Finish {
			if finish.Rank <= 0 || entries[finish.HorseID] != finish.Number {
				return false
			}
			delete(entries, finish.HorseID)
		}
	}
	if message.Content != "" || len(message.Embeds) == 0 {
		return false
	}
	var rendered strings.Builder
	for _, embed := range message.Embeds {
		if embed == nil || embed.Title != "" || len(embed.Fields) != 0 {
			return false
		}
		rendered.WriteString(embed.Description)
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
		if legacy == limitRacingText(legacy) && rendered.String() == legacy {
			return true
		}
		stages := racingNarrationStages(atPublication)
		if len(stages) > 0 && rendered.String() == racingPublicNarration(stages[len(stages)-1], atPublication, true) {
			return true
		}
		// #79 以降、#119 より前の投稿も当時の発走・空区間を含めて照合する。
		// 末尾の着順だけで照合すると、異なる実況まで証明済みになってしまう。
		if !card.Cancelled {
			old := racingStagesFromBlocks(atPublication, racingPhaseBlocks(atPublication, true))
			if rendered.String() == racingPublicNarration(old[len(old)-1], atPublication, true) {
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
