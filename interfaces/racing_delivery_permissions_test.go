package interfaces

import (
	"errors"
	"testing"

	"github.com/bwmarrin/discordgo"
)

func TestRacingMessageValidatorChecksOverwrites(t *testing.T) {
	role := &discordgo.Role{ID: "500", Permissions: discordgo.PermissionViewChannel | discordgo.PermissionSendMessages | discordgo.PermissionEmbedLinks}
	channel := &discordgo.Channel{ID: "200", GuildID: "100", Type: discordgo.ChannelTypeGuildText}
	fixture := &racingRoleFixture{guild: &discordgo.Guild{ID: "100", OwnerID: "700", Roles: []*discordgo.Role{{ID: "100"}, role}}, channels: []*discordgo.Channel{channel}, bot: &discordgo.Member{User: &discordgo.User{ID: "600"}, Roles: []string{"500"}}}
	validate := NewRacingMessageValidator(fixture, "600")
	if err := validate(t.Context(), "100", "200"); err != nil {
		t.Fatal(err)
	}
	channel.PermissionOverwrites = []*discordgo.PermissionOverwrite{{ID: "500", Type: discordgo.PermissionOverwriteTypeRole, Deny: discordgo.PermissionSendMessages}}
	if err := validate(t.Context(), "100", "200"); !errors.Is(err, ErrRacingRolePermission) {
		t.Fatalf("got %v", err)
	}
}
