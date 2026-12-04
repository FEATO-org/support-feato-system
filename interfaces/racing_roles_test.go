package interfaces

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type racingRoleAccount struct{ desired, joined bool }

func (a *racingRoleAccount) Account(context.Context, string) (usecase.FinanceAccount, error) {
	return usecase.FinanceAccount{Joined: a.joined, Role: fgb.Role{Desired: a.desired}}, nil
}

type racingRoleFixture struct {
	guild       *discordgo.Guild
	channels    []*discordgo.Channel
	member, bot *discordgo.Member
	calls       int
	fail        error
}

func (f *racingRoleFixture) Guild(context.Context, string) (*discordgo.Guild, error) {
	return f.guild, nil
}
func (f *racingRoleFixture) Channels(context.Context, string) ([]*discordgo.Channel, error) {
	return f.channels, nil
}
func (f *racingRoleFixture) Member(_ context.Context, _, user string) (*discordgo.Member, error) {
	if user == f.bot.User.ID {
		return f.bot, nil
	}
	if f.member == nil {
		return nil, ErrRacingDiscordMemberMissing
	}
	return f.member, nil
}
func (f *racingRoleFixture) SetMemberRole(_ context.Context, _, _, role string, want bool) error {
	f.calls++
	if f.fail != nil {
		return f.fail
	}
	if want {
		f.member.Roles = append(f.member.Roles, role)
	} else {
		f.member.Roles = slices.DeleteFunc(f.member.Roles, func(s string) bool { return s == role })
	}
	return nil
}

func TestRacingRoleSync(t *testing.T) {
	ctx := t.Context()
	debtRole := &discordgo.Role{ID: "400", Position: 1}
	manager := &discordgo.Role{ID: "500", Position: 2, Permissions: discordgo.PermissionManageRoles}
	roles := []*discordgo.Role{{ID: "100"}, debtRole, manager}
	f := &racingRoleFixture{guild: &discordgo.Guild{ID: "100", Roles: roles, OwnerID: "700"},
		member: &discordgo.Member{User: &discordgo.User{ID: "300"}},
		bot:    &discordgo.Member{User: &discordgo.User{ID: "600"}, Roles: []string{"500"}}}
	a := &racingRoleAccount{desired: true, joined: true}
	s := RacingRoleSync{GuildID: "100", RoleID: "400", BotID: "600", Client: f, Accounts: a}
	expect := func(guild string, want error) {
		t.Helper()
		if err := s.Sync(ctx, guild, "300"); !errors.Is(err, want) {
			t.Fatalf("sync: %v; want %v", err, want)
		}
	}
	expect("101", ErrRacingRoleUnsafe)
	debtRole.Permissions = discordgo.PermissionViewChannel
	expect("100", ErrRacingRoleUnsafe)
	debtRole.Permissions = 0
	f.channels = []*discordgo.Channel{{GuildID: "100", PermissionOverwrites: []*discordgo.PermissionOverwrite{
		{ID: "400", Type: discordgo.PermissionOverwriteTypeRole, Allow: discordgo.PermissionViewChannel},
	}}}
	expect("100", ErrRacingRoleUnsafe)
	f.channels = nil
	manager.Position = 1
	expect("100", ErrRacingRolePermission)
	manager.Position = 2
	f.fail = ErrRacingDiscordRequest
	expect("100", ErrRacingDiscordRequest)
	f.fail = nil
	expect("100", nil)
	expect("100", nil)
	if f.calls != 2 || !slices.Contains(f.member.Roles, "400") {
		t.Fatal("addition not idempotent")
	}
	a.joined = false
	expect("100", nil)
	expect("100", nil)
	if f.calls != 3 || slices.Contains(f.member.Roles, "400") {
		t.Fatal("removal not idempotent")
	}
	f.member = nil
	expect("100", ErrRacingDiscordMemberMissing)
}
