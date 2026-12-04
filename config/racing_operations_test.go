package config

import "testing"

func TestRacingOperationsConfig(t *testing.T) {
	for _, tc := range []struct {
		name                                               string
		env                                                map[string]string
		enabled, admissions, notifications, roles, wantErr bool
	}{
		{name: "disabled despite P4 routing", env: map[string]string{"RACING_DISCORD_GUILD_ID": "11"}},
		{name: "master toggle does not start workers", env: map[string]string{"RACING_ENABLED": "true"}, enabled: true},
		{name: "admissions require automation", env: map[string]string{"RACING_ENABLED": "true", "RACING_ADMISSIONS_ENABLED": "true"}, wantErr: true},
		{name: "notifications require channel", env: map[string]string{"RACING_ENABLED": "true", "RACING_NOTIFICATIONS_ENABLED": "true", "RACING_DISCORD_GUILD_ID": "11", "RACING_DISCORD_CHANNEL_IDS": "22"}, enabled: true, wantErr: true},
		{name: "invalid poll", env: map[string]string{"RACING_ENABLED": "true", "RACING_POLL_INTERVAL": "0s"}, wantErr: true},
		{name: "full configuration", env: map[string]string{
			"RACING_ENABLED": "true", "RACING_AUTOMATION_ENABLED": "true", "RACING_ADMISSIONS_ENABLED": "true",
			"RACING_NOTIFICATIONS_ENABLED": "true", "RACING_ROLE_SYNC_ENABLED": "true",
			"RACING_DISCORD_GUILD_ID": "11", "RACING_DISCORD_CHANNEL_IDS": "22", "RACING_DISCORD_ROLE_ID": "33", "RACING_DISCORD_NOTIFY_CHANNEL_ID": "44",
		}, enabled: true, admissions: true, notifications: true, roles: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReadRacingOperationsConfig([]string{"11"}, func(key string) string { return tc.env[key] })
			if (err != nil) != tc.wantErr || got.Enabled != tc.enabled || got.Admissions != tc.admissions || got.Notifications != tc.notifications || got.RoleSync != tc.roles {
				t.Fatalf("configuration %+v, err %v", got, err)
			}
		})
	}
}
