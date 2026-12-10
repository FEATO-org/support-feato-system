package interfaces

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type deliveryFakeStore struct {
	job            usecase.RacingDeliveryJob
	checkpoints    []usecase.RacingDeliveryJob
	failCheckpoint int
}

func (*deliveryFakeStore) Reconcile(context.Context, string, string, string, bool, bool) error {
	return nil
}
func (*deliveryFakeStore) Claim(context.Context, time.Duration, string, string, string) (usecase.RacingDeliveryJob, bool, error) {
	return usecase.RacingDeliveryJob{}, false, nil
}
func (s *deliveryFakeStore) Checkpoint(_ context.Context, j usecase.RacingDeliveryJob) error {
	if len(s.checkpoints) == s.failCheckpoint {
		s.failCheckpoint = -1
		return errors.New("db unavailable")
	}
	s.checkpoints = append(s.checkpoints, j)
	s.job = j
	return nil
}
func (*deliveryFakeStore) Finish(context.Context, usecase.RacingDeliveryJob, string, time.Duration) error {
	return nil
}

type deliveryFakeReader struct {
	card       usecase.PublicRacingCard
	reportWeek string
}

func (r *deliveryFakeReader) Card(context.Context, string) (usecase.PublicRacingCard, error) {
	return r.card, nil
}
func (r *deliveryFakeReader) WeeklyFor(_ context.Context, week string) (usecase.RacingWeekly, error) {
	r.reportWeek = week
	from, _ := time.ParseInLocation("2006-01-02", week, usecase.RacingJST())
	return usecase.RacingWeekly{Period: usecase.RacingPeriod{From: from, To: from.AddDate(0, 0, 7)}}, nil
}
func (*deliveryFakeReader) Account(context.Context, string) (usecase.FinanceAccount, error) {
	return usecase.FinanceAccount{}, nil
}

type deliveryFakeClient struct {
	sends, edits int
	err          error
	content      string
}

func (*deliveryFakeClient) Channels(context.Context, string) ([]*discordgo.Channel, error) {
	return []*discordgo.Channel{{ID: "123", GuildID: "999"}}, nil
}

func (c *deliveryFakeClient) SendRacingMessage(_ context.Context, _ string, content string) (string, error) {
	c.sends++
	c.content = content
	return "123", c.err
}
func (c *deliveryFakeClient) EditRacingMessage(_ context.Context, _, _, content string) error {
	c.edits++
	c.content = content
	return c.err
}

func TestRacingDeliveryUnknownSendDoesNotResend(t *testing.T) {
	store := &deliveryFakeStore{failCheckpoint: 1}
	reader := &deliveryFakeReader{}
	client := &deliveryFakeClient{}
	w := RacingDeliveryWorker{Store: store, Reader: reader, Client: client, Channel: "123", Guild: "999", Messages: true}
	job := usecase.RacingDeliveryJob{Kind: "weekly", Subject: "2026-12-07", Destination: "123"}
	if err := w.deliver(context.Background(), job); err == nil {
		t.Fatal("expected checkpoint failure")
	}
	if !store.job.SendUncertain || client.sends != 1 {
		t.Fatalf("intent not saved or wrong sends: %+v %d", store.job, client.sends)
	}
	if err := w.deliver(context.Background(), store.job); !errors.Is(err, ErrRacingNarrationUncertain) {
		t.Fatalf("got %v", err)
	}
	if client.sends != 1 {
		t.Fatal("unknown send was repeated")
	}
	if reader.reportWeek != "2026-12-07" {
		t.Fatal("delivery changed report week")
	}
}

func TestRacingDeliveryKnownMessageUsesEdit(t *testing.T) {
	store := &deliveryFakeStore{failCheckpoint: -1}
	client := &deliveryFakeClient{}
	reader := &deliveryFakeReader{}
	w := RacingDeliveryWorker{Store: store, Reader: reader, Client: client, Channel: "123", Guild: "999", Messages: true}
	err := w.deliver(context.Background(), usecase.RacingDeliveryJob{Kind: "weekly", Subject: "2026-12-07", Destination: "123", MessageID: "345"})
	if err != nil || client.sends != 0 || client.edits != 1 {
		t.Fatalf("err %v, sends %d edits %d", err, client.sends, client.edits)
	}
}

