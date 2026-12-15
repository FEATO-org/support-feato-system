package interfaces

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type pnlAdminStore struct {
	adminTestStore
	enabled bool
}

func (s *pnlAdminStore) SetRacingPNLEnabled(_ context.Context, enabled bool, _ usecase.RacingAdminActor) error {
	s.enabled = enabled
	return nil
}

func TestRacingPNLConfirmationRequiresCountNotice(t *testing.T) {
	ctx := t.Context()
	store, prompts, client := new(pnlAdminStore), new(adminTestConfirm), new(racingFakeDiscord)
	store.settings.GuildID = "100"
	admin := NewRacingAdminDiscord(store, nil, prompts, nil, []string{"100"}, nil)
	handle := func(i *discordgo.InteractionCreate) {
		t.Helper()
		i.Member.Permissions = discordgo.PermissionAdministrator
		if ok, err := admin.Handle(ctx, client, i); !ok || err != nil || !client.private {
			t.Fatalf("管理コマンド: %v %v", ok, err)
		}
	}
	cmd := racingCommand("300", "race-admin", "pnl", &discordgo.ApplicationCommandInteractionDataOption{Name: "enabled", Value: true})
	handle(cmd)
	if store.enabled || !strings.Contains(client.text, "各購入者の確定購入枚数") || !strings.Contains(client.text, "事前告知") {
		t.Fatal(client.text)
	}
	prompts.c.Payload = `{"Action":"pnl","PNLEnabled":true}`
	handle(racingClick("300", "904", racingButton(t, client)))
	if store.enabled || !strings.Contains(client.text, "再確認") {
		t.Fatal("旧確認で公開範囲を変更した")
	}
	prompts.used = ""
	handle(cmd)
	handle(racingClick("300", "905", racingButton(t, client)))
	if !store.enabled {
		t.Fatal(client.text)
	}
	prompts.used = ""
	handle(racingCommand("300", "race-admin", "pnl", &discordgo.ApplicationCommandInteractionDataOption{Name: "enabled", Value: false}))
	handle(racingClick("300", "906", racingButton(t, client)))
	if store.enabled {
		t.Fatal("公開を停止できなかった")
	}
}

// 価格と台帳行から実際の SettlementForRace を通し、同じ最終券集合を両方の配送経路に渡す。
type standardNoticeSnapshot struct {
	usecase.RacingReadSnapshot
	race usecase.FinanceRace
	rows []usecase.RacingSettlementTicket
}

func (s *standardNoticeSnapshot) View(_ context.Context, fn func(usecase.RacingReadSnapshot) error) error {
	return fn(s)
}
func (s *standardNoticeSnapshot) Race(string) (usecase.FinanceRace, error) { return s.race, nil }
func (s *standardNoticeSnapshot) SettlementTickets(string) ([]usecase.RacingSettlementTicket, error) {
	return s.rows, nil
}

func standardNoticeFixture(t *testing.T, refunded bool) *standardNoticeSnapshot {
	t.Helper()
	const id = "2026-12-07/01"
	r := usecase.FinanceRace{ID: id, State: usecase.Settled, ResultID: "result:" + id, SettledAt: time.Unix(100, 0),
		Input: &racing.EngineInput{RaceID: id}, Odds: &racing.OddsSnapshot{RaceID: id, Version: racing.OddsVersion},
		Result: &racing.EngineResult{RaceID: id}}
	finish := []int{1, 2, 3, 4, 5, 6, 7, 8}
	for _, n := range finish {
		r.Input.Entries = append(r.Input.Entries, racing.EngineEntry{Number: n, Horse: racing.Horse{ID: n, Name: fmt.Sprintf("テスト馬%d", n)}})
		r.Odds.Entries = append(r.Odds.Entries, racing.OddsEntry{HorseID: n, Probability: 0.125, Tenths: 72})
		r.Result.Finish = append(r.Result.Finish, racing.EngineFinish{HorseID: n, Number: n, Rank: n})
	}
	if refunded {
		r.State, r.ResultID, r.Result = usecase.Refunded, "cancel:"+id, nil
	}
	sales := racing.StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true}
	if err := racing.FreezeCertifiedOdds(r.Odds, sales, racing.StandardProfileR2C); err != nil {
		t.Fatal(err)
	}
	s := &standardNoticeSnapshot{race: r}
	for _, status := range []string{usecase.TicketCancelled, usecase.TicketReplaced} {
		s.rows = append(s.rows, usecase.RacingSettlementTicket{Ticket: usecase.FinanceTicket{ID: int64(len(s.rows) + 1), User: "81111", RaceID: id, Stake: 50, Status: status}})
	}
	for _, price := range r.Odds.Standard.Prices {
		rule, odds, _ := r.Odds.StandardQuote(price.Kind, price.Key)
		for _, user := range []string{"81111", "82222"} {
			// 1人目は全買い目、2人目は同じ馬を含む4券種と外れの単勝。
			stake := int64(10)
			if user == "82222" {
				if price.Key != "1" && price.Key != "1:2" && !(price.Kind == racing.TicketWin && price.Key == "8") {
					continue
				}
				stake = 20
			}
			ticket := usecase.FinanceTicket{ID: int64(len(s.rows) + 1), RaceID: id, User: user, ResultID: r.ResultID,
				Kind: price.Kind, Selection: price.Selection, SelectionKey: price.Key, Stake: stake,
				OddsTenths: odds, OddsVersion: rule.ModelVersion, RuleVersion: rule.Version, Status: usecase.TicketLost}
			if len(price.Selection) == 1 {
				ticket.HorseID = price.Selection[0]
			}
			kind := "loss"
			if refunded {
				ticket.Status, ticket.Payout, kind = usecase.TicketRefunded, stake, "refund"
			} else if rule.Hit(price.Selection, finish) {
				ticket.Status, ticket.Payout, kind = usecase.TicketWon, stake*int64(odds)/10, "payout"
			}
			s.rows = append(s.rows, usecase.RacingSettlementTicket{Ticket: ticket, Ledger: usecase.RacingSettlementLedger{
				Count: 1, User: user, Kind: kind, ResultID: r.ResultID, Delta: fgb.Delta{Available: ticket.Payout, Held: -stake}}})
		}
	}
	return s
}

