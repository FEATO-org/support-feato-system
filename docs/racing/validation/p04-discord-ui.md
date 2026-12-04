# P4 Discord UI・実況・統計の検証

基点 `5cb5e4886770c91f00db491e8206107b1621fb71` はP3 PR #44のheadとツリー一致。入力版はmaster2/schedule3/condition1/engine1/config2/odds1。P3.1は開発15×520週、独立8×520週、経済3マスター各100人×520週の既存検証を再利用した。競走・確率・金融演算を再較正していないため、大規模試験は再実行しない。[P3.1検証](p031-odds-calibration.md)・[係数と再現手順](p031-replay/README.md)

## 試験運用の既知リスク

| 固定戦略（P3.1、オッズ1） | 開発 | 独立 | 3マスター経済 |
| --- | ---: | ---: | ---: |
| 無作為ROI | 69.05% | 70.43% | 70.25%（無作為50） |
| 人気ROI | 133.66% | 126.80% | 127.22%（人気50） |
| DIV.1のD1最上位人気 | — | — | 154.59% |

F$試験運用での現行算出継続は条件付き採用。経済品質の合格判定は保留。上記は試験条件の戦略成績。実際の購入は `racing trial-report` で区別して観測する。期間内の精算済み競走、頭数、DIV、実距離、オッズ版、人気順位、倍率帯、所属・格上の成立券を集計する。分母ゼロはJSONで `null`。公開週報には管理用分布を出さない。

## 実行済みのローカル検証

Go 1.27.4 darwin/arm64。既存・新規のコマンド、チャネル境界、ボタンの本人・期限・並行クリック、永続冪等ID、公開／ephemeral、空状態、SDKへ渡すメンション制限をfakeで検証した。実況はfake clockで通常・グレード、イベントと着順、レート制限、削除時の再送契約を確認した。DB試験でP3の購入・改券・取消・締切・精算、確定状態の読み戻し、公開同意の撤回と再参加を確認した。ロール障害で離脱結果が変わらないことをfakeで検証した。

```sh
go test -mod=readonly -count=1 ./...
go vet -mod=readonly ./...
go build -mod=readonly ./...
go test -race -mod=readonly -count=1 ./domain/fgb ./domain/racing ./usecase ./interfaces ./infrastructure
```

隔離MariaDB 11.2.2、mysqldef 0.17.11。P3からの差分は公開同意テーブル1個と索引3個。適用後の `mysqldef --dry-run` は差分ゼロ。旧マスター・番組のSHA-256は移行前後で一致した。DB試験は専用の空スキーマを各 `SFS_RACING_P4_TEST_DSN`、`SFS_RACING_FINANCE_TEST_DSN`、`SFS_RACING_TEST_DSN`、`SFS_RACING_V9_TEST_DSN` に指定する。管理JSONの分母、期間境界、未精算・返還・改券の除外、ROIの各定義、版混在、訂正と融資・返済を手計算fixtureで確認した。隔離fixtureの `racing trial-report -week 2026-01-05` で成立1競走・成立購入1件・初回付与合計2000 F$と個人ID非出力を確認し、データ投入後のDDL再適用も差分ゼロだった。P3.1再現パッチは指定headからの隔離アーカイブに適用できることを確認した。

実Discordのコマンド登録・投稿・ロール操作、運用規模のDB負荷、複数レプリカをまたぐ通知復旧は未検証。P5で定時実行と障害復旧の契約を接続する。[P4引き継ぎ](../handoff/p04.md)