type deliveryWrongChannel struct{ deliveryFakeClient }

func (*deliveryWrongChannel) Channels(context.Context, string) ([]*discordgo.Channel, error) {
	return []*discordgo.Channel{{ID: "123", GuildID: "888"}}, nil
}

func TestRacingDeliveryRejectsChannelOutsideGuild(t *testing.T) {
	store := &deliveryFakeStore{failCheckpoint: -1}
	client := &deliveryWrongChannel{}
	reader := &deliveryFakeReader{}
	w := RacingDeliveryWorker{Store: store, Reader: reader, Client: client, Channel: "123", Guild: "999", Messages: true}
	err := w.deliver(context.Background(), usecase.RacingDeliveryJob{Kind: "weekly", Subject: "2026-12-07", Destination: "123"})
	if !errors.Is(err, ErrRacingRoleUnsafe) || client.sends != 0 {
		t.Fatalf("err %v, sends %d", err, client.sends)
	}
}

type deliveryReminderStore struct {
	deliveryFakeStore
	allowed bool
	checks  int
}

func (s *deliveryReminderStore) ReminderEligible(context.Context, usecase.RacingDeliveryJob) (bool, error) {
	s.checks++
	return s.allowed, nil
}

func TestRacingReminderRequiresCurrentEligibility(t *testing.T) {
	store := &deliveryReminderStore{deliveryFakeStore: deliveryFakeStore{failCheckpoint: -1}}
	client := &deliveryFakeClient{}
	worker := RacingDeliveryWorker{Store: store, Reader: &deliveryFakeReader{}, Client: client, Channel: "123", Guild: "999", Messages: true}
	if err := worker.deliver(context.Background(), usecase.RacingDeliveryJob{Kind: "reminder", Subject: "2026-12-07/01", Destination: "123"}); !errors.Is(err, usecase.ErrDeliveryOutOfScope) {
		t.Fatal(err)
	}
	if store.checks != 1 || client.sends != 0 {
		t.Fatalf("checks %d, sends %d", store.checks, client.sends)
	}
}

type deliveryPageStore struct {
	deliveryFakeStore
	pages map[string]string
}

func (s *deliveryPageStore) WeeklyPage(_ context.Context, key string) (string, bool, error) {
	p, ok := s.pages[key]
	return p, ok, nil
}
func (s *deliveryPageStore) PrepareWeeklyPages(_ context.Context, j usecase.RacingDeliveryJob, pages []string) (string, error) {
	if s.pages == nil {
		s.pages = map[string]string{}
	}
	s.pages[j.Key] = pages[0]
	for i := 1; i < len(pages); i++ {
		s.pages[fmt.Sprintf("%s:page:%d", j.Key, i+1)] = pages[i]
	}
	return pages[0], nil
}

type deliveryNamedReader struct{ deliveryFakeReader }

func (*deliveryNamedReader) WeeklyFor(context.Context, string) (usecase.RacingWeekly, error) {
	now := time.Date(2026, 12, 7, 0, 0, 0, 0, usecase.RacingJST())
	transitions := make([]usecase.RacingWeeklyRoleTransition, 120)
	for i := range transitions {
		transitions[i] = usecase.RacingWeeklyRoleTransition{Kind: "continued", User: "234", After: true, AfterWeeks: 2}
	}
	return usecase.RacingWeekly{Period: usecase.RacingPeriod{From: now, To: now.AddDate(0, 0, 7)}, RoleHistoryAvailable: true, RoleTransitions: transitions}, nil
}

type deliveryNamedClient struct {
	deliveryFakeClient
	lookups int
}