type pnlNoticeStore struct {
	deliveryPageStore
	announced bool
}

func (s *pnlNoticeStore) RacePNLEligible(context.Context, usecase.RacingDeliveryJob, string) (bool, error) {
	return true, nil
}
func (s *pnlNoticeStore) RacePNLCountsAnnounced(context.Context, string, string) (bool, error) {
	return s.announced, nil
}
func (s *pnlNoticeStore) RacePNLPage(ctx context.Context, key string) (string, bool, error) {
	return s.WeeklyPage(ctx, key)
}
func (s *pnlNoticeStore) PrepareRacePNLPages(ctx context.Context, j usecase.RacingDeliveryJob, pages []string) (string, error) {
	return s.PrepareWeeklyPages(ctx, j, pages)
}

func TestStandardNoticesUseSameFinalTickets(t *testing.T) {
	for _, refunded := range []bool{false, true} {
		t.Run(fmt.Sprintf("refunded=%t", refunded), func(t *testing.T) {
			ctx := t.Context()
			fixture := standardNoticeFixture(t, refunded)
			reader := usecase.NewRacingRead(fixture)
			id := fixture.race.ID
			public := func(announced bool) string {
				t.Helper()
				store := &pnlNoticeStore{announced: announced}
				store.failCheckpoint = -1
				client := new(deliveryNamedClient)
				worker := RacingDeliveryWorker{Store: store, Reader: reader, Client: client, Guild: "999", Channel: "123", Messages: true}
				job := usecase.RacingDeliveryJob{Key: "race_pnl:" + id, Kind: "race_pnl", Subject: id, Destination: "123"}
				if err := worker.deliver(ctx, job); err != nil || client.sends != 1 || !store.job.NoticePublished {
					t.Fatalf("競走別収支: %v: %s", err, client.content)
				}
				frozen := client.content
				store.announced = !announced
				if err := worker.deliver(ctx, store.job); err != nil || client.content != frozen || client.lookups != 2 || client.sends != 1 {
					t.Fatalf("再配送で公開内容が変化: %v: %s", err, client.content)
				}
				return frozen
			}
			if previous := public(false); strings.Contains(previous, "100枚｜") || strings.Contains(previous, "　5枚｜") {
				t.Fatalf("告知前の個人別枚数: %s", previous)
			}
			report := public(true)
			if !strings.Contains(report, "購入者 2人｜合計 105枚") || strings.Count(report, "\n") != 3 {
				t.Fatalf("人数・枚数・同名の購入者: %s", report)
			}
			for _, private := range []string{"81111", "82222", "@everyone", "テスト馬", "単勝", "複勝", "馬連", "馬単", "購入合計", "払戻", "残高", "債務"} {
				if strings.Contains(report, private) {
					t.Fatalf("公開範囲外 %q: %s", private, report)
				}
			}
			settlement, err := reader.SettlementForRace(ctx, id)
			if err != nil || len(settlement.Owners) != 2 {
				t.Fatalf("購入者数 %d: %v", len(settlement.Owners), err)
			}
			for i, owner := range settlement.Owners {
				count, stake := []int{100, 5}[i], []int64{1000, 100}[i]
				profit := fmt.Sprintf("%+d F$", owner.Payout-stake)
				if refunded {
					profit = "返還 0 F$"
					if owner.Payout != stake {
						t.Fatalf("返還額 %d", owner.Payout)
					}
				}
				if !strings.Contains(report, fmt.Sprintf("　%d枚｜%s", count, profit)) {
					t.Fatalf("個人別: %s", report)
				}
				store, client := &dmTestStore{eligible: true}, &dmTestClient{recipient: owner.User}
				worker := RacingDMWorker{Store: store, Reader: reader, Client: client, Guild: "999", BotID: "55"}
				job := usecase.RacingDMJob{RaceID: id, User: owner.User, Token: "token"}
				if err := worker.deliver(ctx, job); err != nil || client.sends != 1 || len(utf16.Encode([]rune(client.content))) > 1990 {
					t.Fatalf("本人DM: %v: %s", err, client.content)
				}
				want := fmt.Sprintf("確定馬券 %d枚\n購入合計 %d F$｜払戻合計 %d F$｜純収支 %+d F$", count, stake, owner.Payout, owner.Payout-stake)
				if !strings.Contains(client.content, want) {
					t.Fatalf("本人集計 %s: %s", want, client.content)
				}
				if i == 1 {
					for _, kind := range []string{"単勝", "複勝", "馬連", "馬単"} {
						if !strings.Contains(client.content, kind) {
							t.Fatalf("券種不足: %s", client.content)
						}
					}
				}
				client.content, err = renderRacingDM(settlement, owner.User, false)
				if err != nil {
					t.Fatal(err)
				}
				sent := store.checkpoints[len(store.checkpoints)-1]
				if err := worker.deliver(ctx, sent); err != nil || client.sends != 1 {
					t.Fatalf("旧版送信済み: %v", err)
				}
				client.content += "!"
				if err := worker.deliver(ctx, sent); !errors.Is(err, ErrRacingDeliveryPermission) || client.sends != 1 {
					t.Fatalf("本文の不一致: %v", err)
				}
			}
		})
	}
}
