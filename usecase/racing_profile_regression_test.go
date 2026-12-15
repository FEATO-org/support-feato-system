package usecase

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"
)

// 既存CLIの18週を丸ごと比較。113戦目と226戦目の中止、日次融資、
// 離脱・復帰、週次精算を跨いでも、全口座・全戦略の履歴が変わらない。
func TestPublishedEconomyGolden(t *testing.T) {
	report, err := SimulateRacingP3Economy(t.Context(), 25001, 18)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(report.Economy)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(raw)); got != "7fdd3db42bf0d6c48bc03ce5b43e7b4c61ab44da49138d56a351c099bab40797" {
		t.Fatalf("published economy changed: %s", got)
	}
}
