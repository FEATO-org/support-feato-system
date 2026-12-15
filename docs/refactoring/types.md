# 型・インターフェースの利用索引

[目標構成](architecture.md) / [調査条件](baseline.md)

基準 SHA の Go 型情報（`go/types.Info.Uses` の TypeName）をパッケージ・型ごとに集約。公開型 217 件と非公開の名前付き interface、生成公開型 38 件を収録。本体の名前付き interface は公開・非公開あわせて 44 件。`I` は interface、宣言位置は各節のリンク先。匿名ポートは宣言側の型名を持たないので件数に含めない。

表は「その型名を直接書いた」利用パッケージ。同じパッケージは「内」。レシーバー、宣言中の参照、型検査用の代入も数える。型推論だけで値を扱う箇所や暗黙の interface 実装は含まない。テスト列の空欄は未検証の断定ではない。

略記：`uc`=usecase、`if`=interfaces、`infra`=infrastructure、`model/repo/race/fgb`=domain の model/repository/racing/fgb、`sqlc`=db/sqlc、`枠`=docs/racing/validation/wakuren。各コマンドは cmd/ を省略。

## config

| 宣言ファイル | 型名 | 本体からの参照 | テストからの参照 |
| --- | --- | --- | --- |
| [discord.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/config/discord.go#L7) | `DiscordConfig` | if・内 | — |
| [p2p_earthquake.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/config/p2p_earthquake.go#L10) | `P2PEarthquake` | if・内 | if |
| [racing_operations.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/config/racing_operations.go#L7) | `RacingOperationsConfig` | racing・server・内 | — |

## domain/racing

| 宣言ファイル | 型名 | 本体からの参照 | テストからの参照 |
| --- | --- | --- | --- |
| [catalog.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/catalog.go#L4) | `Trait` | 内 | — |
| [condition.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/condition.go#L13) | `Condition`、`RestInterval`、`ConditionSnapshot` | uc・内 | 内 |
| [condition.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/condition.go#L162) | `PublicCondition` | 内 | — |
| [engine.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/engine.go#L15) | `EngineInput` | infra・uc・内 | infra・uc・内 |
| [engine.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/engine.go#L24) | `EngineEntry`、`EngineResult` | uc・内 | infra・uc・内 |
| [engine.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/engine.go#L39) | `EnginePhase` | uc・内 | uc |
| [engine.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/engine.go#L43) | `EngineHorseState` | uc・内 | uc・内 |
| [engine.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/engine.go#L49) | `EngineEvent` | 内 | — |
| [engine.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/engine.go#L55) | `EngineFinish` | 内 | if・infra・uc |
| [engine.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/engine.go#L64) | `PublicEngineResult` | uc・内 | if |
| [engine.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/engine.go#L70) | `PublicEngineEvent` | 内 | if |
| [master.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/master.go#L19) | `Master` | infra・repo・uc・内 | uc・内 |
| [master.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/master.go#L27) | `Horse` | uc・内 | infra・uc・内 |
| [master.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/master.go#L43) | `Trainer` | uc・内 | 内 |
| [master.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/master.go#L50) | `Course` | uc・内 | uc・内 |
| [odds.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/odds.go#L14) | `OddsSnapshot` | infra・uc・内 | infra・uc・内 |
| [odds.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/odds.go#L21) | `OddsEntry` | uc・内 | infra・uc・内・枠 |
| [odds.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/odds.go#L29) | `PublicOddsSnapshot`、`PublicOddsEntry` | 内 | — |
| [schedule.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/schedule.go#L14) | `Schedule` | infra・racing・repo・uc・内 | infra・uc・内 |
| [schedule.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/schedule.go#L22) | `Race` | uc・内 | infra・uc・内 |
| [schedule.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/schedule.go#L39) | `Entry` | uc・内 | uc・内 |
| [schedule_trace.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/schedule_trace.go#L5) | `ScheduleSearchTrace` | uc・内 | 内 |
| [schedule_trace.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/schedule_trace.go#L24) | `ScheduleCandidatePool` | 内 | — |
| [standard_certified.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/standard_certified.go#L21) | `StandardProfile` | infra・racing・内 | 内 |
| [standard_certified.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/standard_certified.go#L23) | `OriginalWinPrice`、`CertifiedOutcome`、`StandardCertificate`、`StandardProfileSpec` | 内 | — |
| [standard_certified.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/standard_certified.go#L28) | `StandardUnavailable` | 内 | if |
| [standard_rank.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/standard_rank.go#L12) | `RankOutcome` | 内 | 内・枠 |
| [standard_rank.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/standard_rank.go#L17) | `RankDistribution` | uc・内 | — |
| [standard_release.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/standard_release.go#L3) | `StandardProfileState` | 内 | — |
| [standard_release.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/standard_release.go#L13) | `StandardRelease` | infra・uc・内 | if・infra・内 |
| [standard_ticket.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/standard_ticket.go#L12) | `StandardKind` | if・infra・racing・uc・内 | infra・内 |
| [standard_ticket.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/standard_ticket.go#L33) | `StandardSales` | infra・uc・内 | if・infra・uc・内 |
| [standard_ticket.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/standard_ticket.go#L39) | `StandardRule` | uc・内 | if・内 |
| [standard_ticket.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/standard_ticket.go#L46) | `StandardPrice`、`PublicStandardOdds` | uc・内 | if |
| [standard_ticket.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/standard_ticket.go#L61) | `StandardOdds` | 内 | — |

## db/sqlc

| 宣言ファイル | 型名 | 本体からの参照 | テストからの参照 |
| --- | --- | --- | --- |
| [db.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/db.go#L10) | I `DBTX` | 内 | — |
| [db.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/db.go#L21) | `Queries` | infra・内 | — |
| [models.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/models.go#L10) | `FgbAccount`、`FgbLedger`、`FgbRankingConsent`、`FgbReceipt`、`RacingAdminConfirmation`、`RacingAdminJob`、`RacingDeliveryJob`、`RacingDiscordPrompt`、`RacingDmControl`、`RacingDmDeliveryJob`、`RacingDmSetting`、`RacingFinanceRace`、`RacingManagementAudit`、`RacingManagementLock`、`RacingMaster`、`RacingOperation`、`RacingPnlDeliveryPage`、`RacingPnlSetting`、`RacingSchedule`、`RacingSetting`、`RacingStandardProfileApproval`、`RacingStandardSale`、`RacingTicket`、`RacingWeeklyDeliveryPage`、`RacingWeeklyRoleTransition` | — | — |
| [models.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/models.go#L61) | `Guild`、`SystemUser`、`SystemUserGuild`、`Token` | 内 | — |
| [query.sql.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/query.sql.go#L17) | `CreateGuildParams`、`CreateSystemUserGuildParams`、`CreateTokenParams` | infra・内 | — |
| [query.sql.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/query.sql.go#L108) | `DeleteSystemUserGuildParams`、`FindByIDSystemUserGuildParams` | 内 | — |
| [racing.sql.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/racing.sql.go#L15) | `CreateRacingMasterParams`、`CreateRacingScheduleParams` | infra・内 | — |

## domain/fgb

| 宣言ファイル | 型名 | 本体からの参照 | テストからの参照 |
| --- | --- | --- | --- |
| [finance.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/fgb/finance.go#L12) | `Balances` | infra・uc・内 | infra・uc・内 |
| [finance.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/fgb/finance.go#L18) | `Delta` | infra・uc・内 | uc・内 |
| [finance.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/fgb/finance.go#L134) | `Role` | infra・uc・内 | if・内 |

## domain/model

| 宣言ファイル | 型名 | 本体からの参照 | テストからの参照 |
| --- | --- | --- | --- |
| [character.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/model/character.go#L3) | `Character` | if・infra・uc・内 | uc |
| [dice.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/model/dice.go#L5) | `Dice` | if・uc・内 | — |
| [guild.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/model/guild.go#L5) | `Guild` | infra・repo・uc・内 | — |
| [system_user.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/model/system_user.go#L5) | `SystemUser` | infra・repo・uc・内 | — |
| [token.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/model/token.go#L5) | `Token` | infra・repo・内 | — |

## domain/repository

| 宣言ファイル | 型名 | 本体からの参照 | テストからの参照 |
| --- | --- | --- | --- |
| [guild.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/repository/guild.go#L5) | I `GuildRepository` | infra | — |
| [racing.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/repository/racing.go#L20) | I `Racing` | infra・uc | — |
| [system_user.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/repository/system_user.go#L8) | I `SystemUserRepository` | infra・uc | — |
| [token.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/repository/token.go#L5) | I `TokenRepository` | infra | — |

## usecase

| 宣言ファイル | 型名 | 本体からの参照 | テストからの参照 |
| --- | --- | --- | --- |
| [character.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/character.go#L5) | I `CharacterGenerator` | 内 | — |
| [character.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/character.go#L8) | `Character` | if・内 | — |
| [dice.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/dice.go#L12) | `Dice` | if・内 | 内 |
| [eew.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/eew.go#L20) | `EEWEvent` | if・infra・内 | 内 |
| [eew.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/eew.go#L27) | `EEWIssue` | if・内 | 内 |
| [eew.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/eew.go#L28) | `EEWEarthquake`、`EEWHypocenter`、`EEWArea`、`EEW` | if・内 | — |
| [eew.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/eew.go#L38) | `EEWMessageRef` | infra・内 | 内 |
| [eew.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/eew.go#L39) | I `EEWNotifier` | 内 | — |
| [racing.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing.go#L16) | `Racing` | racing・内 | — |
| [racing.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing.go#L20) | `RacingInitialization` | 内 | — |
| [racing_admin_jobs.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_admin_jobs.go#L16) | `RacingAdminJob` | if・infra・内 | if・infra |
| [racing_admin_jobs.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_admin_jobs.go#L23) | I `RacingAdminJobStore`、`RacingAdminJobs` | 内 | — |
| [racing_admin_jobs.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_admin_jobs.go#L152) | `RacingAdminConfirmation` | if・infra | if・infra |
| [racing_course.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_course.go#L12) | `RacingCourse`、`RacingCourseContext` | if・内 | if |
| [racing_delivery.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_delivery.go#L16) | `RacingDeliveryJob` | if・infra・内 | if・infra |
| [racing_delivery.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_delivery.go#L28) | I `RacingDeliveryStore` | if | — |
| [racing_delivery_legacy.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_delivery_legacy.go#L5) | `RacingLegacyResult` | if・infra | if |
| [racing_dm_delivery.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_dm_delivery.go#L3) | `RacingDMJob` | if・infra | if |
| [racing_engine_balance.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_engine_balance.go#L14) | `BalanceCount`、`BalanceTarget`、`BalanceWinner`、`EngineBalanceDiagnostics`、`EngineComparisonContext`、`EngineComparisonActivation` | 内 | — |
| [racing_engine_simulation.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_engine_simulation.go#L15) | `EngineSimulationOptions` | racing-engine-sim・内 | 内 |
| [racing_engine_simulation.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_engine_simulation.go#L24) | `EngineSimulationReport` | racing-engine-sim・内 | — |
| [racing_engine_simulation.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_engine_simulation.go#L33) | `ScheduleSample`、`EngineOutcomeMetrics`、`EngineComparison` | 内 | — |
| [racing_finance.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_finance.go#L20) | `RacingFinance` | if・server・内 | — |
| [racing_finance.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_finance.go#L315) | `FinanceCorrection` | if・racing・内 | infra |
| [racing_finance_race.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_finance_race.go#L14) | `PublicFinanceEntry` | if・内 | if |
| [racing_finance_race.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_finance_race.go#L18) | `PublicFinanceRace` | 内 | if・infra・内 |
| [racing_finance_store.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_finance_store.go#L26) | I `RacingFinanceStore` | 内 | infra |
| [racing_finance_store.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_finance_store.go#L32) | I `RacingFinanceTx`、`FinanceRace`、`FinanceLedgerEntry` | infra・内 | infra・内 |
| [racing_finance_store.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_finance_store.go#L60) | `FinanceAccount` | if・infra・内 | if・infra・内 |
| [racing_finance_store.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_finance_store.go#L74) | `FinanceRaceState` | if・infra・内 | — |
| [racing_finance_store.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_finance_store.go#L95) | `FinanceCondition` | infra・内 | — |
| [racing_finance_store.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_finance_store.go#L117) | `FinanceTicket` | if・infra・内 | if・内 |
| [racing_finance_store.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_finance_store.go#L129) | `FinanceReceipt` | infra・内 | infra |
| [racing_finance_store.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_finance_store.go#L142) | `FinanceAudit` | infra・racing・内 | infra |
| [racing_finance_ticket.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_finance_ticket.go#L17) | `FinanceBet` | if・racing・内 | if・infra |
| [racing_finance_ticket.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_finance_ticket.go#L29) | `FinanceBetReceipt`、`FinanceCancelReceipt` | if・内 | if |
| [racing_management.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_management.go#L10) | `RacingMode`、`RacingActivation` | if・infra・内 | if |
| [racing_management.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_management.go#L21) | `RacingSettings` | if・infra | if・infra |
| [racing_management.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_management.go#L28) | `RacingAdminActor` | if・infra・racing・内 | if・infra |
| [racing_management.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_management.go#L37) | `RacingPermission` | infra・内 | — |
| [racing_operations.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_operations.go#L16) | `RacingOperationsStatus` | infra・racing・内 | 内 |
| [racing_operations.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_operations.go#L34) | I `RacingOperationsStore` | infra・内 | 内 |
| [racing_operations.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_operations.go#L41) | `RacingOperations` | if・server・内 | infra |
| [racing_p3_economy.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_p3_economy.go#L14) | `P3EconomicAgent`、`P3EconomicWeek`、`P3EconomyReport` | 内 | — |
| [racing_p3_simulation.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_p3_simulation.go#L14) | `P3Bin`、`P3Candidate` | 内 | — |
| [racing_p3_simulation.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_p3_simulation.go#L24) | `P3OddsReport` | racing-p3-sim・内 | — |
| [racing_read.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_read.go#L21) | I `RacingReadStore`、`RacingRead` | 内 | — |
| [racing_read.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_read.go#L25) | I `RacingReadSnapshot` | infra・内 | infra・内 |
| [racing_read.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_read.go#L42) | `RacingLedgerRow` | infra・内 | 内 |
| [racing_read.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_read.go#L52) | `RacingPeriod` | infra・racing・内 | if・infra・内 |
| [racing_read.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_read.go#L83) | `PublicRacingCard` | if・内 | if・infra |
| [racing_read.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_read.go#L245) | `RacingBetPreview`、`RacingOwnTicket` | if・内 | if |
| [racing_read.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_read.go#L324) | `RacingOwnLedger`、`RacingPage` | if・内 | — |
| [racing_search_metrics.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_search_metrics.go#L10) | `RacingSearchMetrics`、`RacingPoolMetrics`、`RacingSeasonMetrics` | 内 | — |
| [racing_settlement_read.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_settlement_read.go#L12) | `RacingSettlementLedger` | 内 | 内 |
| [racing_settlement_read.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_settlement_read.go#L18) | `RacingSettlementTicket` | infra・内 | 内 |
| [racing_settlement_read.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_settlement_read.go#L25) | `RacingSettlementOwner` | if・内 | if・infra |
| [racing_settlement_read.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_settlement_read.go#L31) | `RacingSettlement` | if・内 | if |
| [racing_simulation.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_simulation.go#L12) | `RacingSimulation`、`RacingMetrics`、`PairMeasures` | 内 | — |
| [racing_standard_admin.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_standard_admin.go#L12) | `StandardAdminPlan` | if・infra | if |
| [racing_standard_calibration.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_standard_calibration.go#L13) | `StandardCalibrationBin`、`StandardCalibrationReport` | 内 | — |
| [racing_standard_candidates.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_standard_candidates.go#L14) | `CandidateBin`、`CandidateReport` | 内 | — |
| [racing_standard_dataset.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_standard_dataset.go#L18) | `StandardDatasetHeader`、`StandardDatasetRace` | 内 | 内 |
| [racing_standard_dataset.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_standard_dataset.go#L41) | `StandardDatasetSummary` | 内 | — |
| [racing_standard_economy.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_standard_economy.go#L14) | `StandardEconomicAgent`、`StandardEconomicScenario`、`StandardEconomicReport` | 内 | — |
| [racing_standard_structure.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_standard_structure.go#L11) | `StandardStructureCount`、`StandardStructureReport`、`StandardMixedStructure` | 内 | — |
| [racing_stats.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_stats.go#L18) | `RacingPerformance`、`RacingProfile`、`RacingRank` | if・内 | — |
| [racing_stats.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_stats.go#L43) | `RacingStart`、`RacingWeeklyGrade`、`RacingWeeklySchedule`、`RacingBankDelta` | 内 | — |
| [racing_stats.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_stats.go#L187) | `RacingTotals` | 内 | 内 |
| [racing_stats.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_stats.go#L285) | `RacingWeekly` | if・内 | if・infra |
| [racing_stats.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_stats.go#L302) | `RacingWeeklyRoleTransition` | infra・内 | if |
| [racing_ticket_management.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_ticket_management.go#L11) | `RacingTicketManagement` | if・内 | if |
| [racing_trial.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_trial.go#L17) | `RacingTrial`、`TrialParticipation`、`TrialQuantiles` | 内 | — |
| [racing_v9_simulation.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_v9_simulation.go#L13) | `V9Profile`、`V9MasterMetrics`、`V9HorseSeason`、`V9Year`、`V9Upset`、`V9ChallengeMetrics` | 内 | — |
| [racing_v9_simulation.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_v9_simulation.go#L106) | `V9Season` | racing-v9-sim・内 | — |
| [system_user.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/system_user.go#L9) | `SystemUser` | if・内 | — |

## infrastructure

| 宣言ファイル | 型名 | 本体からの参照 | テストからの参照 |
| --- | --- | --- | --- |
| [character.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/character.go#L10) | `CharacterGenerator` | 内 | — |
| [discord_eew.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/discord_eew.go#L13) | I `EEWSender`、`EEWDiscordNotifier` | 内 | — |
| [guild.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/guild.go#L12) | `GuildRepository` | 内 | — |
| [oauth2.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/oauth2.go#L11) | I `Oauth2Interfaces` | 内 | — |
| [racing.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing.go#L20) | `RacingRepository` | 内 | — |
| [racing_admin_jobs.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_admin_jobs.go#L15) | `RacingAdminJobRepository` | 内 | — |
| [racing_delivery.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery.go#L14) | `RacingDeliveryRepository` | 内 | 内 |
| [racing_delivery_diagnostics.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_diagnostics.go#L11) | `RacingDeliverySummary`、`RacingNoticeDiagnostic` | 内 | — |
| [racing_delivery_diagnostics.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_diagnostics.go#L18) | `RacingDeliveryDiagnostic` | racing・内 | — |
| [racing_delivery_legacy.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_legacy.go#L56) | I `legacyCandidateQuery` | 内 | — |
| [racing_delivery_race.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_race.go#L14) | I `racingDeliveryQuery` | 内 | — |
| [racing_finance.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L17) | `RacingFinanceRepository` | server・内 | 内 |
| [racing_finance.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L181) | I `financeScanner` | 内 | — |
| [racing_management.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_management.go#L20) | I `racingSettingsReader` | 内 | — |
| [racing_read.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_read.go#L13) | `RacingReadRepository` | 内 | — |
| [racing_standard_sales.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_standard_sales.go#L13) | `StandardSaleChange`、`StandardProfileApproval` | racing・内 | 内 |
| [system_user.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/system_user.go#L13) | `SystemUserRepository` | 内 | — |
| [token.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/token.go#L12) | `TokenRepository` | 内 | — |

## interfaces

| 宣言ファイル | 型名 | 本体からの参照 | テストからの参照 |
| --- | --- | --- | --- |
| [discord.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/discord.go#L11) | I `DiscordInterfaces` | 内 | — |
| [discord_command.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/discord_command.go#L13) | I `DiscordCommandInterfaces` | 内 | — |
| [p2p_earthquake.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/p2p_earthquake.go#L14) | I `P2PEarthquakeInterfaces` | 内 | — |
| [racing_admin.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_admin.go#L17) | I `RacingAdminStore`、I `racingAdminQueue`、I `racingAdminJobReader`、`RacingAdminValidateSettings`、I `racingAdminConfirmations`、I `standardAdminStore` | 内 | — |
| [racing_admin.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_admin.go#L51) | `RacingAdminDiscord` | 内 | 内 |
| [racing_bet_flow.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_bet_flow.go#L18) | I `racingModalClient` | 内 | — |
| [racing_course.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_course.go#L28) | I `racingCourseReader` | 内 | — |
| [racing_delivery.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_delivery.go#L20) | I `racingDeliveryReader` | 内 | — |
| [racing_delivery.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_delivery.go#L26) | `RacingDeliveryWorker` | server・内 | infra・内 |
| [racing_delivery_legacy.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_delivery_legacy.go#L13) | `RacingLegacyResultWorker` | server・内 | infra・内 |
| [racing_discord.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_discord.go#L19) | I `racingDiscordReader`、I `racingDiscordFinance` | 内 | 内 |
| [racing_discord.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_discord.go#L43) | I `RacingInteractionClient`、I `RacingCommandRegistrar`、I `racingPromptRepository` | 内 | — |
| [racing_discord.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_discord.go#L52) | `RacingDiscord` | server・内 | 内 |
| [racing_discord.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_discord.go#L110) | `RacingDiscordSession` | server・内 | infra・内 |
| [racing_dm_delivery.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_dm_delivery.go#L16) | I `RacingDMStore`、I `RacingDMClient` | 内 | — |
| [racing_dm_delivery.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_dm_delivery.go#L31) | `RacingDMWorker` | server・内 | 内 |
| [racing_narration.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_narration.go#L22) | I `RacingNarrationClient`、I `racingNarrationReader` | 内 | — |
| [racing_narration.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_narration.go#L31) | `RacingNarrationProgress`、`RacingNarrator` | 内 | 内 |
| [racing_roles.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_roles.go#L23) | I `RacingRoleClient`、I `racingAccountReader` | 内 | — |
| [racing_roles.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_roles.go#L34) | `RacingRoleSync` | server・内 | 内 |
| [racing_standard_editor.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_standard_editor.go#L23) | I `racingUpdateClient` | 内 | — |
| [racing_standard_flow.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_standard_flow.go#L16) | I `racingManagementReader`、I `racingStandardFinance` | 内 | — |
| [racing_timer.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_timer.go#L11) | `RacingTimer` | server・内 | 内 |

## テストの所在と確認先

| package | 本体行 | テスト行 | テストファイル（.go を省略） |
| --- | ---: | ---: | --- |
| cmd/migration | 484 | 124 | `main_test`、`racing_staged_test` |
| cmd/racing | 507 | 69 | `database_test` |
| cmd/racing-engine-sim | 73 | 0 | — |
| cmd/racing-p3-sim | 80 | 0 | — |
| cmd/racing-standard-sim | 114 | 0 | — |
| cmd/racing-v9-sim | 88 | 0 | — |
| cmd/server | 400 | 42 | `racing_test` |
| config | 182 | 250 | `database_password_test`、`database_test`、`oauth2_test`、`racing_operations_test` |
| db/sqlc | 802 | 0 | — |
| docs/racing/validation/wakuren | 0 | 208 | `wakuren_test` |
| domain/fgb | 177 | 206 | `finance_test` |
| domain/model | 173 | 0 | — |
| domain/racing | 4,451 | 2,464 | `condition_test`、`engine_test`、`engine_traits_test`、`engine_version_test`、`master_test`、`odds_test`、`p02_contract_test`、`schedule_test`、`schedule_version_test`、`standard_certified_test`、`standard_release_test`、`standard_ticket_test`、`v9_test` |
| domain/repository | 51 | 0 | — |
| infrastructure | 4,352 | 3,347 | `racing_admin_jobs_integration_test`、`racing_course_integration_test`、`racing_delivery_diagnostics_integration_test`、`racing_delivery_legacy_integration_test`、`racing_delivery_lifecycle_integration_test`、`racing_delivery_pnl_test`、`racing_delivery_test`、`racing_dm_delivery_test`、`racing_finance_test`、`racing_p5_integration_test`、`racing_r01_integration_test`、`racing_read_test`、`racing_standard_integration_test`、`racing_standard_sales_integration_test`、`racing_test` |
| interfaces | 6,107 | 3,221 | `p2p_earthquake_test`、`racing_admin_test`、`racing_admin_validate_test`、`racing_confirmation_test`、`racing_course_test`、`racing_delivery_legacy_evidence_test`、`racing_delivery_legacy_test`、`racing_delivery_permissions_test`、`racing_delivery_pnl_test`、`racing_delivery_test`、`racing_discord_test`、`racing_dm_delivery_test`、`racing_narration_text_test`、`racing_prompt_db_test`、`racing_roles_test`、`racing_standard_editor_test`、`racing_standard_flow_test`、`racing_timer_test` |
| usecase | 8,135 | 1,356 | `character_test`、`dice_test`、`eew_test`、`racing_course_test`、`racing_engine_balance_test`、`racing_engine_simulation_test`、`racing_management_test`、`racing_operations_test`、`racing_p3_simulation_test`、`racing_r01_simulation_test`、`racing_settlement_read_test`、`racing_simulation_test`、`racing_standard_dataset_test`、`racing_standard_stats_test`、`racing_standard_structure_test`、`racing_trial_test`、`racing_v9_simulation_test`、`racing_weekly_rank_test` |
| utility | 16 | 0 | — |
