# 競馬の実装箇所

| 対象 | 主な場所 |
| --- | --- |
| マスター・番組・条件・エンジン | `domain/racing/{master,schedule,condition,engine}.go` |
| P3純粋計算 | `domain/racing/odds.go`、`domain/fgb/finance.go` |
| 競走・券・口座の取引 | `usecase/racing_finance*.go` |
| 永続化・監査・統合テスト | `db/schema.sql`、`infrastructure/racing_finance*.go` |
| 管理と検証のCLI | `cmd/racing/finance.go`、`cmd/racing-p3-sim/` |
| Discord UIとrole・実況adapter | `interfaces/racing_*.go`、`config/racing_discord.go`、`cmd/server/main.go` |
| 競走統計・本人履歴・管理集計 | `usecase/racing_read.go`、`usecase/racing_stats.go`、`usecase/racing_trial.go`、`infrastructure/racing_read.go`、`cmd/racing/trial.go` |
| P3.1追跡資料 | [結果・再現手順](../validation/p031-odds-calibration.md) |
| 採用状態と検証 | [status](status.md)、[decisions](decisions.md)、[P3検証](../validation/p03-economy.md) |

| P5の対象 | 主な場所 |
| --- | --- |
| 管理境界・復旧状態機械・実出走による次週確定 | `usecase/racing_operations.go`、`infrastructure/racing_operations.go` |
| 配送・リースと再送 | `interfaces/racing_delivery.go`、`usecase/racing_delivery.go`、`infrastructure/racing_delivery*.go` |
| 起動・タイマー・管理CLI | `cmd/server/racing.go`、`config/racing_operations.go`、`interfaces/racing_timer.go`、`cmd/racing/operations.go` |
| 実DBの連続運用・障害試験 | `infrastructure/racing_p5_integration_test.go`、`infrastructure/racing_delivery_test.go`、[検証結果](../validation/p05-integration.md) |

## R01/R02の主な入口

- 管理設定・境界・許可・障害ラッチは `infrastructure/racing_management.go` と `infrastructure/racing_operations.go`。通常のワーカーとDiscordの結線は `cmd/server/racing.go`。
- 管理コマンドと確認は `interfaces/racing_admin.go`、永続ジョブは `usecase/racing_admin_jobs.go` と `infrastructure/racing_admin_jobs.go`。
- 本人限定の馬券導線は `interfaces/racing_bet_flow.go`、永続確認は `interfaces/racing_prompt_db.go`。公開配送と週報ページは `interfaces/racing_delivery.go` と `infrastructure/racing_delivery_pages.go`。
