package usecase

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

func TestStandardDatasetRoundTrip(t *testing.T) {
	var dataset bytes.Buffer
	summary, err := GenerateStandardDataset(context.Background(), &dataset, 25001, 1, "test-source")
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(dataset.Bytes())
	if summary.SHA256 != hex.EncodeToString(digest[:]) || summary.PlannedSlots != 14 {
		t.Fatalf("invalid summary: %+v", summary)
	}
	header, count, err := ReadStandardDataset(bytes.NewReader(dataset.Bytes()), func(r StandardDatasetRace) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if header.Seed != 25001 || header.Weeks != 1 || count != summary.Races || count == 0 {
		t.Fatalf("invalid records: %+v %d", header, count)
	}
	lines := bytes.Split(bytes.TrimSpace(dataset.Bytes()), []byte("\n"))
	truncated := bytes.Join(lines[:len(lines)-1], []byte("\n"))
	if _, _, err := ReadStandardDataset(bytes.NewReader(truncated), func(StandardDatasetRace) error { return nil }); err == nil {
		t.Fatal("truncated dataset accepted")
	}
	var again bytes.Buffer
	other, err := GenerateStandardDataset(context.Background(), &again, 25001, 1, "test-source")
	if err != nil {
		t.Fatal(err)
	}
	if summary.SHA256 != other.SHA256 || !bytes.Equal(dataset.Bytes(), again.Bytes()) {
		t.Fatal("dataset is not deterministic")
	}
}

func TestStandardDatasetRejectsInvalidFinish(t *testing.T) {
	var dataset bytes.Buffer
	enc := json.NewEncoder(&dataset)
	enc.Encode(standardDatasetLine{Header: &StandardDatasetHeader{Version: "1", SourceSHA: "test", Weeks: 1}})
	enc.Encode(standardDatasetLine{Race: &StandardDatasetRace{Division: 1, Entries: []racing.OddsEntry{{HorseID: 1}, {HorseID: 2}, {HorseID: 3}, {HorseID: 4}}, Finish: []int{1, 2, 3, 3}}})
	_, _, err := ReadStandardDataset(&dataset, func(StandardDatasetRace) error { return nil })
	if err == nil {
		t.Fatal("duplicate finish accepted")
	}
}

func TestStandardCalibrationEventCounts(t *testing.T) {
	var dataset bytes.Buffer
	enc := json.NewEncoder(&dataset)
	enc.Encode(standardDatasetLine{Header: &StandardDatasetHeader{Version: "1", SourceSHA: "test", Weeks: 1}})
	enc.Encode(standardDatasetLine{Race: &StandardDatasetRace{Division: 1, Entries: []racing.OddsEntry{{HorseID: 1}, {HorseID: 2}, {HorseID: 3}, {HorseID: 4}}, Finish: []int{1, 2, 3, 4}}})
	enc.Encode(standardDatasetLine{End: &standardDatasetEnd{Races: 1}})
	report, err := AnalyzeStandardDataset(&dataset, 15)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		key          string
		events, hits int64
	}{
		{"place/min_11/max_1000/all", 4, 2},
		{"quinella/min_11/max_1000/all", 6, 1},
		{"exacta/min_11/max_1000/all", 12, 1},
	} {
		b := report.Bins[tc.key]
		if b == nil || b.Events != tc.events || b.Hits != tc.hits {
			t.Fatalf("%s: %+v", tc.key, b)
		}
	}
}

func TestStandardStructureDetectsGuaranteedWinPortfolio(t *testing.T) {
	var dataset bytes.Buffer
	enc := json.NewEncoder(&dataset)
	enc.Encode(standardDatasetLine{Header: &StandardDatasetHeader{Version: "1", SourceSHA: "test", Weeks: 1}})
	enc.Encode(standardDatasetLine{Race: &StandardDatasetRace{Division: 1, Entries: []racing.OddsEntry{{HorseID: 1, Tenths: 50}, {HorseID: 2, Tenths: 50}, {HorseID: 3, Tenths: 50}, {HorseID: 4, Tenths: 50}}, Finish: []int{1, 2, 3, 4}}})
	enc.Encode(standardDatasetLine{End: &standardDatasetEnd{Races: 1}})
	report, err := AnalyzeStandardStructure(&dataset, 15)
	if err != nil {
		t.Fatal(err)
	}
	if got := report.Groups["win"]; got == nil || got.Races != 1 || got.GuaranteedProfit != 1 {
		t.Fatalf("unexpected win portfolio result: %+v", got)
	}
}

func TestStandardEconomyBalancesAndSharedParticipation(t *testing.T) {
	var dataset bytes.Buffer
	if _, err := GenerateStandardDataset(context.Background(), &dataset, 25001, 1, "test-source"); err != nil {
		t.Fatal(err)
	}
	report, err := AnalyzeStandardEconomy(&dataset, 7.5)
	if err != nil {
		t.Fatal(err)
	}
	if report.Races != 14 || len(report.Scenarios) != 6 {
		t.Fatalf("unexpected replay size: %+v", report)
	}
	for _, scenario := range report.Scenarios {
		for _, agent := range scenario.Agents {
			if agent.Balance.Held != 0 || agent.Balance.Available != 1000+agent.Loan+agent.Payout-agent.Stake-agent.Repayment || agent.Balance.Debt != agent.Loan-agent.Repayment {
				t.Fatalf("%s account does not reconcile: %+v", scenario.Name, agent)
			}
		}
	}
}

func TestCertifiedCandidateAndEconomyUseSameSnapshot(t *testing.T) {
	var dataset bytes.Buffer
	if _, err := GenerateStandardDataset(context.Background(), &dataset, 25001, 1, "test-source"); err != nil {
		t.Fatal(err)
	}
	report, err := AnalyzeCertifiedCandidates(bytes.NewReader(dataset.Bytes()), "R2", "C")
	if err != nil {
		t.Fatal(err)
	}
	if report.Races == 0 || report.Certified != report.Races {
		t.Fatalf("incomplete certificates: %+v", report)
	}
	for _, key := range []string{"win/all", "place/all", "quinella/all", "exacta/all"} {
		if report.Bins[key] == nil || report.Bins[key].Events == 0 {
			t.Fatalf("missing market %s", key)
		}
	}
	for _, budget := range []int64{100, 300, 500, 1000} {
		economy, err := AnalyzeCertifiedEconomy(bytes.NewReader(dataset.Bytes()), "R2", "C", budget)
		if err != nil || economy.Races != int(report.Races) || len(economy.Scenarios) != 6 {
			t.Fatalf("budget %d: races %d, err %v", budget, economy.Races, err)
		}
		for _, scenario := range economy.Scenarios {
			for _, agent := range scenario.Agents {
				if agent.Balance.Available < 0 || agent.Balance.Held != 0 || agent.Balance.Debt < 0 {
					t.Fatalf("invalid terminal balance: %+v", agent.Balance)
				}
			}
		}
	}
	if _, err := AnalyzeCertifiedEconomy(bytes.NewReader(dataset.Bytes()), "R2", "C", 1010); err == nil {
		t.Fatal("accepted budget exceeding the new contract")
	}
}
