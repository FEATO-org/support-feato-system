package interfaces

import (
	"context"
	"errors"
	"testing"
	"time"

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
