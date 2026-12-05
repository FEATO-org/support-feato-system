package interfaces

import (
	"errors"
	"testing"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

func TestRacingAdminValidator(t *testing.T) {
	role := &discordgo.Role{ID: "400", Position: 1}
	manager := &discordgo.Role{ID: "500", Position: 2, Permissions: discordgo.PermissionManageRoles | discordgo.PermissionViewChannel | discordgo.PermissionSendMessages | discordgo.PermissionEmbedLinks}
	channel := &discordgo.Channel{ID: "200", GuildID: "100", Type: discordgo.ChannelTypeGuildText}
	fixture := &racingRoleFixture{guild: &discordgo.Guild{ID: "100", OwnerID: "700", Roles: []*discordgo.Role{{ID: "100"}, role, manager}}, channels: []*discordgo.Channel{channel}, bot: &discordgo.Member{User: &discordgo.User{ID: "600"}, Roles: []string{"500"}}}
	settings := usecase.RacingSettings{GuildID: "100", ChannelID: "200", RoleID: "400", Notifications: true, RoleSync: true}
	validate := NewRacingAdminValidator(fixture, "600")
	check := func(want error) {
		t.Helper()
		if err := validate(t.Context(), settings); !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
	}
	check(nil)
	channel.PermissionOverwrites = []*discordgo.PermissionOverwrite{{ID: "500", Type: discordgo.PermissionOverwriteTypeRole, Deny: discordgo.PermissionSendMessages}}
	check(ErrRacingRolePermission)
	channel.PermissionOverwrites = []*discordgo.PermissionOverwrite{{ID: "400", Type: discordgo.PermissionOverwriteTypeRole, Allow: discordgo.PermissionViewChannel}}
	check(ErrRacingRoleUnsafe)
	channel.PermissionOverwrites = nil
	manager.Position = 1
	check(ErrRacingRolePermission)
	manager.Position = 2
	role.Managed = true
	check(ErrRacingRoleUnsafe)
	role.Managed = false
	channel.GuildID = "101"
	check(ErrRacingRoleUnsafe)
}
