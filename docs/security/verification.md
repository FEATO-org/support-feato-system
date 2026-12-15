# セキュリティ回帰の検証記録（#85）

[評価台帳](README.md)と同じ基準版に、この PR のテストを加えて確認しました。合成した利用者・イベント・使い捨て DB のみを使用しています。実 Discord、外部配信、本番の記録・資格情報は使用していません。

## 通常の回帰

Go 1.27.4、sqlc v1.31.1。以下は成功しました。Go の `-race` はデータ競合の検出であり、DB の整合性や外部サービスの動作を単独で証明するものではありません。

```sh
go mod verify
go test -mod=readonly ./...
go vet -mod=readonly ./...
go test -mod=readonly -race ./...
make build.ci
sqlc diff
python3 -B -m unittest discover -s scripts/release
go test -mod=readonly -race -count=10 -run '^TestFGBPrivateViews$' ./interfaces
```

| 目的 | 対応する回帰試験と確認範囲 |
| --- | --- |
| 本人の照会（追加） | [TestFGBPrivateViews](../../interfaces/fgb_privacy_test.go)：`/fgb balance`・`history`・`report` の本人分／全体分／少人数の非開示、読取失敗の6ケースを10回。実ハンドラーと DiscordGo の JSON 変換を経て、照会先、非公開の初回応答・元応答の編集、メンション抑止、内部参照値・ID・エラー原文の非表示を確認。HTTP と読取元は模擬。人数判定そのものは DB 試験と分ける |
| 実行者・権限・入力 | [通常の登録と入力](../../interfaces/discord_command_test.go)、[管理操作の確認時の権限](../../interfaces/racing_admin_test.go)、[本人・場所・期限と確認競合](../../interfaces/racing_discord_test.go)、[導入先変更中の振分け](../../cmd/server/command_interaction_test.go) |
| F$ の境界・同意 | [残高・返済・払戻の境界](../../domain/fgb)、[公開条件の再確認](../../interfaces/racing_standard_notice_test.go)、[週報の表示名・投稿分割](../../interfaces/racing_delivery_test.go) |
| 障害の分離 | [起動・終了](../../cmd/server/lifecycle_test.go)、[同期と再試行](../../cmd/server/command_sync_test.go)、[EEW の続報・重複](../../usecase/eew_test.go)、[通知の取消](../../interfaces/eew_cancellation_test.go) |
| リリース | [リリース処理の Python テスト](../../scripts/release) 60件。実際の予約、署名、公開、配備の試験ではない |

## 使い捨て MariaDB の回帰

MariaDB 13.0.2、ループバック限定、`db/schema.sql` 適用済み。以下の **15 本のトップレベル試験**を個別の試験設定付きで実行し、対象にスキップがないことを確認しました。通常の `go test ./...` だけでは未設定の試験がスキップされます。

| 設定キー | テスト名 | 確認した範囲 |
| --- | --- | --- |
| `PROMPT` | `TestRacingPromptMariaDB`、`TestStandardEditorPromptMariaDB` | 本人確認、別接続間の競合、再照合、編集の世代 |
| `ADMIN` | `TestRacingAdminJobsMariaDB`、`TestRacingAdminDeliveryRetryMariaDB` | ジョブの二重取得防止、管理確認、配送再試行と監査 |
| `FINANCE`、`STANDARD` | `TestRacingFinanceMariaDB`、`TestStandardRacingSettlementMariaDB` | 固定オッズ、締切境界、同じ操作の再送、並行購入・取消、精算中断と再実行、台帳・拘束・残高の監査 |
| `P4`、`PNL`、`DM` | `TestRacingP4MariaDB`、`TestRacingPNLPagesMariaDB`、`TestRacingDMDeliveryMariaDB` | 週次の本人／全体集計の分離、少人数の非開示、収支ページと本人 DM の保存処理 |
| `SHUTDOWN`、`P5_CATCHUP`、`P5_SUNDAY` | `TestRacingShutdownRecoveryMariaDB`、`TestRacingP5MariaDBCatchup`、`TestRacingP5MariaDBSundayActualStart` | 確定前の中断と再開、停止期間後の処理、日曜の週境界 |
| `P5_TEST_DSN_1`〜`4`（下記の例外） | `TestRacingP5MariaDBContinuous` | 8週・112競走を4条件で実行。同じ初期条件の通常時と精算中断・再開時で固定入力と結果を照合 |
| DB 設定・模擬 Gateway（下記の例外） | `TestDBPasswordMariaDB`、`TestServerSIGTERM` | 環境変数と合成ファイルの2方式。別プロセスのサーバー起動から停止まで6ケース。コマンド同期の維持・開発専用の終了処理を含む |

