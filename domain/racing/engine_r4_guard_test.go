//go:build !racing_r4

package racing

import "testing"

// R1だけのブランチでも通常の試験を妨げず、未実行を成功扱いにしない。
func TestR4Integration(t *testing.T) {
	t.Skip("R4は隔離検証専用。#170・#171の両方を含むツリーで python3 scripts/racing-r4.py screen tmp/r4 を実行")
}
