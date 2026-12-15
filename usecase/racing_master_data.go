package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

func masterChangeDigest(v any) string {
	b, _ := json.Marshal(v) // 確認対象の整数・文字列・真偽値だけを対象とする。
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// 既存マスターの採用と通常起動の両方で同じ移行契約を使う。
func prepareRacingMasterData(ctx context.Context, store any) error {
	if r, ok := store.(interface{ PrepareRacingMasterData(context.Context) error }); ok {
		return r.PrepareRacingMasterData(ctx)
	}
	return nil
}
