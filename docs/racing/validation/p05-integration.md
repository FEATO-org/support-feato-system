# P5 定時運用・障害復旧の検証

**初期リリース不可。P5はDraftレビュー対象。** 結果固定・金融整合の試験は通過した。実時計の通常の発走遅延では14枠の成立が保たれず、DBとDiscordの障害マトリクスにも未実施の条件がある。

## 検証対象と再現

- 基点は develop `86a8ed2abaa14277d2ffec20cbcc35a6a01204dd`。P4の検証対象 head `6224adf1a4a26b01ff5917d8e2dc9030baa6b2a0` とツリーが同一。P5の検証対象は独立PRの初回head。変更箇所は [repository-map](../handoff/repository-map.md) とPR差分。
- Go 1.27.4 darwin/arm64、MariaDB 11.2.2、mysqldef 0.17.11。既存DBとは別の一時コンテナをループバックのみに公開し、試験ごとに空の独立スキーマを用意した。Discordはfake。コンテナに本番情報は渡していない。
- V9 マスター2／番組3／調子1／エンジン1・設定2／オッズ1。継続試験はマスターの種 7301、7302、7303。週・初回番組・競走の決定的シード列は `infrastructure/racing_p5_integration_test.go` を参照。金融DB時刻は同じfixture時計を独立接続から参照した。
- P1.1・P2.2 V9の番組／エンジン、P3.1のオッズ、エンジンと金融の金額演算は既存実装。P5は管理境界・実履歴・時刻と状態を結ぶ。P2.2の版・分母・種・コマンド記録およびP3.1の固定条件比較を再利用した。実発走履歴による編成と定時運用の成立率はP5で別途測定し、既存の大規模試験を再実行しなかった。[P2.2](p022-v9-integration.md)・[P3.1](p031-odds-calibration.md)・[P4](p04-discord-ui.md)

```sh
go test -mod=readonly -count=1 ./...
go vet -mod=readonly ./...
go build -mod=readonly ./...
go test -race -mod=readonly -count=1 ./config ./domain/fgb ./domain/racing ./usecase ./interfaces ./infrastructure ./cmd/racing ./cmd/server
go test -mod=readonly -count=1 -v -run 'TestRacing(P5|Delivery)' ./infrastructure
```

P5の連続試験は `SFS_RACING_P5_TEST_DSN_1`〜`_4`、停止復旧試験は `SFS_RACING_P5_CATCHUP_TEST_DSN` に、DDL適用済みで空の別スキーマを指定する。スキーマ名は `sfs_racing_p5_` で始め、ループバックのIPアドレスを指定する。配送は `SFS_RACING_DELIVERY_TEST_DSN`、従来回帰は `SFS_RACING_FINANCE_TEST_DSN`、`SFS_RACING_P4_TEST_DSN`、`SFS_RACING_TEST_DSN`、`SFS_RACING_V9_TEST_DSN` をそれぞれ独立した試験スキーマに設定する。DSNが未指定なら実DB試験はスキップされる。

## 実測

