package infrastructure

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

func TestRacingDMDeliveryMariaDB(t *testing.T) {
	db := p5Database(t, "SFS_RACING_DM_TEST_DSN")
	ctx := t.Context()
	queries := []string{
		`INSERT INTO racing_master(id,generation_version,generation_seed,snapshot) VALUES(1,'test',1,'{}')`,
		`INSERT INTO racing_schedules(week_start,master_id,generation_version,generation_seed,snapshot) VALUES('2026-12-07',1,'test',1,'{}')`,
		`INSERT INTO racing_finance_races(id,week_start,slot,scheduled_us,opened_us,result_ready_us,actual_start_us,settled_us,state,schedule_version,result_id,cancellation_reason) VALUES('2026-12-07/01','2026-12-07',1,150,110,200,150,210,'Settled','test','result:2026-12-07/01','')`,
		`INSERT INTO fgb_accounts(discord_id,available,held,debt,opened_us,joined_us,last_purchase_us,joined,consent_version,desired_role,consecutive_weeks,maximum_weeks,total_weeks,granted_count,escaped_count,last_settlement_week) VALUES('22',0,0,0,100,100,0,1,'2',0,0,0,0,0,0,'')`,
		`INSERT INTO racing_tickets(race_id,discord_id,horse_id,ticket_kind,selection,selection_key,odds_version,rule_version,odds_tenths,stake,ticket_state,active,payout,result_id,created_us) VALUES('2026-12-07/01','22',1,'win','[1]','1','1','1',20,100,'won',NULL,200,'result:2026-12-07/01',120)`,
		`INSERT INTO fgb_ledger(discord_id,kind,reference_id,reason,actor,available_delta,held_delta,debt_delta,available_before,held_before,debt_before,available_after,held_after,debt_after,created_us) VALUES('22','payout','1','result:2026-12-07/01','',200,-100,0,0,100,0,200,0,0,210)`,
		`INSERT INTO racing_settings(id,guild_id,channel_id,role_id,notifications,role_sync,revision,notification_since_us,updated_us) VALUES(1,'11','33','',1,0,1,100,100)`,
		`INSERT INTO racing_dm_settings(discord_id,enabled,enabled_since_us,updated_us) VALUES('22',1,110,110)`,
		`INSERT INTO racing_dm_control(id,enabled,updated_us) VALUES(1,1,110)`,
		`INSERT INTO racing_delivery_jobs(job_key,kind,subject,destination,status,created_us,updated_us) VALUES('result:2026-12-07/01:33','result','2026-12-07/01','33','failed',120,120)`,
	}
	for _, query := range queries {
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	const raceID = "2026-12-07/01"
	in := &racing.EngineInput{RaceID: raceID}
	odds := &racing.OddsSnapshot{RaceID: raceID, Version: racing.OddsVersion}
	out := racing.EngineResult{RaceID: raceID}
	for i := 1; i <= 4; i++ {
		in.Entries = append(in.Entries, racing.EngineEntry{Number: i, Horse: racing.Horse{ID: i, Name: "保存時の馬名"}})
		odds.Entries = append(odds.Entries, racing.OddsEntry{HorseID: i, Tenths: 20, Probability: 0.25})
		out.Finish = append(out.Finish, racing.EngineFinish{HorseID: i, Number: i, Rank: i})
	}
	frozen, err := json.Marshal(financeFrozen{Input: in, Odds: odds})
	if err != nil {
		t.Fatal(err)
	}
	result, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE racing_finance_races SET frozen=?,result=? WHERE id='2026-12-07/01'`, frozen, result); err != nil {
		t.Fatal(err)
	}
	reader := NewRacingReadRepository(db)
	if err := reader.View(ctx, func(snapshot usecase.RacingReadSnapshot) error {
		rows, err := snapshot.(*racingFinanceTx).SettlementTickets("2026-12-07/01")
		if err != nil {
			return err
		}
		if len(rows) != 1 || rows[0].Ledger.Kind != "payout" || rows[0].Ledger.Count != 1 || rows[0].Ledger.Delta.Available != 200 {
			t.Fatalf("unexpected settlement rows %+v", rows)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	settlement, err := usecase.NewRacingRead(reader).SettlementForRace(ctx, "2026-12-07/01")
	if err != nil || len(settlement.Owners) != 1 || settlement.Owners[0].Net != 100 || settlement.Race.Entries[0].Name != "保存時の馬名" {
		t.Fatalf("settlement %+v %v", settlement, err)
	}
	repo := NewRacingDeliveryRepository(db)
	if err := repo.ReconcileDM(ctx, "11"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := repo.ClaimDM(ctx, time.Minute); err != nil || ok {
		t.Fatalf("failed result permitted DM: %v %v", ok, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE racing_settings SET notifications=0,updated_us=220 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if err := repo.ReconcileDM(ctx, "11"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := repo.ClaimDM(ctx, time.Minute); err != nil || ok {
		t.Fatalf("disabled notification bypassed failed result: %v %v", ok, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE racing_delivery_jobs SET published_us=230 WHERE kind='result'`); err != nil {
		t.Fatal(err)
	}
	if err := repo.ReconcileDM(ctx, "11"); err != nil {
		t.Fatal(err)
	}
	j, ok, err := repo.ClaimDM(ctx, time.Minute)
	if err != nil || !ok || j.User != "22" {
		t.Fatalf("claim: %+v %v %v", j, ok, err)
	}
	j.Uncertain, j.Channel = true, "44"
	if err := repo.CheckpointDM(ctx, j); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE racing_dm_delivery_jobs SET lease_until_us=0`); err != nil {
		t.Fatal(err)
	}
	if err := repo.CheckpointDM(ctx, j); !errors.Is(err, usecase.ErrDeliveryLease) {
		t.Fatalf("stale checkpoint: %v", err)
	}
	j, ok, err = repo.ClaimDM(ctx, time.Minute)
	if err != nil || !ok || !j.Uncertain || j.Channel != "44" {
		t.Fatalf("reclaimed %+v %v %v", j, ok, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE fgb_accounts SET joined=0 WHERE discord_id='22'`); err != nil {
		t.Fatal(err)
	}
	if eligible, err := repo.DMEligible(ctx, j, "11"); err != nil || eligible {
		t.Fatalf("left account eligible: %v %v", eligible, err)
	}
}
