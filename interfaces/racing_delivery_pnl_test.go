package interfaces

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestRacingPNLPagesKeepAllBuyersAndRaceID(t *testing.T) {
	lines := make([]string, 160)
	for i := range lines {
		lines[i] = fmt.Sprintf("参加者%03d 🐎　%+d F$", i, i-80)
	}
	pages := racingPNLPages("2026-12-07/01", len(lines), len(lines), lines)
	if len(pages) < 2 {
		t.Fatal("expected multiple pages")
	}
	for i, page := range pages {
		if len(utf16.Encode([]rune(page))) > 1990 {
			t.Fatalf("page %d is too long", i+1)
		}
		if !strings.Contains(page, "2026-12-07/01") || !strings.Contains(page, fmt.Sprintf("%d/%d", i+1, len(pages))) {
			t.Fatalf("page label missing: %q", page)
		}
	}
	joined := strings.Join(pages, "\n")
	for _, line := range lines {
		if strings.Count(joined, line) != 1 {
			t.Fatalf("line missing or duplicated: %q", line)
		}
	}
}
