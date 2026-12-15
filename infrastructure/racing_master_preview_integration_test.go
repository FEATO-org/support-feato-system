package infrastructure

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/internal/racingstudy/masterpreview"
	"github.com/FEATO-org/support-feato-system/usecase"
)

func TestRacingMasterPreviewDoesNotChangeStorageMariaDB(t *testing.T) {
	for _, tc := range []struct{ key, version string }{
		{"MASTER_LEGACY", racing.LegacyMasterVersion},
		{"MASTER_V9", racing.V9MasterVersion},
	} {
		t.Run(tc.key, func(t *testing.T) {
			x := newOwnerDB(t, tc.key) // ループバックの新規・空P5 fixtureのみ。実データを使わない。
			x.setup()
			ctx := x.ctx
			m, err := racing.GenerateMasterVersion(7301, tc.version)
			mustFinance(t, err)
			mustFinance(t, x.repo.Initialize(ctx, m))
			s := x.activation(m)
			raceID := usecase.FinanceRaceID(x.week.Format(racingDate), 1)
			horse := m.Horses[s.Races[0].Entries[0].HorseID-1]
			public := interfaces.NewRacingDiscord(x.reads, x.finance, "100")
			public.SetModeReader(x.store.RacingMode)
			c := x.dispatch(public, x.command("race", "next"), horse.Name)
			baselineUnopened := c.text

			check := func() {
				t.Helper()
				master, err := x.repo.Master(ctx)
				mustFinance(t, err)
				base, err := masterpreview.Legacy(master)
				mustFinance(t, err)
				name := "テストホース"
				change, err := masterpreview.BuildEdit(base, masterpreview.Patch{
					Horses: []masterpreview.HorsePatch{{ID: horse.ID, Name: &name}},
				})
				mustFinance(t, err)
				access := masterpreview.Access{Scope: masterpreview.Scope{Guild: "100", Channel: "200", Actor: "300000045"},
					ConfiguredGuild: "100", AllowListed: true, Administrator: true}
				digest, err := masterpreview.HistoryFingerprint([]racing.Schedule{s})
				mustFinance(t, err)
				boundary := masterpreview.Boundary{Current: base.Ref(), LatestWeek: s.Week, History: digest}
				now := time.UnixMicro(x.clock.micros.Load())
				review, err := masterpreview.Preview(change, boundary, access, "旧版保持の検証", now)
				mustFinance(t, err)
				d, err := masterpreview.Confirm(review, masterpreview.Confirmation{ReviewDigest: review.Digest(), RequestID: "49301"},
					boundary, access, now, nil)
				mustFinance(t, err)
				// 確認後の候補もまだ隔離案。DBに対する保存入口を設けていない。
				proposal, err := d.Snapshot.Master()
				mustFinance(t, err)
				if proposal.Horses[horse.ID-1].Name != name || proposal.Version != tc.version ||
					!reflect.DeepEqual(master, m) || d.Receipt.Candidate.Revision != 2 {
					t.Fatal("preview did not produce isolated, versioned change")
				}
			}

			unopenedRows := masterPreviewRows(t, x.db)
			check()
			if c := x.dispatch(public, x.command("race", "next"), horse.Name); c.text != baselineUnopened {
				t.Fatal("confirmed, unopened card changed during dry-run")
			}
			if got := masterPreviewRows(t, x.db); got != unopenedRows {
				t.Fatal("dry-run wrote to existing records before sale")
			}

			mustFinance(t, x.finance.Join(ctx, "123", "49001", usecase.FGBConsentVersion))
			opened, err := x.finance.Open(ctx, raceID)
			mustFinance(t, err)
			var frozen string
			mustFinance(t, x.db.QueryRowContext(ctx, "SELECT frozen FROM racing_finance_races WHERE id=?", raceID).Scan(&frozen))
			var saved financeFrozen
			mustFinance(t, json.Unmarshal([]byte(frozen), &saved))
			expected, err := racing.RunRace(*saved.Input)
			mustFinance(t, err)
			bought, err := x.finance.Purchase(ctx, usecase.FinanceBet{
				User: "123", RaceID: raceID, Interaction: "49002", HorseID: expected.Finish[0].HorseID, Stake: 100,
			})
			mustFinance(t, err)
			openRows := masterPreviewRows(t, x.db)
			check()
			// 新しいサービスで発売を再試行しても、既存発売入力と価格だけを読む。
			restarted := usecase.NewRacingFinanceWithSeedSource(x.store, true, func() (int64, error) {
				return 0, errors.New("seed must not be drawn again")
			})
			again, err := restarted.Open(ctx, raceID)
			mustFinance(t, err)
			if !reflect.DeepEqual(again, opened) || masterPreviewRows(t, x.db) != openRows {
				t.Fatal("dry-run or open replay changed fixed race, ticket, audit, or ledger")
			}

			x.clock.set(opened.Cutoff)
			_, err = x.finance.Close(ctx, raceID)
			mustFinance(t, err)
			x.clock.set(opened.Scheduled)
			_, err = x.finance.Start(ctx, raceID)
			mustFinance(t, err)
			_, err = x.finance.ConfirmResult(ctx, raceID)
			mustFinance(t, err)
			settled, err := x.finance.SettleRace(ctx, raceID)
			mustFinance(t, err)
			if settled.Result == nil || !reflect.DeepEqual(settled.Result.Finish, expected.Finish) {
				t.Fatal("settlement changed a replay of the previous master")
			}
			var existingFrozen string
			var payout int64
			mustFinance(t, x.db.QueryRowContext(ctx, "SELECT frozen FROM racing_finance_races WHERE id=?", raceID).Scan(&existingFrozen))
			mustFinance(t, x.db.QueryRowContext(ctx, "SELECT payout FROM racing_tickets WHERE id=?", bought.Ticket.ID).Scan(&payout))
			if existingFrozen != frozen || payout != bought.Ticket.Stake*int64(bought.Ticket.OddsTenths)/10 {
				t.Fatal("fixed input or payout changed")
			}
			rowsAfter := masterPreviewRows(t, x.db)
			check()
			past := x.dispatch(public, x.command("race", "result", "race-id", raceID), horse.Name)
			for _, secret := range []string{"テストホース", "Abilities", "Traits", "GenerationSeed", "Snapshot", "49301"} {
				if strings.Contains(past.text, secret) {
					t.Fatal("private preview or hidden contract exposed in result")
				}
			}
			if masterPreviewRows(t, x.db) != rowsAfter {
				t.Fatal("read-only preview changed historical rows")
			}
			audit, err := x.finance.Audit(ctx)
			mustFinance(t, err)
			if audit.BalanceMismatches+audit.HeldMismatches+audit.SettlementMismatches+audit.OpenTickets != 0 {
				t.Fatalf("ledger audit mismatch: %+v", audit)
			}
		})
	}
}

