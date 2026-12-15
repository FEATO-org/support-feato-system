package usecase

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func appliedTipRules() RacingTipRules {
	return RacingTipRules{Master: "2", Schedule: "4", Engine: "1", Config: "2", Entries: 4, Conditions: []string{"1", "1", "1", "1"}, Odds: "3", WinModel: "safe-win-1"}
}

func TestRacingTipsCatalogMatchesApprovedText(t *testing.T) {
	total, tips, err := RacingTipCatalog(appliedTipRules())
	if err != nil || total != 52 || len(tips) != 52 {
		t.Fatalf("catalog: %d/%d %v", len(tips), total, err)
	}
	digest := sha256.New()
	for i, tip := range tips {
		if tip.Number != i+1 || tip.Version != 1 || !tip.Enabled || !tip.Message().Valid(i+1) {
			t.Fatalf("tip %d: %+v", i+1, tip)
		}
		fmt.Fprintf(digest, "%d\n%s\n%s\n%s\n", tip.Number, tip.Category, tip.Title, tip.Body)
	}
	// Issue #109 掲載の番号・カテゴリ・タイトル・本文を順番に照合する。
	if fmt.Sprintf("%x", digest.Sum(nil)) != "92df6a54fdd288f7b25d2ea4de3fdbb5a81f241a80f6fe670dfdb7b8dfea35e9" {
		t.Fatal("初版原稿との差異があります。本文の変更には版更新と再レビューが必要です")
	}
	for _, test := range []struct {
		name string
		edit func(*RacingTip)
	}{
		{"duplicate", func(v *RacingTip) { v.Number = 1 }},
		{"gap", func(v *RacingTip) { v.Number = 3 }},
		{"zero", func(v *RacingTip) { v.Number = 0 }},
		{"version", func(v *RacingTip) { v.Version = 0 }},
		{"missing category", func(v *RacingTip) { v.Category = "" }},
		{"missing rules", func(v *RacingTip) { v.Requires = nil }},
		{"unknown rule", func(v *RacingTip) { v.Requires = []string{"unapproved"} }},
		{"title UTF16", func(v *RacingTip) { v.Title = strings.Repeat("🏇", 129) }},
		{"body UTF16", func(v *RacingTip) { v.Body = strings.Repeat("馬", 4097) }},
		{"mention", func(v *RacingTip) { v.Body = "@everyone" }},
	} {
		v := slices.Clone(tips[:2])
		test.edit(&v[1])
		if validateRacingTips(v, nil) == nil {
			t.Error(test.name)
		}
	}
	retired := map[int]bool{2: true}
	if validateRacingTips(tips, retired) == nil || validateRacingTips([]RacingTip{tips[0], tips[2]}, retired) != nil || validateRacingTips(nil, nil) != nil {
		t.Fatal("permanent vacancy contract")
	}
	if got := (RacingTip{Number: 1000}).Message().Header; got != "🏇 SFS Racing Tips No.1000" {
		t.Fatal(got)
	}
}

func TestRacingTipAppliedVersions(t *testing.T) {
	for _, tc := range []struct {
		edit func(*RacingTipRules)
		want int
	}{
		{func(r *RacingTipRules) { r.Master = "3" }, 0},
		{func(r *RacingTipRules) { r.Schedule = "" }, 0},
		{func(r *RacingTipRules) { r.Engine = "2" }, 3},
		{func(r *RacingTipRules) { r.Config = "unknown" }, 3},
		{func(r *RacingTipRules) { r.Conditions[3] = "unknown" }, 39},
		{func(r *RacingTipRules) { r.Conditions = nil }, 39},
		{func(r *RacingTipRules) { r.WinModel = "unknown" }, 48},
		{func(r *RacingTipRules) { r.Odds = "1"; r.WinModel = "" }, 52},
		{func(r *RacingTipRules) { r.Odds = "2"; r.WinModel = "1" }, 52},
	} {
		r := appliedTipRules()
		tc.edit(&r)
		if n, active, err := RacingTipCatalog(r); err != nil || n != 52 || len(active) != tc.want {
			t.Errorf("rules %+v got %d/%d want %d: %v", r, len(active), n, tc.want, err)
		}
	}
}

func TestRacingTipJSTAndModeBoundary(t *testing.T) {
	midnight := time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC)
	slot := RacingTipSlot(midnight)
	if slot.Hour() != 9 || RacingTipKey(slot) != "tips:2027-01-01" || RacingTipKey(RacingTipSlot(midnight.Add(-1))) != "tips:2026-12-31" {
		t.Fatal(slot)
	}
	mode := RacingTipSettings{Mode: TipsOff, Cycle: 3}.Set(TipsSequential, slot.Add(-time.Second))
	mode = mode.Set(TipsRandom, slot)
	if mode.At(slot) != TipsSequential || mode.At(slot.Add(24*time.Hour)) != TipsRandom {
		t.Fatal("switch changed today's delayed choice")
	}
	mode = mode.Set(TipsOff, slot.Add(time.Minute)).Set(TipsSequential, slot.Add(2*time.Minute))
	if mode.At(slot) != TipsOff || mode.At(slot.Add(24*time.Hour)) != TipsSequential || mode.Cycle != 3 {
		t.Fatal("activation backfilled or reset")
	}
}

func TestRacingTipRotation(t *testing.T) {
	_, tips, _ := RacingTipCatalog(appliedTipRules())
	for _, mode := range []string{TipsSequential, TipsRandom} {
		h := RacingTipHistory{Posted: map[int]bool{}, Held: map[int]bool{}}
		for i := range 3 * len(tips) {
			selected, next := h.Pick(mode, tips)
			if next != (i > 0 && i%len(tips) == 0) || selected.Number < 1 || h.Last == selected.Number {
				t.Fatalf("%s %d: %+v", mode, i, selected)
			}
			if next {
				clear(h.Posted)
			}
			if h.Posted[selected.Number] || mode == TipsSequential && selected.Number != i%len(tips)+1 {
				t.Fatalf("duplicate/order: %s %d", mode, i)
			}
			h.Posted[selected.Number] = true
			h.Last = selected.Number
		}
		h.Last = 1
		if tip, advance := h.Pick(mode, tips[:2]); !advance || tip.Number != 2 {
			t.Fatal("boundary repeated last")
		}
		if tip, advance := h.Pick(mode, tips[:1]); !advance || tip.Number != 1 {
			t.Fatal("one tip catalog")
		}
		if tip, advance := h.Pick(mode, nil); advance || tip.Number != 0 {
			t.Fatal("empty catalog")
		}
		clear(h.Posted)
		h.Held = map[int]bool{1: true, 2: true}
		if tip, advance := h.Pick(mode, tips[:2]); advance || tip.Number != 0 {
			t.Fatal("all held advanced cycle")
		}
		h.Posted[1] = true
		delete(h.Held, 1)
		if tip, advance := h.Pick(mode, tips[:2]); advance || tip.Number != 0 {
			t.Fatal("only held left")
		}
		updated := slices.Clone(tips[:3])
		updated[0].Version++
		if tip, advance := h.Pick(mode, updated); advance || tip.Number != 3 {
			t.Fatal("new candidate or edit")
		}
		h.Posted[3] = true
		delete(h.Held, 2)
		if tip, advance := h.Pick(mode, updated); advance || tip.Number != 2 {
			t.Fatal("absent candidate not restored")
		}
	}
}