| 試験 | 結果 |
| --- | --- |
| 新規DDL、P4からの移行、再適用 | 新規適用成功。P4 fixtureの移行差分は2テーブル追加のみ。移行前後のマスター・番組・確定結果・既発券・台帳の読戻しの SHA-256 一致。2種類のスキーマで再適用差分0。移行後CLI auditは2口座・12仕訳、拘束のある券0、残高・拘束・精算の照合差0 |
| 正常対照 | 3マスター×8週×14枠＝336成立、各7口座・1,582仕訳。各競走で2実行者を競合させ、6購入・1変更・1取消。締切後の購入・変更・取消、実出走間隔違反、精算後拘束、台帳照合差は各0件。発走時刻が予定と一致する仮想時計で測定。最終再実行は20.79秒／15.60秒／15.80秒 |
| 精算中断 | マスター7301×8週・112競走。初戦の精算台帳書込を中断してロールバックし、別の実行者が再開。正常対照と112競走の固定入力・保存結果の順序付きSHA-256が一致。最終再実行15.42秒 |
| 2週間停止 | 28枠を中止・返還済み、発券済み券1件を返還、週次2件、過去の日次0件、当日の日次1件。次の競走を発売し、過去枠の実出走は0件、台帳照合差0件。独立接続で締切跨ぎのロック待ちを発生させて購入拒否を確認。最終再実行0.74秒 |
| 配送とロール | 恒常エラー、送信結果不明、429・5xxの分類、既知メッセージIDの再利用、別guild宛拒否をfakeで確認。実DBの独立2接続の同一claimは1件。期限切れ後の旧トークン更新拒否、確認なしの不明送信再送拒否、照合済みIDで再開、別ルートclaim拒否、ロール成功後の連続失敗回数リセットを確認 |
| ローカル品質ゲート | テスト・vet・ビルド・変更関連race detectorは成功。既存HTTP fakeでループバック接続が必要。既存のMariaDB回帰4件も試験用スキーマ付きで成功 |

## 技術的阻害事項

- 番組版3は同じ馬の24時間ちょうどの間隔を許す。実発走が予定より遅れた場合、後続の確定済み枠を保護するため、その前の競走を安全側で中止する。正常対照の枠をSQLで照合すると、24時間後の同時刻に同じ馬を含む枠はマスター順に59、66、70枠、計195/336。これは競合し得る先行枠の数で、実運用の中止率ではない。予定どおりの仮想時計で成立した336枠から、数秒の通常遅延を含む実運用での週14枠成立は結論できない。番組・発走時刻契約への明示的な判断と、実際の運用遅延を含む再試験が必要。
- 全コミット境界の前後中断、応答消失、実DB切断・再接続、デッドロック、実Deployment相当のSwarm負荷は未検証。全ケースの金融操作競合、通知中の権限喪失・削除と最新ロール状態の外部復旧を網羅する試験も未完了。過去週の活動・残高が不明な場合は運用調査が必要。
- DiscordにはDBのリーストークンを検証する機能がない。送信成功直後の障害には手動照合を使う。古いロール操作は一時的な逆行があり得るため、最新DB状態との周期照合で収束させる。大量口座・長期の履歴で配送走査とジョブ遅延は未計測。
- 停止理由は状態・エラー分類とログから照合する。恒常的な金融エラーの理由をジョブ行に保存・停止解除する運用は未実装。Discordの実操作と本番サービス検証は対象外。

24時間後の共有馬を数える照合は正常系の各スキーマで再現できる。発走1秒遅れの発走判定は `TestLateStartChecksAllConfirmedSlotsAndDependencies` で検証した。

```sql
SELECT COUNT(DISTINCT a.id)
FROM racing_finance_races a
JOIN racing_finance_races b ON b.scheduled_us = a.scheduled_us + 86400000000
JOIN JSON_TABLE(a.frozen, '$.Input.Entries[*]'
  COLUMNS(horse INT PATH '$.Horse.ID')) AS ae
JOIN JSON_TABLE(b.frozen, '$.Input.Entries[*]'
  COLUMNS(horse INT PATH '$.Horse.ID')) AS be ON be.horse = ae.horse
WHERE a.state = 'Settled' AND b.state = 'Settled';
```

## 条件付き採用の経済リスク

P3.1結果は無作為ROI 69.05%（開発）／70.43%（独立）、人気ROI 133.66%／126.80%、3マスター経済の人気127.22%、D1重視154.59%。穴馬・格上馬の低回収を含め、F$の閉じたFEATO内試験運用に限った条件付き採用を維持する。経済指標は今回の技術ゲートの失敗理由とは別に評価する。新たなオッズ計算・資産補正は行わず、P3.2と試験レビューを [運用手順](../operations.md) に引き継ぐ。
