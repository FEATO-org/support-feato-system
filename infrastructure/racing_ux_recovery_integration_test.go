//go:build racing_bot_proof

package infrastructure

import (
	"errors"
	"strings"
	"testing"

	"github.com/FEATO-org/support-feato-system/interfaces"
)

// #173 の Bot ユーザー照合と #154 の Tips が両方ある構成で実行する。
// 先に結果だけを証明し、Tips が未確認のままでも予告が進む逆順を試す。
func TestRacingUXRecoveryMariaDB(t *testing.T) {
	x := newUXDelivery(t, "SFS_RACING_UX_RECOVERY_TEST_DSN")
	ctx := t.Context()
	proof := interfaces.RacingLegacyResultWorker{Store: NewRacingDeliveryRepository(x.db), Reader: x.read, Verifier: x.client}
	result := x.rest.messages["551"]
	result.Author.ID = uxApp
	if race, reason, err := proof.RunOnce(ctx, "999", "123"); race != uxPrevious || reason != "message_mismatch" || !errors.Is(err, interfaces.ErrRacingLegacyResultMismatch) {
		t.Fatal("application identity accepted as Bot", race, reason, err)
	}
	x.job("result:"+uxPrevious+":123", "done", "", "551", 0, false)
	result.Author.ID = uxBot
	verified := x.at(6, 11, 55, 1)
	if race, reason, err := proof.RunOnce(ctx, "999", "123"); race != uxPrevious || reason != "confirmed_at_database_time" || err != nil {
		t.Fatal("legacy proof missing", race, reason, err)
	}
	x.run()
	x.run()
	x.job("result:"+uxPrevious+":123", "done", "", "551", verified.UnixMicro(), false)
	x.job(uxTip, "failed", "uncertain", "", 0, true)
	x.job(uxReminder, "failed", "uncertain", "", 0, true)
	if len(x.rest.posts) != 4 || !strings.Contains(x.rest.messages["554"].Embeds[0].Description, "締切30分前") {
		t.Fatal("reminder blocked or duplicated by pending tip")
	}

	// 二つの送信不明を同じ回で照合。Tips は読取だけ、予告は元の投稿を一度だけ編集する。
	x.at(6, 11, 56, 0)
	x.retry(uxTip, "553")
	x.retry(uxReminder, "554")
	x.run()
	x.run()
	x.job(uxTip, "done", "", "553", x.rest.messages["553"].Timestamp.UnixMicro(), false)
	x.job(uxReminder, "done", "", "554", 0, false)
	x.job("result:"+uxPrevious+":123", "done", "", "551", verified.UnixMicro(), false)
	if len(x.rest.posts) != 4 || len(x.rest.edits) != 1 || x.rest.edits[0] != "554" ||
		p5Count(t, x.db, "SELECT COUNT(*) FROM racing_management_audit WHERE operation='delivery_retry' AND guild_id='999' AND actor_id='991'") != 2 {
		t.Fatal("wrong edit target, duplicate, or lost operator audit")
	}
	x.finish("", "554")
}
