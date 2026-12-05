package interfaces

import (
	"context"
	"slices"

	"github.com/bwmarrin/discordgo"
)

// NewRacingMessageValidator verifies the bot's current effective channel
// permissions, including Discord's role and member overwrite precedence.
func NewRacingMessageValidator(client RacingRoleClient, botID string) func(context.Context, string, string) error {
	return func(ctx context.Context, guildID, channelID string) error {
		if !validRacingDiscordID(botID) || !validRacingDiscordID(guildID) || !validRacingDiscordID(channelID) {
			return ErrRacingRoleUnsafe
		}
		guild, err := client.Guild(ctx, guildID)
		if err != nil {
			return err
		}
		if guild == nil || guild.ID != guildID {
			return ErrRacingRoleUnsafe
		}
		channels, err := client.Channels(ctx, guildID)
		if err != nil {
			return err
		}
		var target *discordgo.Channel
		for _, ch := range channels {
			if ch != nil && ch.ID == channelID && ch.GuildID == guildID {
				target = ch
				break
			}
		}
		if target == nil || target.Type != discordgo.ChannelTypeGuildText {
			return ErrRacingRoleUnsafe
		}
		bot, err := client.Member(ctx, guildID, botID)
		if err != nil {
			return err
		}
		if bot == nil || bot.User == nil || bot.User.ID != botID {
			return ErrRacingRolePermission
		}
		if guild.OwnerID == botID {
			return nil
		}
		var permissions int64
		for _, role := range guild.Roles {
			if role != nil && (role.ID == guildID || slices.Contains(bot.Roles, role.ID)) {
				permissions |= role.Permissions
			}
		}
		if permissions&discordgo.PermissionAdministrator != 0 {
			return nil
		}
		for _, ow := range target.PermissionOverwrites {
			if ow != nil && ow.Type == discordgo.PermissionOverwriteTypeRole && ow.ID == guildID {
				permissions &^= ow.Deny
				permissions |= ow.Allow
			}
		}
		var allow, deny int64
		for _, ow := range target.PermissionOverwrites {
			if ow != nil && ow.Type == discordgo.PermissionOverwriteTypeRole && slices.Contains(bot.Roles, ow.ID) {
				allow |= ow.Allow
				deny |= ow.Deny
			}
		}
		permissions &^= deny
		permissions |= allow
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
