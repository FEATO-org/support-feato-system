package infrastructure

import (
	"context"
	"sync"
	"testing"

	"github.com/FEATO-org/support-feato-system/usecase"
)

// This requires a dedicated empty, pre-migrated local sfs_racing_p5_ schema.
func TestRacingAdminJobsMariaDB(t *testing.T) {
	db := p5Database(t, "SFS_RACING_ADMIN_TEST_DSN")
	ctx := t.Context()
	var existing int
	if err := db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM racing_admin_jobs)+(SELECT COUNT(*) FROM racing_admin_confirmations)`).Scan(&existing); err != nil {
		t.Fatal(err)
	}
	if existing != 0 {
		t.Fatal("admin fixture tables must be empty")
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM racing_admin_jobs WHERE interaction_id='910001'`)
		_, _ = db.ExecContext(context.Background(), `DELETE FROM racing_admin_confirmations WHERE token='integration-token'`)
	})
	repo := NewRacingAdminJobRepository(db)
	job := usecase.RacingAdminJob{InteractionID: "910001", GuildID: "100", ActorID: "300", Kind: "schedule", Subject: "2026-12-07", Seed: 42}
	if err := repo.EnqueueAdminJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	replay := job
	replay.Seed = 99
	if err := repo.EnqueueAdminJob(ctx, replay); err != nil {
		t.Fatalf("idempotent enqueue: %v", err)
	}
	replay.Subject = "2026-12-14"
	if err := repo.EnqueueAdminJob(ctx, replay); err == nil {
		t.Fatal("accepted conflicting interaction")
	}
	var wg sync.WaitGroup
	var claimed [2]usecase.RacingAdminJob
	var ok [2]bool
	var errs [2]error
	for i := range 2 {
		wg.Add(1)
		go func(i int) { defer wg.Done(); claimed[i], ok[i], errs[i] = repo.ClaimAdminJob(ctx) }(i)
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil || ok[0] == ok[1] {
		t.Fatalf("claim: %v %v, %v %v", ok[0], ok[1], errs[0], errs[1])
	}
	first := claimed[0]
	if !ok[0] {
		first = claimed[1]
	}
	if first.Seed != 42 {
		t.Fatal("replay replaced original seed")
	}
	if _, err := db.ExecContext(ctx, `UPDATE racing_admin_jobs SET lease_until_us=0 WHERE interaction_id=?`, job.InteractionID); err != nil {
		t.Fatal(err)
	}
	second, found, err := repo.ClaimAdminJob(ctx)
	if err != nil || !found || second.LeaseToken == first.LeaseToken {
		t.Fatalf("reclaim: %t %v", found, err)
	}
	if err := repo.FinishAdminJob(ctx, first, "stale", true); err == nil {
		t.Fatal("stale lease completed job")
	}
	if err := repo.FinishAdminJob(ctx, second, "completed", true); err != nil {
		t.Fatal(err)
	}
	confirmation := usecase.RacingAdminConfirmation{Token: "integration-token", GuildID: "100", ChannelID: "200", ActorID: "300", Payload: `{"Action":"activate"}`}
	if err := repo.SaveAdminConfirmation(ctx, confirmation); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ClaimAdminConfirmation(ctx, confirmation.Token, "100", "200", "301", "910002"); err == nil {
		t.Fatal("other actor claimed confirmation")
	}
	got, err := repo.ClaimAdminConfirmation(ctx, confirmation.Token, "100", "200", "300", "910002")
	if err != nil || got != confirmation.Payload {
		t.Fatalf("confirmation: %v", err)
	}
	if _, err := repo.ClaimAdminConfirmation(ctx, confirmation.Token, "100", "200", "300", "910002"); err != nil {
		t.Fatalf("same interaction replay: %v", err)
	}
	if _, err := repo.ClaimAdminConfirmation(ctx, confirmation.Token, "100", "200", "300", "910003"); err == nil {
		t.Fatal("another interaction claimed confirmation")
	}
	if _, err := db.ExecContext(ctx, `UPDATE racing_admin_confirmations SET expires_us=0 WHERE token=?`, confirmation.Token); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ClaimAdminConfirmation(ctx, confirmation.Token, "100", "200", "300", "910002"); err == nil {
		t.Fatal("expired confirmation accepted")
	}
}

func TestRacingAdminDeliveryRetryMariaDB(t *testing.T) {
	db := p5Database(t, "SFS_RACING_ADMIN_TEST_DSN")
	ctx := t.Context()
	var n int
	if err := db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM racing_settings)+(SELECT COUNT(*) FROM racing_management_audit)+(SELECT COUNT(*) FROM racing_delivery_jobs)`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("admin delivery fixture tables must be empty")
	}
	t.Cleanup(func() {
		c := context.Background()
		_, _ = db.ExecContext(c, `DELETE FROM racing_delivery_jobs WHERE job_key='result:2026-12-07/01:200'`)
		_, _ = db.ExecContext(c, `DELETE FROM racing_management_audit WHERE interaction_id IN ('920001','920002')`)
		_, _ = db.ExecContext(c, `DELETE FROM racing_settings WHERE id=1 AND guild_id='100'`)
	})
	_, err := db.ExecContext(ctx, `INSERT INTO racing_settings (id,guild_id,channel_id,role_id,notifications,role_sync,revision,updated_us) VALUES (1,'100','200','400',1,0,1,1)`)
	if err != nil {
		t.Fatal(err)
	}
	key := "result:2026-12-07/01:200"
	_, err = db.ExecContext(ctx, `INSERT INTO racing_delivery_jobs (job_key,kind,subject,destination,status,send_uncertain,created_us,updated_us) VALUES (?,'result','2026-12-07/01','200','failed',1,2,2)`, key)
	if err != nil {
		t.Fatal(err)
	}
	r := NewRacingDeliveryRepository(db)
	actor := usecase.RacingAdminActor{GuildID: "100", UserID: "300", InteractionID: "920001"}
	if err := r.RetryAs(ctx, key, "", false, actor); err == nil {
		t.Fatal("uncertain send accepted without reconciliation")
	}
	var status string
	var audit int
	if err := db.QueryRowContext(ctx, `SELECT status,(SELECT COUNT(*) FROM racing_management_audit) FROM racing_delivery_jobs WHERE job_key=?`, key).Scan(&status, &audit); err != nil || status != "failed" || audit != 0 {
		t.Fatalf("failed request changed state: %s %d %v", status, audit, err)
	}
	if err := r.RetryAs(ctx, key, "", true, actor); err != nil {
		t.Fatal(err)
	}
	if err := r.RetryAs(ctx, key, "", true, actor); err != nil {
		t.Fatalf("idempotent retry: %v", err)
	}
	if err := r.RetryAs(ctx, key, "123", false, actor); err == nil {
		t.Fatal("accepted conflicting retry interaction")
	}
	if _, err := db.ExecContext(ctx, `UPDATE racing_delivery_jobs SET status='failed',send_uncertain=0,lease_until_us=0 WHERE job_key=?`, key); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE racing_settings SET channel_id='201' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	actor.InteractionID = "920002"
	if err := r.RetryAs(ctx, key, "", false, actor); err == nil {
		t.Fatal("accepted stale destination")
	}
}
