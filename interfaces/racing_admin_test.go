package interfaces

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type adminTestStore struct {
	settings     usecase.RacingSettings
	saves, reads int
	preview      usecase.RacingActivation
	previewErr   error
}

func (s *adminTestStore) RacingSettings(context.Context) (usecase.RacingSettings, error) {
	s.reads++
	return s.settings, nil
}
func (s *adminTestStore) SaveRacingSettings(_ context.Context, v usecase.RacingSettings, _ usecase.RacingAdminActor) error {
	s.saves++
	s.settings = v
	return nil
}
func (s *adminTestStore) PreviewRacingActivation(context.Context) (usecase.RacingActivation, error) {
	return s.preview, s.previewErr
}

type adminTestQueue struct{ jobs []usecase.RacingAdminJob }

func (q *adminTestQueue) Enqueue(_ context.Context, job usecase.RacingAdminJob) error {
	q.jobs = append(q.jobs, job)
	return nil
}

func TestRacingAdminActivationPreparesMissingWeek(t *testing.T) {
	store := &adminTestStore{settings: usecase.RacingSettings{GuildID: "100"}, preview: usecase.RacingActivation{Week: "2026-12-07"}, previewErr: usecase.ErrFinanceMissing}
	q := new(adminTestQueue)
	confirmations := new(adminTestConfirm)
	client := new(racingFakeDiscord)
	a := NewRacingAdminDiscord(store, q, confirmations, nil, []string{"100"}, nil)
	cmd := racingCommand("300", "race-admin", "activate")
	cmd.Member.Permissions = discordgo.PermissionAdministrator
	if _, err := a.Handle(t.Context(), client, cmd); err != nil || len(q.jobs) != 1 || q.jobs[0].Subject != "2026-12-07" || len(client.buttons) != 0 {
		t.Fatalf("missing schedule: %v, %+v", err, q.jobs)
	}
	confirmations.job = &q.jobs[0]
	store.preview = usecase.RacingActivation{Week: "2026-12-14"}
	if _, err := a.Handle(t.Context(), client, cmd); err != nil || len(q.jobs) != 1 || !strings.Contains(client.text, "2026-12-07") {
		t.Fatalf("interaction replay changed target: %v %s", err, client.text)
	}
	// A later command must preview again, including a cutoff crossed during generation.
	store.preview = usecase.RacingActivation{Week: "2026-12-14", Slot: 1, Races: 14}
	store.previewErr = nil
	cmd.ID = "904"
	if _, err := a.Handle(t.Context(), client, cmd); err != nil || len(client.buttons) != 1 || len(q.jobs) != 1 {
		t.Fatalf("fresh preview: %v", err)
	}
	if !strings.Contains(client.text, "2026-12-14") {
		t.Fatalf("stale preview: %s", client.text)
	}
}
func (*adminTestStore) ConfirmRacingActivation(context.Context, usecase.RacingActivation, usecase.RacingAdminActor) error {
	return nil
}
func (*adminTestStore) SetRacingSuspended(context.Context, bool, usecase.RacingAdminActor) error {
	return nil
}

type adminTestConfirm struct {
	c    usecase.RacingAdminConfirmation
	used string
	job  *usecase.RacingAdminJob
}

func (c *adminTestConfirm) AdminJob(_ context.Context, interaction string) (usecase.RacingAdminJob, bool, error) {
	if c.job != nil && c.job.InteractionID == interaction {
		return *c.job, true, nil
	}
	return usecase.RacingAdminJob{}, false, nil
}

func (*adminTestConfirm) RecentAdminJobs(context.Context, string) ([]usecase.RacingAdminJob, error) {
	return nil, nil
}
func (c *adminTestConfirm) SaveAdminConfirmation(_ context.Context, v usecase.RacingAdminConfirmation) error {
	c.c = v
	return nil
}
func (c *adminTestConfirm) ClaimAdminConfirmation(_ context.Context, token, guild, channel, actor, interaction string) (string, error) {
	if token != c.c.Token || guild != c.c.GuildID || channel != c.c.ChannelID || actor != c.c.ActorID || (c.used != "" && c.used != interaction) {
		return "", errors.New("invalid")
	}
	c.used = interaction
	return c.c.Payload, nil
}
func TestRacingAdminAuthorizationAndConfirmation(t *testing.T) {
	store := new(adminTestStore)
	confirmations := new(adminTestConfirm)
	client := new(racingFakeDiscord)
	makeAdmin := func() *RacingAdminDiscord {
		return NewRacingAdminDiscord(store, nil, confirmations, nil, []string{"100"}, func(context.Context, usecase.RacingSettings) error { return nil })
	}
	a := makeAdmin()
	cmd := racingCommand("300", "race-admin", "setup", &discordgo.ApplicationCommandInteractionDataOption{Name: "channel", Value: "200"}, &discordgo.ApplicationCommandInteractionDataOption{Name: "role", Value: "400"}, &discordgo.ApplicationCommandInteractionDataOption{Name: "notifications", Value: true}, &discordgo.ApplicationCommandInteractionDataOption{Name: "role-sync", Value: true})
	if _, err := a.Handle(t.Context(), client, cmd); err != nil || !client.private || store.reads != 0 {
		t.Fatalf("unauthorized call: %v", err)
	}
	cmd.Member.Permissions = discordgo.PermissionAdministrator
	if _, err := a.Handle(t.Context(), client, cmd); err != nil || len(client.buttons) != 1 {
		t.Fatalf("setup preview: %v %s", err, client.text)
	}
	token := racingButton(t, client)
	other := racingClick("301", "904", token)
	other.Member.Permissions = discordgo.PermissionAdministrator
	a.Handle(t.Context(), client, other)
	if store.saves != 0 {
		t.Fatal("another administrator claimed confirmation")
	}
	click := racingClick("300", "905", token)
	a.Handle(t.Context(), client, click)
	if store.saves != 0 {
		t.Fatal("permission revoked but confirmation ran")
	}
	click.Member.Permissions = discordgo.PermissionAdministrator
	if _, err := makeAdmin().Handle(t.Context(), client, click); err != nil || store.saves != 1 {
		t.Fatalf("replica confirmation: %v", err)
	}
	click.ID = "906"
	a.Handle(t.Context(), client, click)
	if store.saves != 1 {
		t.Fatal("second interaction reused confirmation")
	}
}