### 再確認する場合

- テスト DB は本番・共有環境とは分離します。通常のキーは `SFS_RACING_<キー>_TEST_DSN`。空の使い捨て DB をキーごとに分け、DB 名は `sfs_racing_p5_` から、`STANDARD` だけは `sfs_racing_standard_` から始めます。連続試験の4件は `SFS_RACING_P5_TEST_DSN_1` から `SFS_RACING_P5_TEST_DSN_4` まで、それぞれ別の空 DB にします。
- DB 設定とサーバー用には別の使い捨て `sfs` を用意します。[DB 接続設定の試験](../database-connection.md)と[模擬 Gateway での試験](../discord-command-sync.md)を参照し、ローカル専用の合成ファイルと `SFS_COMMAND_TEST_MARIADB=true` を使います。
- 次のコマンドは各試験設定を用意した後に実行します。接続情報をログや PR に書き出しません。成功表示だけでなく、対象の試験名と各サブテストの実行を確認します。再実行時は新しい空 DB を使用します。

```sh
go test -mod=readonly -race -count=1 -v \
  -run '^(TestRacing(Prompt|AdminJobs|AdminDeliveryRetry|Finance|P4|DMDelivery|PNLPages)MariaDB|TestStandard(EditorPrompt|RacingSettlement)MariaDB|TestRacingP5MariaDB(Catchup|SundayActualStart))$' \
  ./interfaces ./infrastructure
go test -mod=readonly -race -count=1 -v \
  -run '^(TestDBPasswordMariaDB|TestServerSIGTERM|TestRacingShutdownRecoveryMariaDB)$' \
  ./infrastructure ./config ./cmd/server
go test -mod=readonly -race -count=1 -timeout=15m -v \
  -run '^TestRacingP5MariaDBContinuous$' ./infrastructure
```

## 今回の検証に含めない項目

以下は**未実施・未確認**です。合成データによる回帰に絞ったため、外部検査・GitHub 設定の確認・正式イメージの評価を行っていません。実行失敗や未確認を「問題なし」とは扱いません。

| 項目 | この評価で確認したもの | 後続の判断 |
| --- | --- | --- |
| Go 標準ライブラリ・直接／間接依存 | `go mod verify` の成功はモジュールの整合性のみ。`govulncheck` は未実施 | 対象 Go 版、影響範囲、修正版と対応期限は未判定。重大な影響は通常の更新順より優先 |
| CodeQL・Action | [定義](../../.github/workflows/codeql.yml)は Go、develop への push、develop / main 向け PR、週次。結果書き込み権限があり、通常の [CI](../../.github/workflows/ci.yml) と異なりタグ参照を含む。実行結果や必須化は未確認 | #67 と調整し、対象言語、権限、固定版と更新責任者、検証の失敗・省略時の扱いを別途確認 |
| 依存・秘密情報の管理 | 組織の機能・権限、Dependabot、依存レビュー、secret scanning、push protection の有効性は未確認。履歴・ログ・成果物・バックアップの内容は検査していない | 管理者が提供範囲と代替運用を判断。設定ファイルの有無だけで有効・無効を断定しない |
| コンテナと配布 | Docker / Swarm での実行、正式 Bot・移行用イメージの OS／Go の検査、SBOM・来歴の検証は未実施。予約の証明はイメージ自体の検査ではない | 両方の digest、ベースの更新方針とサポート期限、署名・来歴、配布時の照合結果を別途確認 |
| 運用環境 | 実効権限、DB TLS、Secret の配布、実際の復元、実 Discord、外部サービスの負荷上限は未確認 | [運用者の判断手順](operations.md)に従い、基盤側の確認と承認を分離する |
