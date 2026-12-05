package interfaces

import (
	"context"
	"slices"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

// NewRacingAdminValidator validates the target channel and dedicated role
// against current Discord state both at preview and immediately before saving.
func NewRacingAdminValidator(client RacingRoleClient, botID string) RacingAdminValidateSettings {
	return func(ctx context.Context, s usecase.RacingSettings) error {
		if !validRacingDiscordID(s.GuildID) || !validRacingDiscordID(s.ChannelID) || !validRacingDiscordID(s.RoleID) || s.RoleID == s.GuildID || !validRacingDiscordID(botID) {
			return ErrRacingRoleUnsafe
		}
		guild, err := client.Guild(ctx, s.GuildID)
		if err != nil {
			return err
		}
		if guild == nil || guild.ID != s.GuildID {
			return ErrRacingRoleUnsafe
		}
		channels, err := client.Channels(ctx, s.GuildID)
		if err != nil {
			return err
		}
		var target *discordgo.Channel
		for _, ch := range channels {
			if ch == nil || (ch.GuildID != "" && ch.GuildID != s.GuildID) {
				return ErrRacingRoleUnsafe
			}
			if ch.ID == s.ChannelID {
				target = ch
			}
			for _, ow := range ch.PermissionOverwrites {
				if ow != nil && ow.Type == discordgo.PermissionOverwriteTypeRole && ow.ID == s.RoleID && (ow.Allow != 0 || ow.Deny != 0) {
					return ErrRacingRoleUnsafe
				}
			}
		}
		if target == nil || target.Type != discordgo.ChannelTypeGuildText {
			return ErrRacingRoleUnsafe
		}
		roles := map[string]*discordgo.Role{}
		for _, r := range guild.Roles {
			if r != nil {
				roles[r.ID] = r
			}
		}
		role := roles[s.RoleID]
		if role == nil || role.Managed || role.Permissions != 0 {
			return ErrRacingRoleUnsafe
		}
		bot, err := client.Member(ctx, s.GuildID, botID)
		if err != nil {
			return err
		}
		if bot == nil || bot.User == nil || bot.User.ID != botID {
			return ErrRacingRolePermission
		}
		if guild.OwnerID == botID {
			return nil
		}
		permissions := int64(0)
		var top *discordgo.Role
		for _, id := range append([]string{s.GuildID}, bot.Roles...) {
			if r := roles[id]; r != nil {
				permissions |= r.Permissions
				if top == nil || racingRoleAbove(r, top) {
					top = r
				}
			}
		}
		if permissions&discordgo.PermissionAdministrator != 0 {
			if top == nil || !racingRoleAbove(top, role) {
				return ErrRacingRolePermission
			}
			return nil
		}
		if permissions&discordgo.PermissionManageRoles == 0 || top == nil || !racingRoleAbove(top, role) {
			return ErrRacingRolePermission
		}
		// Discord applies everyone, aggregate role, and then member overwrites.
		var roleAllow, roleDeny int64
		for _, ow := range target.PermissionOverwrites {
			if ow == nil {
				continue
			}
			if ow.Type == discordgo.PermissionOverwriteTypeRole && ow.ID == s.GuildID {
				permissions &^= ow.Deny
				permissions |= ow.Allow
			}
		}
		for _, ow := range target.PermissionOverwrites {
			if ow != nil && ow.Type == discordgo.PermissionOverwriteTypeRole && slices.Contains(bot.Roles, ow.ID) {
				roleAllow |= ow.Allow
				roleDeny |= ow.Deny
			}
		}
		permissions &^= roleDeny
		permissions |= roleAllow
		for _, ow := range target.PermissionOverwrites {
			if ow != nil && ow.Type == discordgo.PermissionOverwriteTypeMember && ow.ID == botID {
				permissions &^= ow.Deny
				permissions |= ow.Allow
			}
		}
		needed := int64(discordgo.PermissionViewChannel | discordgo.PermissionSendMessages | discordgo.PermissionEmbedLinks)
		if permissions&needed != needed {
			return ErrRacingRolePermission
		}
		return nil
	}
}