// 比較対象はこの試験が作ったfixtureの行のみ。同件数の上書きも検出する。
func masterPreviewRows(t *testing.T, db *sql.DB) [32]byte {
	t.Helper()
	h := sha256.New()
	enc := json.NewEncoder(h)
	for _, q := range []string{
		"SELECT * FROM racing_master ORDER BY id", "SELECT * FROM racing_schedules ORDER BY week_start",
		"SELECT * FROM racing_finance_races ORDER BY id", "SELECT * FROM racing_tickets ORDER BY id",
		"SELECT * FROM fgb_accounts ORDER BY discord_id", "SELECT * FROM fgb_ledger ORDER BY id", "SELECT * FROM fgb_receipts ORDER BY operation_key",
		"SELECT * FROM racing_owners ORDER BY owner_id", "SELECT * FROM racing_horse_ownerships ORDER BY horse_id,owner_id",
		"SELECT * FROM racing_race_owners ORDER BY race_id,horse_id,stage",
		"SELECT * FROM racing_management_audit ORDER BY id", "SELECT * FROM racing_admin_confirmations ORDER BY token",
		"SELECT * FROM racing_delivery_jobs ORDER BY job_key",
	} {
		mustFinance(t, enc.Encode(q))
		rows, err := db.QueryContext(t.Context(), q)
		mustFinance(t, err)
		func() {
			defer rows.Close()
			columns, err := rows.Columns()
			mustFinance(t, err)
			values := make([]sql.RawBytes, len(columns))
			dest := make([]any, len(columns))
			for i := range dest {
				dest[i] = &values[i]
			}
			for rows.Next() {
				mustFinance(t, rows.Scan(dest...))
				mustFinance(t, enc.Encode(values))
			}
			mustFinance(t, rows.Err())
		}()
	}
	return [32]byte(h.Sum(nil))
}
