package usecase

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"io"
	"math/rand"
	"os"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

var laneHistory = flag.String("lane-history", "", "optional 520-week R00-25001.jsonl.gz from TestGenerateWeeklyProfile")

// 通常CIでも履歴窓の8週を越える。長期試験では既存CLIで別途生成・圧縮した番組を使う。
func TestWalkR00History(t *testing.T) {
	const seed = 25001
	weeks := 10
	var saved io.Reader
	if *laneHistory != "" {
		f, err := os.Open(*laneHistory)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		z, err := gzip.NewReader(f)
		if err != nil {
			t.Fatal(err)
		}
		defer z.Close()
		saved, weeks = z, 520
	} else {
		var data bytes.Buffer
		master, err := racing.GenerateMasterVersion(seed, racing.V9MasterVersion)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Date(2027, 1, 4, 0, 0, 0, 0, financeJST)
		rng := rand.New(rand.NewSource(seed))
		var history []racing.Schedule
		for i := range weeks {
			s, err := racing.GenerateScheduleVersion(t.Context(), master, start.AddDate(0, 0, 7*i), rng.Int63(), history, racing.SlotScheduleVersion, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.NewEncoder(&data).Encode(s); err != nil {
				t.Fatal(err)
			}
			history = append(history, s)
			history = history[max(0, len(history)-8):]
		}
		saved = &data
	}

	digest := func(src io.Reader) []byte {
		t.Helper()
		hash := sha256.New()
		encoder := json.NewEncoder(hash)
		prior := map[int]time.Time{}
		rng := rand.New(rand.NewSource(seed))
		var weekSeed int64
		crossWeek, races := 0, 0
		err := WalkR00(t.Context(), seed, weeks, src, func(week, slot int, in racing.EngineInput) error {
			if slot == 0 {
				weekSeed = rng.Int63()
			}
			at := time.Date(2027, 1, 4+7*week+slot/2, 12, 30, 0, 0, financeJST)
			if slot%2 == 1 {
				at = at.Add(8*time.Hour + 30*time.Minute)
			}
			if in.Race.Start != at || in.Seed != seasonDrawSeed(weekSeed, slot, 0, 1) {
				t.Fatal("slot time or seed drift")
			}
			for _, e := range in.Entries {
				var previous *time.Time
				if last, ok := prior[e.Horse.ID]; ok {
					previous = &last
					if racing.WeekStart(last) != racing.WeekStart(at) {
						crossWeek++
					}
				}
				draw, err := racing.DrawSlotCondition(at, previous, e.Trainer.Traits, seasonDrawSeed(weekSeed, slot, e.Horse.ID, 0))
				if err != nil || draw.Condition != e.Condition {
					t.Fatal("condition history drift")
				}
				prior[e.Horse.ID] = at
			}
			races++
			return encoder.Encode(in)
		})
		if err != nil || races != 14*weeks || crossWeek == 0 {
			t.Fatalf("incomplete season: %d races, %d cross-week starts: %v", races, crossWeek, err)
		}
		t.Logf("%d races, %d cross-week starts, input SHA-256 %x", races, crossWeek, hash.Sum(nil))
		return hash.Sum(nil)
	}
	if !bytes.Equal(digest(saved), digest(nil)) {
		t.Fatal("generated vs saved R00 differs")
	}
}

func TestWalkR00RejectsTruncatedInput(t *testing.T) {
	if err := WalkR00(t.Context(), 25001, 1, &bytes.Buffer{}, func(_, _ int, in racing.EngineInput) error { return nil }); err == nil {
		t.Fatal("empty cache silently regenerated")
	}
}
