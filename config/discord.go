package config

import (
	"errors"
	"slices"
	"strconv"
	"strings"
)

type DiscordConfig struct {
	NotifyChannelID string
}

// DiscordSettings は起動時に一度だけ読み、ハンドラーにはトークンを渡さない。
type DiscordSettings struct {
	Token    string
	GuildIDs []string
	DiscordConfig
	AppMode                  string
	DeleteCommandsOnShutdown bool
	DevelopmentApplicationID string
	SingleProcess            bool
}

func ValidDiscordID(id string) bool {
	n, err := strconv.ParseUint(id, 10, 64)
	return err == nil && n != 0 && strconv.FormatUint(n, 10) == id
}

func LoadDiscordSettings(getenv func(string) string) (DiscordSettings, error) {
	cfg := DiscordSettings{
		Token:                    getenv("DISCORD_TOKEN"),
		DiscordConfig:            DiscordConfig{NotifyChannelID: strings.TrimSpace(getenv("NOTIFY_CHANNEL_ID"))},
		AppMode:                  getenv("APP_MODE"),
		DeleteCommandsOnShutdown: getenv("DISCORD_DELETE_COMMANDS_ON_SHUTDOWN") == "true",
		DevelopmentApplicationID: getenv("DISCORD_DEVELOPMENT_APPLICATION_ID"),
		SingleProcess:            getenv("DISCORD_SINGLE_PROCESS") == "true",
	}
	if cfg.Token == "" || strings.ContainsAny(cfg.Token, " \t\n\r") {
		return DiscordSettings{}, errors.New("missing or invalid DISCORD_TOKEN")
	}
	if cfg.NotifyChannelID != "" && !ValidDiscordID(cfg.NotifyChannelID) {
		return DiscordSettings{}, errors.New("invalid NOTIFY_CHANNEL_ID")
	}
	// 空リストを Global scope の空文字に変換しない。部分的に壊れた設定も拒否する。
	if ids := strings.TrimSpace(getenv("GUILD_IDS")); ids != "" {
		for _, id := range strings.Split(ids, ",") {
			id = strings.TrimSpace(id)
			if !ValidDiscordID(id) {
				return DiscordSettings{}, errors.New("invalid GUILD_IDS")
			}
			if !slices.Contains(cfg.GuildIDs, id) {
				cfg.GuildIDs = append(cfg.GuildIDs, id)
			}
		}
	}
	return cfg, nil
}
