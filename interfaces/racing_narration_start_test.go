package interfaces

import (
	"fmt"
	"math/bits"
	"slices"
	"strings"
	"testing"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

func narrationStartCard(n int) usecase.PublicRacingCard {
	card := racingRaceCard()
	card.State = usecase.ResultConfirmed
	card.Result = &racing.PublicEngineResult{RaceID: card.ID, Events: []racing.PublicEngineEvent{}}
	for i := 3; i <= n; i++ {
		card.Entries = append(card.Entries, usecase.PublicFinanceEntry{HorseID: 20 - i, Number: i, Name: fmt.Sprintf("出走馬%d", i)})
	}
	for _, e := range card.Entries {
		card.Result.Finish = append(card.Result.Finish, racing.EngineFinish{Rank: e.Number, HorseID: e.HorseID, Number: e.Number})
	}
	return card
}

func TestNarrationStartEverySubset(t *testing.T) {
	const (
		together = "各馬揃ったスタートです！"
		mostly   = "おおむね揃ったスタートとなりました。"
		mixed    = "ばらけたスタートとなりました。"
		wave     = "多くの馬が出遅れる波乱のスタートとなりました。"
		allLate  = "全馬がスタートで後手を踏みました。"
	)
	for _, tc := range []struct {
		n, goodFrom int
		leads       []string // 出遅れ 0 頭から全頭まで
	}{
		{4, 2, []string{together, mostly, mixed, wave, allLate}},
		{5, 3, []string{together, mostly, mixed, mixed, wave, allLate}},
		{6, 3, []string{together, mostly, mixed, mixed, mixed, wave, allLate}},
		{7, 4, []string{together, mostly, mixed, mixed, mixed, mixed, wave, allLate}},
		{8, 4, []string{together, mostly, mostly, mixed, mixed, mixed, wave, wave, allLate}},
	} {
		for mask := 0; mask < 1<<tc.n; mask++ {
			card := narrationStartCard(tc.n)
			d := bits.OnesCount(uint(mask))
			want := "**発走**\n" + tc.leads[d]
			var late, good []string
			for i, entry := range card.Entries {
				name := fmt.Sprintf("%d番%s", entry.Number, entry.Name)
				if mask&(1<<i) != 0 {
					late = append(late, name)
					event := racing.PublicEngineEvent{Phase: "start", Type: "start_delay", HorseID: entry.HorseID}
					card.Result.Events = append(card.Result.Events, event, event) // 再記録でも1頭
				} else {
					good = append(good, name)
				}
			}
			if d > 0 && d < tc.goodFrom {
				want += strings.Join(late, "、") + "が出遅れました。"
			} else if d >= tc.goodFrom && d < tc.n {
				particle := "が"
				if tc.leads[d] == wave {
					particle = "は"
				}
				want += strings.Join(good, "、") + particle + "好スタートを切りました。"
			}
			slices.Reverse(card.Entries)
			slices.Reverse(card.Result.Events)
			if got := racingNarrationBlocks(card)[0]; got != want || card.Entries[0].Number != tc.n {
				t.Fatalf("N=%d D=%d mask=%b: got %q, want %q", tc.n, d, mask, got, want)
			}
		}
	}
}

func TestNarrationIncompleteStart(t *testing.T) {
	type card = usecase.PublicRacingCard
	for _, tc := range []struct {
		name string
		edit func(*card)
	}{
		{"missing events", func(c *card) { c.Result.Events = nil }},
		{"missing ID", func(c *card) { c.Result.RaceID = "" }},
		{"different race", func(c *card) { c.Result.RaceID = "2027-01-04/02" }},
		{"missing entry", func(c *card) { c.Entries = c.Entries[:3] }},
		{"missing name", func(c *card) { c.Entries[3].Name = " " }},
		{"duplicate number", func(c *card) { c.Entries[3].Number = 3 }},
		{"duplicate ID", func(c *card) { c.Entries[3].HorseID = 41 }},
		{"missing finish", func(c *card) { c.Result.Finish = c.Result.Finish[:3] }},
		{"duplicate finish", func(c *card) { c.Result.Finish[3] = c.Result.Finish[2] }},
		{"wrong finish number", func(c *card) { c.Result.Finish[3].Number = 1 }},
		{"unknown finish ID", func(c *card) { c.Result.Finish[3].HorseID = 123 }},
		{"missing rank", func(c *card) { c.Result.Finish[0].Rank = 0 }},
		{"unknown delay", func(c *card) { c.Result.Events[0].HorseID = 999 }},
		{"unknown start event", func(c *card) { c.Result.Events[0].Type = "other" }},
		{"unknown later phase", func(c *card) { c.Result.Events[0].Phase = "future" }},
		{"unknown later horse", func(c *card) {
			c.Result.Events[0] = racing.PublicEngineEvent{Phase: "finish", Type: "duel", HorseID: 999}
		}},
		{"missing delay", func(c *card) {
			c.Result.Events[0] = racing.PublicEngineEvent{Phase: "early", Type: "recovery_success", HorseID: 41}
		}},
		{"running", func(c *card) { c.State = usecase.Running }},
		{"not held", func(c *card) { c.PreActivationSkip = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := narrationStartCard(4)
			for _, e := range c.Entries[:2] {
				c.Result.Events = append(c.Result.Events, racing.PublicEngineEvent{Phase: "start", Type: "start_delay", HorseID: e.HorseID})
			}
			tc.edit(&c)
			start := racingNarrationBlocks(c)[0]
			if !strings.Contains(start, "確認できません") || strings.Contains(start, "スタート") {
				t.Fatal(start)
			}
			if c.Result.RaceID != "" && c.Result.RaceID != c.ID {
				if strings.Contains(start, "出遅れ") {
					t.Fatal("used delays from another race:", start)
				}
			} else if c.Result.Events != nil && !strings.Contains(start, "2番二号馬が出遅れました。") {
				t.Fatal("confirmed delay lost:", start)
			}
		})
	}
}

func TestNarrationEmptyStages(t *testing.T) {
	for pace, want := range map[string]string{"": "", "unknown": "", "slow": "スローペース", "middle": "平均ペース", "high": "ハイペース"} {
		card := narrationStartCard(5)
		card.Result.Pace = pace
		stages := racingNarrationStages(card)
		if len(stages) != 6 || !strings.HasSuffix(stages[0], "各馬揃ったスタートです！") ||
			stages[0] != stages[1] || stages[2] != stages[3] || stages[3] != stages[4] ||
			!strings.HasPrefix(stages[5], stages[4]+"\n\n**確定着順**") || strings.Contains(stages[5], "公開イベント") {
			t.Fatal(stages)
		}
		if want == "" && stages[2] != stages[1] || want != "" && (strings.Contains(stages[1], want) || !strings.Contains(stages[2], "**中盤**") || !strings.Contains(stages[2], want)) {
			t.Fatalf("pace %q: %v", pace, stages)
		}
	}
	card := racingRaceCard()
	if len(racingNarrationStages(card)) != 0 || !strings.Contains(racingNarrationPages(card)[0], "未確定") {
		t.Fatal("unconfirmed race was narrated")
	}
	card.State, card.Cancelled = usecase.Refunded, true
	if got := racingNarrationStages(card); len(got) != 1 || strings.Contains(got[0], "**発走**") || !strings.Contains(got[0], "中止") {
		t.Fatal(got)
	}
}
