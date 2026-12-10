package interfaces

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type dmTestStore struct {
	job         usecase.RacingDMJob
	eligible    bool
	checkpoints []usecase.RacingDMJob
	failAt      int
}

func (s *dmTestStore) ReconcileDM(context.Context, string) error { return nil }
func (s *dmTestStore) ClaimDM(context.Context, time.Duration) (usecase.RacingDMJob, bool, error) {
	return s.job, false, nil
}
func (s *dmTestStore) DMEligible(context.Context, usecase.RacingDMJob, string) (bool, error) {
	return s.eligible, nil
}
func (s *dmTestStore) CheckpointDM(_ context.Context, j usecase.RacingDMJob) error {
	if s.failAt == len(s.checkpoints)+1 {
		return usecase.ErrDeliveryLease
	}
	s.checkpoints = append(s.checkpoints, j)
	return nil
}

func TestRacingDMRetryAfterDiscordOrCheckpointFailure(t *testing.T) {
	job := usecase.RacingDMJob{RaceID: "2026-12-07/01", User: "22", Channel: "33", Token: "t"}
	reader := dmTestReader{settlement: usecase.RacingSettlement{
		Race:   usecase.PublicFinanceRace{ID: job.RaceID},
		Owners: []usecase.RacingSettlementOwner{{User: job.User}},
	}}
	for _, tc := range []struct {
		name       string
		reply      error
		checkpoint int
		uncertain  bool
	}{
		{name: "429", reply: &racingRateLimit{delay: time.Second}},
		{name: "5xx", reply: narrationAPIError(&discordgo.RESTError{Response: &http.Response{StatusCode: 502}}, true), uncertain: true},
		{name: "checkpoint after response", checkpoint: 2, uncertain: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &dmTestStore{eligible: true, failAt: tc.checkpoint}
			client := &dmTestClient{recipient: job.User, err: tc.reply}
			worker := RacingDMWorker{Store: store, Reader: reader, Client: client, Guild: "11", BotID: "55"}
			if err := worker.deliver(t.Context(), job); err == nil || client.sends != 1 {
				t.Fatalf("missing failure: %v / %d attempts", err, client.sends)
			}
			checkpoint := store.checkpoints[len(store.checkpoints)-1]
			if checkpoint.Uncertain != tc.uncertain {
				t.Fatalf("uncertain=%v, want %v", checkpoint.Uncertain, tc.uncertain)
			}
			client.err, store.failAt = nil, 0
			err := worker.deliver(t.Context(), checkpoint)
			if tc.uncertain {
				if !errors.Is(err, ErrRacingNarrationUncertain) || client.sends != 1 {
					t.Fatalf("unknown send was repeated: %v / %d attempts", err, client.sends)
				}
			} else if err != nil || client.sends != 2 {
				t.Fatalf("confirmed refusal did not retry safely: %v / %d attempts", err, client.sends)
			}
		})
	}
}
func (s *dmTestStore) FinishDM(context.Context, usecase.RacingDMJob, string, time.Duration) error {
	return nil
}

type dmTestReader struct{ settlement usecase.RacingSettlement }

func (r dmTestReader) SettlementForRace(context.Context, string) (usecase.RacingSettlement, error) {
	return r.settlement, nil
}

type dmTestClient struct {
	recipient string
	sends     int
	err       error
	content   string
}

func (c *dmTestClient) OpenRacingDM(context.Context, string) (*discordgo.Channel, error) {
	return &discordgo.Channel{ID: "33", Type: discordgo.ChannelTypeDM, Recipients: []*discordgo.User{{ID: c.recipient}}}, nil
}
func (c *dmTestClient) RacingDMChannel(ctx context.Context, _ string) (*discordgo.Channel, error) {
	return c.OpenRacingDM(ctx, "")
}
func (c *dmTestClient) RacingDMMessage(context.Context, string, string) (*discordgo.Message, error) {
	return &discordgo.Message{ID: "44", ChannelID: "33", Author: &discordgo.User{ID: "55"}, Content: c.content}, nil
}
func (c *dmTestClient) SendRacingDM(_ context.Context, _ string, content string) (string, error) {
	c.sends++
	c.content = content
	return "44", c.err
}

func TestRacingDMDeliveryOwnershipAndIntent(t *testing.T) {
	job := usecase.RacingDMJob{RaceID: "2026-12-07/01", User: "22", Token: "t"}
	s := &dmTestStore{eligible: true}
	c := &dmTestClient{recipient: "22"}
	reader := dmTestReader{settlement: usecase.RacingSettlement{Race: usecase.PublicFinanceRace{ID: job.RaceID, Entries: []usecase.PublicFinanceEntry{{HorseID: 1, Number: 1, Name: "馬"}}, Result: &racing.PublicEngineResult{}}, Owners: []usecase.RacingSettlementOwner{{User: "22", Stake: 100, Payout: 200, Net: 100, Tickets: []usecase.FinanceTicket{{HorseID: 1, OddsTenths: 20, Stake: 100, Payout: 200, Status: usecase.TicketWon}}}}}}
	w := RacingDMWorker{Store: s, Reader: reader, Client: c, Guild: "11", BotID: "55"}
	if err := w.deliver(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if c.sends != 1 || len(s.checkpoints) != 3 || !s.checkpoints[1].Uncertain || s.checkpoints[2].MessageID != "44" || s.checkpoints[2].Uncertain {
		t.Fatalf("send/checkpoints: %d %+v", c.sends, s.checkpoints)
	}
	job = s.checkpoints[2]
	if err := w.deliver(context.Background(), job); err != nil || c.sends != 1 {
		t.Fatalf("resume sent again: %v %d", err, c.sends)
	}
	job.MessageID, job.Uncertain = "", true
	if err := w.deliver(context.Background(), job); !errors.Is(err, ErrRacingNarrationUncertain) || c.sends != 1 {
		t.Fatalf("uncertain send: %v", err)
	}
	job.Channel, job.Uncertain = "", false
	c.recipient = "99"
	if err := w.deliver(context.Background(), job); !errors.Is(err, ErrRacingDeliveryPermission) || c.sends != 1 {
		t.Fatalf("wrong recipient: %v", err)
	}
	s.eligible = false
	if err := w.deliver(context.Background(), job); err != nil || c.sends != 1 {
		t.Fatalf("revoked: %v", err)
	}
}
