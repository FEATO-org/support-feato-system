# 予想Tipsと前競走の公開照合が同時に保留されたとき

**締切30分前の予告は、予想Tipsの照合を待ちません。** `/race-admin delivery` に `tips / failed / uncertain` と `reminder / pending / dependency_wait` が並んだら、予告の待機詳細の「前競走」と「理由」を先に見ます。管理者の応答は本人限定です。

## 確認する順序

1. `previous_result_unproven` なら、該当する前競走の結果が、当時のチャンネルに Bot 本人から最後まで投稿されているかを確認します。`message_verification_needed` は照合候補であって成功ではありません。閲覧・履歴の権限と `legacy_result_proof` の対象競走・結果を[配送の運用手順](../operations.md)で確認します。旧 `done` 行は再送せず、公開時刻を手入力しません。
2. 予想Tipsは[当日の状態と番号](../tips.md)を `/race-admin tips` で確認します。投稿がある場合だけ、`/race-admin delivery-retry` の `job` に `tips:YYYY-MM-DD`（JST）、`message-id` にその投稿の ID を指定します。11:30 以降も既送信分の読取照合は可能です。結果や予告の ID で代用しません。
3. 予告そのものが `failed / uncertain` のときは、元の投稿を特定してから `reminder:競走ID` とその ID を指定します。締切内なら同じ投稿が更新されます。前競走待ちの `pending` を手動再送したり、送信不明のまま「送信なし」を選んだりしません。締切を過ぎた予告は遡って送りません。

同じ `published_us` でも、照合した Tips には元の **Discord 投稿日時**、旧結果には **DB で照合した日時** が入ります。予告は `done`・エラーなし・メッセージ ID・送信不明の解消で確認します。予告の `published_us=0` だけで失敗と判断しません。

## 隔離環境での再現

[予想Tipsの変更 #154](https://github.com/FEATO-org/support-feato-system/pull/154) が必要です。復旧経路の追加試験には [Bot ユーザーによる公開照合 #173](https://github.com/FEATO-org/support-feato-system/pull/173) も必要です。タグ `racing_bot_proof` は試験だけを追加し、実行時の機能や公開範囲を変えません。

MariaDB 13 で[スキーマ](../../../db/schema.sql)を適用した**別々の空 DB**（名前の先頭は `sfs_racing_p5_`）を用意します。各 DSN はループバック TCP（例：`127.0.0.1`）と `parseTime=true&loc=UTC&charset=utf8mb4` を指定します。試験データが残るので毎回新しい DB を使い、本番・共有 DB や Bot の認証情報は使いません。DSN 未設定の試験はスキップされるため、`-v` で個別の `PASS` を確認します。

| 環境変数 | 試験 | 判定 |
| --- | --- | --- |
| `SFS_RACING_UX_TEST_DSN` | `TestRacingUXWaitingMariaDB` | 結果 ID を Tips の照合に流用しても保留のまま。Tips を正しく照合しても前競走の結果は未証明で、予告は締切で失効。 |
| `SFS_RACING_UX_RECOVERY_TEST_DSN` | `TestRacingUXRecoveryMariaDB` | Application ID を著者にした結果は拒否。Bot ユーザーでの照合後、Tips の保留中でも予告を送信。両方の応答喪失から復旧したとき、予告だけ同じ ID を1回編集し、再投稿なし。 |

```sh
# #154 のみなら待機経路を実行
go test -mod=readonly -race -count=1 -v -run '^TestRacingUXWaitingMariaDB$' ./infrastructure

# #154 と #173 の統合後は両方を実行（上と同じ DB は再利用しない）
go test -mod=readonly -race -count=1 -v -tags racing_bot_proof -run '^TestRacingUX.*MariaDB$' ./infrastructure
```

試験では、前日21:00 の結果と21:05 の出走表を模擬 Discord に配送し、本文と ID を残して公開時刻がない旧形式の行を再現します。MariaDB の接続単位の時計で、翌日09:10 の Tips 投稿、11:55 の予告、12:25 のボタンなし締切告知まで進めます。未解決の間も `/race next` と単勝2枚の購入が可能で、12:30 に配送ワーカーを動かさず精算・次戦発売・金融監査が完了することを検証します。配送再開後も本人 DM と競走別収支は初期 OFF のままです。

この試験では実際の Discord 投稿を読み書きしません。過去の未投稿の原因も特定していません。収支公開を事前告知後に有効にした場合の追加待機（最大60秒）は、別の `TestRacingDeliveryLifecycleMariaDB` で検証します。
