package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

func TestLanesCLI(t *testing.T) {
	ctx := t.Context()
	runStudy := func(args ...string) []byte {
		t.Helper()
		var b bytes.Buffer
		if err := run(ctx, append([]string{"lanes"}, args...), &b, io.Discard); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	data := runStudy()
	var report usecase.LaneStudy
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	base := report.Candidates["base"]
	if base == nil || base.MatchedRaces != 14 || base.MatchedSelections == 0 || report.Weeks != 1 || report.ScheduleVersion != "4" {
		t.Fatal("wrong simulation cohort")
	}
	// 生成入口と既存 R00 の保存形式からの再生を同じコマンドで照合する。
	seed := report.Seeds[0]
	m, err := racing.GenerateMasterVersion(seed, racing.V9MasterVersion)
	if err != nil {
		t.Fatal(err)
	}
	date := racing.WeekStart(time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC))
	s, err := racing.GenerateScheduleVersion(ctx, m, date, rand.New(rand.NewSource(seed)).Int63(), nil, racing.SlotScheduleVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(s racing.Schedule) {
		t.Helper()
		var buf bytes.Buffer
		z := gzip.NewWriter(&buf)
		if err := json.NewEncoder(z).Encode(s); err != nil {
			t.Fatal(err)
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "R00-25001.jsonl.gz"), buf.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(s)
	if alt := runStudy("-schedules", dir); !bytes.Equal(data, alt) {
		t.Fatal("replay drift")
	}
	if err := json.Unmarshal(runStudy("-schedules", dir, "-candidate", "all"), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Candidates) != 12 {
		t.Fatal("missing one-factor alternatives")
	}
	for _, c := range report.Candidates {
		if c.MatchedRaces != 14 || c.MatchedSelections != base.MatchedSelections || c.Bins["middle"].Starts != base.Bins["start"].Starts {
			t.Fatal("unpaired simulation")
		}
	}
	s.Version = "test-106-R01"
	write(s)
	for _, args := range [][]string{{"-schedules", dir}, {"-candidate", "R2"}, {"-weeks", "0"}, {"-masters", "0"}, {"-seed", "9223372036854775807", "-masters", "2"}, {"extra"}} {
		if err := run(ctx, append([]string{"lanes"}, args...), io.Discard, io.Discard); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}
