package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type RacingOperationsConfig struct {
	Enabled, Automation, Admissions, Notifications, RoleSync bool
	NotificationChannel                                      string
	Poll, FinanceTimeout, DeliveryTimeout, RetryMax          time.Duration
	Discord                                                  RacingDiscordConfig
}

func NewRacingOperationsConfig(guilds []string) (RacingOperationsConfig, error) {
	return ReadRacingOperationsConfig(guilds, os.Getenv)
}

func ReadRacingOperationsConfig(guilds []string, env func(string) string) (RacingOperationsConfig, error) {
	var c RacingOperationsConfig
	var deliveryErr error
	for _, flag := range []struct {
		name     string
		value    *bool
		delivery bool
	}{
		{"RACING_ENABLED", &c.Enabled, false}, {"RACING_AUTOMATION_ENABLED", &c.Automation, false},
		{"RACING_ADMISSIONS_ENABLED", &c.Admissions, false}, {"RACING_NOTIFICATIONS_ENABLED", &c.Notifications, true},
		{"RACING_ROLE_SYNC_ENABLED", &c.RoleSync, true},
	} {
		if raw := strings.TrimSpace(env(flag.name)); raw != "" {
			enabled, err := strconv.ParseBool(raw)
			if err != nil {
				configuration := fmt.Errorf("invalid %s", flag.name)
				if !flag.delivery {
					return RacingOperationsConfig{}, configuration
				}
				deliveryErr = errors.Join(deliveryErr, configuration)
				continue
			}
			*flag.value = enabled
		}
	}
	if !c.Enabled {
		return RacingOperationsConfig{}, nil
	}
	if c.Admissions && !c.Automation {
		return RacingOperationsConfig{}, fmt.Errorf("RACING_ADMISSIONS_ENABLED requires RACING_AUTOMATION_ENABLED")
	}
	for _, param := range []struct {
		name                   string
		value                  *time.Duration
		defaultValue, min, max time.Duration
	}{
		{"RACING_POLL_INTERVAL", &c.Poll, 5 * time.Second, time.Second, 30 * time.Second},
		{"RACING_FINANCE_TIMEOUT", &c.FinanceTimeout, 20 * time.Second, time.Second, time.Minute},
		{"RACING_DELIVERY_TIMEOUT", &c.DeliveryTimeout, 75 * time.Second, 45 * time.Second, 2 * time.Minute},
		{"RACING_WORKER_RETRY_MAX", &c.RetryMax, time.Minute, 30 * time.Second, 10 * time.Minute},
	} {
		*param.value = param.defaultValue
		if raw := strings.TrimSpace(env(param.name)); raw != "" {
			value, err := time.ParseDuration(raw)
			if err != nil || value < param.min || value > param.max {
				configuration := fmt.Errorf("invalid %s (allowed %s to %s)", param.name, param.min, param.max)
				if param.name != "RACING_DELIVERY_TIMEOUT" {
					return RacingOperationsConfig{}, configuration
				}
				deliveryErr = errors.Join(deliveryErr, configuration)
				c.Notifications, c.RoleSync = false, false
				continue
			}
			*param.value = value
		}
	}
	discord, err := racingDiscordConfig(guilds, env)
	if err != nil {
		c.Notifications, c.RoleSync = false, false
		return c, errors.Join(deliveryErr, err)
	}
	if discord.GuildID == "" && (c.Notifications || c.RoleSync) {
		c.Notifications, c.RoleSync = false, false
		return c, errors.Join(deliveryErr, errors.New("Discord delivery requires RACING_DISCORD_GUILD_ID"))
	}
	c.Discord = discord
	c.NotificationChannel = strings.TrimSpace(env("RACING_DISCORD_NOTIFY_CHANNEL_ID"))
	setupErr := deliveryErr
	if c.Notifications && !racingConfigID(c.NotificationChannel) {
		c.Notifications = false
		c.NotificationChannel = ""
		setupErr = errors.Join(setupErr, errors.New("RACING_NOTIFICATIONS_ENABLED requires a valid RACING_DISCORD_NOTIFY_CHANNEL_ID"))
	}
	if c.RoleSync && c.Discord.RoleID == "" {
		c.RoleSync = false
		setupErr = errors.Join(setupErr, errors.New("RACING_ROLE_SYNC_ENABLED requires RACING_DISCORD_ROLE_ID"))
	}
	return c, setupErr
}
