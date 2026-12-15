package config

import "testing"

func TestDiscordSettingsAtStartup(t *testing.T) {
	env := map[string]string{"DISCORD_TOKEN": "fixture", "GUILD_IDS": " 1, 2,1 ", "NOTIFY_CHANNEL_ID": "3", "APP_MODE": "fixture-dev"}
	for _, flag := range []string{"", "1", "TRUE", " true", "false", "true"} {
		env["DISCORD_DELETE_COMMANDS_ON_SHUTDOWN"] = flag
		seen := map[string]bool{}
		cfg, err := LoadDiscordSettings(func(key string) string {
			if seen[key] {
				t.Fatalf("read %s twice", key)
			}
			seen[key] = true
			return env[key]
		})
		if err != nil || cfg.AppMode != "fixture-dev" || cfg.DeleteCommandsOnShutdown != (flag == "true") || len(cfg.GuildIDs) != 2 || cfg.GuildIDs[0] != "1" || cfg.GuildIDs[1] != "2" || cfg.NotifyChannelID != "3" {
			t.Fatal("settings do not match")
		}
	}
	for _, ids := range []string{"0", "1,", "1,,2", "1,foo", "-1", "01", "18446744073709551616"} {
		env["GUILD_IDS"] = ids
		if _, err := LoadDiscordSettings(func(k string) string { return env[k] }); err == nil {
			t.Fatalf("invalid IDs accepted: %q", ids)
		}
	}
	env["GUILD_IDS"], env["NOTIFY_CHANNEL_ID"] = "", ""
	cfg, err := LoadDiscordSettings(func(k string) string { return env[k] })
	if err != nil || len(cfg.GuildIDs) != 0 || cfg.NotifyChannelID != "" {
		t.Fatal("empty guild list must not become global")
	}
}