func (c *deliveryNamedClient) Member(_ context.Context, _, id string) (*discordgo.Member, error) {
	c.lookups++
	return &discordgo.Member{Nick: "@everyone *name*", User: &discordgo.User{ID: id}}, nil
}
func TestRacingWeeklyPagesFreezeConsentNames(t *testing.T) {
	store := &deliveryPageStore{deliveryFakeStore: deliveryFakeStore{failCheckpoint: -1}}
	client := &deliveryNamedClient{}
	worker := RacingDeliveryWorker{Store: store, Reader: &deliveryNamedReader{}, Client: client, Channel: "123", Guild: "999", Messages: true}
	job := usecase.RacingDeliveryJob{Key: "weekly:2026-12-07:123", Kind: "weekly", Subject: "2026-12-07", Destination: "123"}
	if err := worker.deliver(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if len(store.pages) < 2 || strings.Contains(client.content, "@everyone") || !strings.Contains(client.content, "@\u200beveryone") {
		t.Fatalf("pages=%d content=%q", len(store.pages), client.content)
	}
	for _, page := range store.pages {
		if len(utf16.Encode([]rune(page))) > 1990 {
			t.Fatal("page exceeds limit")
		}
	}
	lookups := client.lookups
	job.MessageID = "345"
	if err := worker.deliver(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if client.lookups != lookups {
		t.Fatal("retry re-resolved frozen names")
	}
}

type deliveryCloseStore struct {
	deliveryFakeStore
	checks, deadlineAt int
}

func (s *deliveryCloseStore) RaceNoticeEligibility(context.Context, usecase.RacingDeliveryJob, string) error {
	s.checks++
	if s.checks == s.deadlineAt {
		return usecase.ErrDeliveryDeadline
	}
	return nil
}

type deliveryCloseClient struct {
	deliveryFakeClient
	components []discordgo.MessageComponent
}

func (c *deliveryCloseClient) SendRacingNotice(ctx context.Context, channel, body string, components []discordgo.MessageComponent) (string, error) {
	c.components = components
	return c.SendRacingMessage(ctx, channel, body)
}

func (c *deliveryCloseClient) EditRacingNotice(ctx context.Context, channel, message, body string, components []discordgo.MessageComponent) error {
	c.components = components
	return c.EditRacingMessage(ctx, channel, message, body)
}

func TestRacingCloseSendEditAndExpiry(t *testing.T) {
	scheduled := time.Date(2026, 12, 15, 21, 0, 0, 0, usecase.RacingJST())
	reader := &deliveryFakeReader{card: usecase.PublicRacingCard{PublicFinanceRace: usecase.PublicFinanceRace{
		Name: "試験特別", State: usecase.BettingClosed, Scheduled: scheduled, Cutoff: scheduled.Add(-5 * time.Minute),
	}}}
	for _, tc := range []struct {
		name, existing string
		deadlineAt     int
		sends, edits   int
	}{
		{name: "send", sends: 1},
		{name: "confirmed edit", existing: "345", edits: 1},
		{name: "expires after intent", deadlineAt: 2},
		{name: "expires before retry edit", existing: "345", deadlineAt: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &deliveryCloseStore{deliveryFakeStore: deliveryFakeStore{failCheckpoint: -1}, deadlineAt: tc.deadlineAt}
			client := &deliveryCloseClient{}
			worker := RacingDeliveryWorker{Store: store, Reader: reader, Client: client, Channel: "123", Guild: "999", Messages: true}
			job := usecase.RacingDeliveryJob{Kind: "close", Subject: "2026-12-14/04", Destination: "123", MessageID: tc.existing}
			err := worker.deliver(t.Context(), job)
			if tc.deadlineAt > 0 && !errors.Is(err, usecase.ErrDeliveryDeadline) || tc.deadlineAt == 0 && err != nil {
				t.Fatalf("unexpected delivery: %v", err)
			}
			if client.sends != tc.sends || client.edits != tc.edits {
				t.Fatalf("sends/edits = %d/%d", client.sends, client.edits)
			}
			if tc.deadlineAt != 0 {
				if store.job.SendUncertain {
					t.Fatal("expiry should clear intent before making Discord requests")
				}
				return
			}
			if client.components == nil || len(client.components) != 0 || !store.job.NoticePublished {
				t.Fatalf("close components or checkpoint: %#v / %+v", client.components, store.job)
			}
			for _, text := range []string{"試験特別", job.Subject, "20:55", "21:00", "購入・変更・取消の受付は終了"} {
				if !strings.Contains(client.content, text) {
					t.Fatalf("close message missing %q: %s", text, client.content)
				}
			}
		})
	}
}
