package interfaces

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type bonusReader struct {
	racingDiscordReader
	public bool
	reads  int
}

func (r *bonusReader) Weekly(_ context.Context, user string) (usecase.RacingWeekly, error) {
	day := time.Date(2027, 1, 4, 0, 0, 0, 0, usecase.RacingJST())
	w := usecase.RacingWeekly{Period: usecase.RacingPeriod{From: day, To: day.AddDate(0, 0, 7)}}
	if user == "" {
		if r.public {
			w.PublicFinance = &usecase.RacingTotals{Bets: 10}
		}
		w.PublicBonus = &usecase.WeeklyBonusPublic{Low: 2, High: 1, Total: 2500}
		return w, nil
	}
	if user != "301" {
		return w, usecase.ErrParticipation
	}
	w.OwnBonus = &usecase.WeeklyBonusAward{Week: "2027-01-04", Tier: 2, Profit: 5678, Amount: 1500}
	w.OwnFinance = &usecase.RacingTotals{Stake: 1000, Payout: 6678}
	return w, nil
}
func (r *bonusReader) WeeklyFor(ctx context.Context, week string) (usecase.RacingWeekly, error) {
	r.reads++
	if week != "2027-01-04" {
		return usecase.RacingWeekly{}, usecase.ErrFinanceState
	}
	return r.Weekly(ctx, "")
}
func (r *bonusReader) Ledger(_ context.Context, user string, _ int64) (usecase.RacingPage[usecase.RacingOwnLedger], error) {
	if user != "301" {
		return usecase.RacingPage[usecase.RacingOwnLedger]{}, usecase.ErrParticipation
	}
	return usecase.RacingPage[usecase.RacingOwnLedger]{Rows: []usecase.RacingOwnLedger{
		{Kind: usecase.WeeklyBonusKind, Reference: "weekly_bonus:2027-01-04:301", Delta: fgb.Delta{Available: 1500},
			Bonus: &usecase.WeeklyBonusAward{Week: "2027-01-04", Tier: 2, Profit: 5678, Amount: 1500}},
	}}, nil
}

func TestWeeklyBonusThroughDiscord(t *testing.T) {
	ctx := t.Context()
	reader := &bonusReader{public: true}
	bot := NewRacingDiscord(reader, &racingFakeFinance{}, "100")
	command := func(sub, scope string) string {
		t.Helper()
		var options []*discordgo.ApplicationCommandInteractionDataOption
		if scope != "" {
			options = append(options, &discordgo.ApplicationCommandInteractionDataOption{Name: "scope", Type: discordgo.ApplicationCommandOptionString, Value: scope})
		}
		client := &racingFakeDiscord{}
		if ok, err := bot.Handle(ctx, client, racingCommand("301", "fgb", sub, options...)); !ok || err != nil || !client.private {
			t.Fatal(ok, err, client.text)
		}
		return client.text
	}
	if s := command("report", "self"); !strings.Contains(s, "2027-01-04週") || !strings.Contains(s, "+5678") || !strings.Contains(s, "第2段階・1500 F$") || strings.Contains(s, "2500") {
		t.Fatal(s)
	}
	if s := command("history", ""); !strings.Contains(s, "2027-01-04週・第2段階") || !strings.Contains(s, "+1500") || strings.Contains(s, ":301") {
		t.Fatal(s)
	}
	if s := command("join", ""); !strings.Contains(s, "1,000 F$以上") || !strings.Contains(s, "5,000 F$以上") || !strings.Contains(s, "返済前") || !strings.Contains(s, "総購入枚数") {
		t.Fatal(s)
	}
	if s := command("report", "public"); !strings.Contains(s, "獲得 3人") || !strings.Contains(s, "総額 2500 F$") || strings.Contains(s, "5678") || strings.Contains(s, "301") {
		t.Fatal(s)
	}
	reader.public = false
	if s := command("report", "public"); strings.Contains(s, "週間報奨金") || !strings.Contains(s, "5人以上") {
		t.Fatal(s)
	}
	reader.public = true
	store := &deliveryPageStore{deliveryFakeStore: deliveryFakeStore{failCheckpoint: -1}}
	client := &deliveryFakeClient{}
	worker := RacingDeliveryWorker{Store: store, Reader: reader, Client: client, Channel: "123", Guild: "999", Messages: true}
	job := usecase.RacingDeliveryJob{Kind: "weekly", Subject: "2027-01-04", Destination: "123", Key: "weekly:2027-01-04:123"}
	if err := worker.deliver(ctx, job); err != nil {
		t.Fatal(err)
	}
	frozen := client.content
	if !strings.Contains(frozen, "獲得 3人") || !strings.Contains(frozen, "総額 2500 F$") || strings.Contains(frozen, "5678") {
		t.Fatal(frozen)
	}
	reader.public = false
	job.MessageID = "456"
	if err := worker.deliver(ctx, job); err != nil || frozen != client.content || reader.reads != 1 || client.sends != 1 || client.edits != 1 {
		t.Fatal("retry changed snapshot", err)
	}
}
