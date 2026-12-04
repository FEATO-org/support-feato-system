package config

import (
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// RacingDiscordConfig is opt-in and scoped to one existing Discord guild.
type RacingDiscordConfig struct {
	GuildID    string
	ChannelIDs []string
	RoleID     string
}

func racingConfigID(id string) bool {
	v, err := strconv.ParseUint(id, 10, 64)
	return err == nil && v != 0 && strconv.FormatUint(v, 10) == id
}

func NewRacingDiscordConfig(guilds []string) (RacingDiscordConfig, error) {
	return racingDiscordConfig(guilds, os.Getenv)
}

func racingDiscordConfig(guilds []string, env func(string) string) (RacingDiscordConfig, error) {
	g := strings.TrimSpace(env("RACING_DISCORD_GUILD_ID"))
	if g == "" {
		return RacingDiscordConfig{}, nil
	}
	c := RacingDiscordConfig{GuildID: g, RoleID: strings.TrimSpace(env("RACING_DISCORD_ROLE_ID"))}
	if !racingConfigID(g) || !slices.Contains(guilds, g) {
		return RacingDiscordConfig{}, errors.New("racing guild must be listed in GUILD_IDS")
	}
	if c.RoleID != "" && (!racingConfigID(c.RoleID) || c.RoleID == g) {
		return RacingDiscordConfig{}, errors.New("invalid racing role configuration")
	}
	for _, channel := range strings.Split(env("RACING_DISCORD_CHANNEL_IDS"), ",") {
		channel = strings.TrimSpace(channel)
		if !racingConfigID(channel) {
			return RacingDiscordConfig{}, errors.New("invalid racing channel configuration")
		}
		c.ChannelIDs = append(c.ChannelIDs, channel)
	}
	return c, nil
}

const RacingInteractionTimeout = 20 * time.Second
