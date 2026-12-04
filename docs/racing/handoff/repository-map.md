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
