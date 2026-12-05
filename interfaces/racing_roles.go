package interfaces

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

var (
	ErrRacingRoleUnsafe           = errors.New("racing role is missing, managed, privileged, or used by channel permissions")
	ErrRacingRolePermission       = errors.New("racing bot cannot manage the role for this member")
	ErrRacingDiscordMemberMissing = errors.New("racing member is no longer in the configured guild")
	ErrRacingDiscordRequest       = errors.New("racing Discord request failed")
	ErrRacingDiscordServer        = errors.New("racing Discord server unavailable")
	ErrRacingDiscordRateLimit     = errors.New("racing Discord rate limited")
)

type RacingRoleClient interface {
	Guild(context.Context, string) (*discordgo.Guild, error)
	Channels(context.Context, string) ([]*discordgo.Channel, error)
	Member(context.Context, string, string) (*discordgo.Member, error)
	SetMemberRole(context.Context, string, string, string, bool) error
}

type racingAccountReader interface {
	Account(context.Context, string) (usecase.FinanceAccount, error)
}

type RacingRoleSync struct {
	Accounts               racingAccountReader
	Client                 RacingRoleClient
	GuildID, RoleID, BotID string
	BeforeWrite            func(context.Context) error
	mu                     sync.Mutex
}

func racingRoleAbove(a, b *discordgo.Role) bool {
	if a.Position != b.Position {
		return a.Position > b.Position
	}
	left, e1 := strconv.ParseUint(a.ID, 10, 64)
	right, e2 := strconv.ParseUint(b.ID, 10, 64)
	return e1 == nil && e2 == nil && left < right
}

func (s *RacingRoleSync) Sync(ctx context.Context, guild, user string) error {
	if guild == "" || guild != s.GuildID || !validRacingDiscordID(s.RoleID) || !validRacingDiscordID(user) || user == s.BotID {
		return ErrRacingRoleUnsafe
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	a, err := s.Accounts.Account(ctx, user)
	if err != nil {
		return err
	}
	g, err := s.Client.Guild(ctx, guild)
	if err != nil {
		return err
	}
	if g == nil || g.ID != guild || s.RoleID == guild {
		return ErrRacingRoleUnsafe
	}
	roles := map[string]*discordgo.Role{}
	for _, r := range g.Roles {
		if r != nil {
			roles[r.ID] = r
		}
	}
	role := roles[s.RoleID]
	if role == nil || role.Managed || role.Permissions != 0 {
		return ErrRacingRoleUnsafe
	}
	member, err := s.Client.Member(ctx, guild, user)
	if err != nil {
		return err
	}
	if member == nil || member.User == nil || member.User.ID != user {
		return ErrRacingDiscordMemberMissing
	}
	want := a.Joined && a.Role.Desired
	if want {
		channels, err := s.Client.Channels(ctx, guild)
		if err != nil {
			return err
		}
		for _, channel := range channels {
			if channel == nil || channel.GuildID != "" && channel.GuildID != guild {
				return ErrRacingRoleUnsafe
			}
			for _, overwrite := range channel.PermissionOverwrites {
				if overwrite != nil && overwrite.Type == discordgo.PermissionOverwriteTypeRole && overwrite.ID == s.RoleID &&
					(overwrite.Allow != 0 || overwrite.Deny != 0) {
					return ErrRacingRoleUnsafe
				}
			}
		}
	}
	if slices.Contains(member.Roles, s.RoleID) == want {
		return nil
	}
	if user == g.OwnerID {
		return ErrRacingRolePermission
	}
	bot, err := s.Client.Member(ctx, guild, s.BotID)
	if err != nil {
		return err
	}
	if bot == nil || bot.User == nil || bot.User.ID != s.BotID {
		return ErrRacingRolePermission
	}
	if s.BotID != g.OwnerID {
		permissions := int64(0)
		var top *discordgo.Role
		for _, id := range append([]string{guild}, bot.Roles...) {
			if r := roles[id]; r != nil {
				permissions |= r.Permissions
				if top == nil || racingRoleAbove(r, top) {
					top = r
				}
			}
		}
		if permissions&(discordgo.PermissionManageRoles|discordgo.PermissionAdministrator) == 0 || top == nil || !racingRoleAbove(top, role) {
			return ErrRacingRolePermission
		}
		for _, id := range member.Roles {
			if r := roles[id]; r != nil && !racingRoleAbove(top, r) {
				return ErrRacingRolePermission
			}
		}
	}
	if s.BeforeWrite != nil {
		if err := s.BeforeWrite(ctx); err != nil {
			return err
		}
	}
	return s.Client.SetMemberRole(ctx, guild, user, s.RoleID, want)
}

func racingRESTCode(err error) int {
	var detail *discordgo.RESTError
	if errors.As(err, &detail) && detail.Message != nil {
		return detail.Message.Code
	}
	return 0
}

func memberAPIError(err error) error {
	if err == nil {
		return nil
	}
	if racingRESTCode(err) == discordgo.ErrCodeUnknownMember {
		return ErrRacingDiscordMemberMissing
	}
	if racingRESTCode(err) == discordgo.ErrCodeUnknownRole {
		return ErrRacingRoleUnsafe
	}
	if racingRESTCode(err) == discordgo.ErrCodeMissingPermissions {
		return ErrRacingRolePermission
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var limited *discordgo.RateLimitError
	if errors.As(err, &limited) {
		return errors.Join(ErrRacingDiscordRequest, ErrRacingDiscordRateLimit)
	}
	var rest *discordgo.RESTError
	if errors.As(err, &rest) && rest.Response != nil {
		if rest.Response.StatusCode == 429 {
			return errors.Join(ErrRacingDiscordRequest, ErrRacingDiscordRateLimit)
		}
		if rest.Response.StatusCode >= 500 {
			return errors.Join(ErrRacingDiscordRequest, ErrRacingDiscordServer)
		}
	}
	return ErrRacingDiscordRequest
}

func (s RacingDiscordSession) Guild(ctx context.Context, id string) (*discordgo.Guild, error) {
	g, err := s.Session.Guild(id, discordgo.WithContext(ctx), discordgo.WithRetryOnRatelimit(false), discordgo.WithRestRetries(0))
	return g, memberAPIError(err)
}
func (s RacingDiscordSession) Channels(ctx context.Context, id string) ([]*discordgo.Channel, error) {
	c, err := s.Session.GuildChannels(id, discordgo.WithContext(ctx), discordgo.WithRetryOnRatelimit(false), discordgo.WithRestRetries(0))
	return c, memberAPIError(err)
}
func (s RacingDiscordSession) Member(ctx context.Context, guild, user string) (*discordgo.Member, error) {
	m, err := s.Session.GuildMember(guild, user, discordgo.WithContext(ctx), discordgo.WithRetryOnRatelimit(false), discordgo.WithRestRetries(0))
	return m, memberAPIError(err)
}
func (s RacingDiscordSession) SetMemberRole(ctx context.Context, guild, user, role string, want bool) error {
	if want {
		return memberAPIError(s.Session.GuildMemberRoleAdd(guild, user, role, discordgo.WithContext(ctx), discordgo.WithRetryOnRatelimit(false), discordgo.WithRestRetries(0)))
	}
	return memberAPIError(s.Session.GuildMemberRoleRemove(guild, user, role, discordgo.WithContext(ctx), discordgo.WithRetryOnRatelimit(false), discordgo.WithRestRetries(0)))
}
