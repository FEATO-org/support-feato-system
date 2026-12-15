# 呼出し位置別 SQL 台帳

[移行判断・例外・試験方法](sql.md) / [計画](plan.md)

基準 SHA に固定したソースの行リンクを現行 SQL の正本とする。表中の表名は `racing_` のみ省略。全 169 実行箇所と `ticketList` に渡す 3 文（Q107〜109）を区別。Q106 は委譲先で二重計上しない。番号はこのスナップショット内だけで有効。

接続：C=専用 Conn、DB=プール、RC=READ COMMITTED、既定=BeginTx の既定、TX=渡された金融/参照 Tx、注入=DB または Tx を受ける reader。+ は FOR UPDATE または管理行 UPSERT。行数は呼出し側が期待する型で、0/1 は QueryRow の未検出を含み、1キーは UPSERT の対象数であって RowsAffected の値ではない。

方針：新=名前付き定義、再=既存再利用、分=固定形に分岐、例=個別例外候補、束=委譲を解消。生成：○=生成可能、型=生成物の interface{} を要確認、時=UTC_TIMESTAMP(6) で拒否、列=列修飾で生成成功、—=対象外。×数は固定形の数。試験記号は [検証表](sql.md) 参照。

## cmd/migration/main.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q001 | [run:166](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/cmd/migration/main.go#L166) | 接続先・DB・版 | C | 1 | 例 | — | M |
| Q002 | [run:172](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/cmd/migration/main.go#L172) | GET_LOCK | C | 1 | 例 | — | M |
| Q003 | [run:177](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/cmd/migration/main.go#L177) | RELEASE_LOCK | C | 制御 | 例 | — | M |
| Q004 | [run:209](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/cmd/migration/main.go#L209) | 承認済み残余 DDL | C | 制御 | 例 | — | M |

## cmd/migration/racing_staged.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q005 | [readRacingState:41](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/cmd/migration/racing_staged.go#L41) | information_schema の移行状態 | C | 1 | 例 | — | M |
| Q006 | [racingFingerprint:205](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/cmd/migration/racing_staged.go#L205) | 段階別の固定 SELECT 群 | C | 0〜N | 例 | — | M |
| Q007 | [racingFingerprint:221](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/cmd/migration/racing_staged.go#L221) | auto_increment 照合 | C | 0/1 | 例 | — | M |
| Q008 | [applyRacingStages:235](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/cmd/migration/racing_staged.go#L235) | 同梱済み段階 SQL | C | 制御 | 例 | — | M |

## infrastructure/racing_admin_delivery.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q009 | [RetryAs:37](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_admin_delivery.go#L37) | SELECT management_audit | TX | 0/1 | 新 | ○ | A |
| Q010 | [RetryAs:49](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_admin_delivery.go#L49) | SELECT delivery_jobs | TX+ | 0/1 | 新 | ○ | A |
| Q011 | [RetryAs:77](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_admin_delivery.go#L77) | UPDATE delivery_jobs | TX | 0/1変更 | 新 | ○ | A |

## infrastructure/racing_admin_jobs.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q012 | [AdminDeliverySummary:46](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_admin_jobs.go#L46) | SELECT dm_delivery_jobs | DB | 0〜N | 新 | ○ | A |
| Q013 | [EnqueueAdminJob:73](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_admin_jobs.go#L73) | INSERT admin_jobs | DB | 1挿入 | 新 | ○ | A |
| Q014 | [EnqueueAdminJob:78](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_admin_jobs.go#L78) | SELECT admin_jobs | DB | 0/1 | 新 | ○ | A |
| Q015 | [ClaimAdminJob:93](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_admin_jobs.go#L93) | SELECT admin_jobs | RC+ | 0/1 | 新 | ○ | A |
| Q016 | [ClaimAdminJob:105](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_admin_jobs.go#L105) | UPDATE admin_jobs | RC | 0/1変更 | 新 | 型 | A |
| Q017 | [FinishAdminJob:119](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_admin_jobs.go#L119) | UPDATE admin_jobs | DB | 1変更必須 | 新 | ○ | A |
| Q018 | [RecentAdminJobs:133](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_admin_jobs.go#L133) | SELECT admin_jobs | DB | 0〜N | 新 | ○ | A |
| Q019 | [AdminJob:152](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_admin_jobs.go#L152) | SELECT admin_jobs | DB | 0/1 | 新 | ○ | A |
| Q020 | [SaveAdminConfirmation:161](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_admin_jobs.go#L161) | DELETE admin_confirmations | DB | 0〜100 | 新 | ○ | A |
| Q021 | [SaveAdminConfirmation:164](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_admin_jobs.go#L164) | INSERT admin_confirmations | DB | 1挿入 | 新 | ○ | A |
| Q022 | [ClaimAdminConfirmation:174](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_admin_jobs.go#L174) | SELECT admin_confirmations | RC+ | 0/1 | 新 | ○ | A |
| Q023 | [ClaimAdminConfirmation:182](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_admin_jobs.go#L182) | UPDATE admin_confirmations | RC | 0/1変更 | 新 | ○ | A |

## infrastructure/racing_delivery.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q024 | [Reconcile:33](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery.go#L33) | IGNORE delivery_jobs+finance_races+operations+settings | RC | 0〜N変更 | 新 | 型 | N |
| Q025 | [Reconcile:45](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery.go#L45) | IGNORE delivery_jobs+finance_races+operations+settings | RC | 0〜N変更 | 新 | ○ | N |
| Q026 | [Reconcile:56](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery.go#L56) | IGNORE delivery_jobs+finance_races+operations+settings | RC | 0〜N変更 | 新 | 型 | N |
| Q027 | [Reconcile:65](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery.go#L65) | IGNORE delivery_jobs+fgb_receipts+operations+settings+schedules | RC | 0〜N変更 | 新 | 型 | N |
| Q028 | [Reconcile:79](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery.go#L79) | UPDATE delivery_jobs+schedules | RC | 0〜N変更 | 新 | ○ | N |
| Q029 | [Reconcile:88](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery.go#L88) | IGNORE delivery_jobs+fgb_accounts+operations | RC | 0〜N変更 | 新 | 型 | N |
| Q030 | [Claim:117](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery.go#L117) | SELECT delivery_jobs+pnl_delivery_pages | RC+ | 0/1 | 新 | 列 | N |
| Q031 | [Claim:157](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery.go#L157) | UPDATE delivery_jobs | RC | 0/1変更 | 新 | ○ | N |
| Q032 | [Claim:165](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery.go#L165) | UPDATE delivery_jobs | RC | 0/1変更 | 新 | ○ | N |
| Q033 | [Checkpoint:180](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery.go#L180) | UPDATE delivery_jobs | DB | 1変更必須 | 新 | 時 | N |
| Q034 | [Finish:225](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery.go#L225) | UPDATE delivery_jobs | 既定 | 1変更必須 | 新 | 型 | N |
| Q035 | [Retry:260](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery.go#L260) | SELECT delivery_jobs | 既定+ | 0/1 | 新 | ○ | N |
| Q036 | [Retry:284](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery.go#L284) | UPDATE delivery_jobs | 既定 | 0/1変更 | 新 | 時 | N |
| Q037 | [ReminderEligible:295](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery.go#L295) | SELECT finance_races+operations+settings | DB | 1 | 新 | 時 | N |
| Q038 | [MessageEligible:311](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery.go#L311) | SELECT settings | DB | 1 | 新 | ○ | N |
| Q039 | [RoleEligible:326](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery.go#L326) | SELECT settings | DB | 1 | 新 | ○ | N |
| Q040 | [CheckDeliveryLease:332](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery.go#L332) | SELECT delivery_jobs | DB | 1 | 新 | 時 | N |

## infrastructure/racing_delivery_diagnostics.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q041 | [Diagnostics:31](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_diagnostics.go#L31) | SELECT delivery_jobs | DB | 0〜N | 新 | 時 | N |
| Q042 | [Diagnostics:51](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_diagnostics.go#L51) | SELECT delivery_jobs | DB | 0〜N | 新 | ○ | N |
| Q043 | [noticeDiagnostics:78](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_diagnostics.go#L78) | SELECT delivery_jobs+finance_races+settings | DB | 0〜N | 新 | ○ | N |

## infrastructure/racing_delivery_legacy.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q044 | [readLegacyResultCandidate:72](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_legacy.go#L72) | SELECT delivery_jobs+finance_races+operations+settings+schedules+master | DB/RC+ | 0/1 | 分 | 時×2 | L |
| Q045 | [ConfirmLegacyResult:109](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_legacy.go#L109) | UPDATE delivery_jobs | RC | 0/1変更 | 新 | 時 | L |

## infrastructure/racing_delivery_pages.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q046 | [WeeklyPage:15](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_pages.go#L15) | SELECT weekly_delivery_pages | DB | 0/1 | 新 | ○ | N |
| Q047 | [PrepareWeeklyPages:34](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_pages.go#L34) | SELECT delivery_jobs | 既定+ | 0/1 | 新 | 時 | N |
| Q048 | [PrepareWeeklyPages:42](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_pages.go#L42) | SELECT weekly_delivery_pages | 既定 | 0/1 | 新 | ○ | N |
| Q049 | [PrepareWeeklyPages:57](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_pages.go#L57) | INSERT weekly_delivery_pages | 既定 | 1挿入 | 新 | ○ | N |
| Q050 | [PrepareWeeklyPages:61](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_pages.go#L61) | INSERT delivery_jobs | 既定 | 1挿入 | 新 | ○ | N |

## infrastructure/racing_delivery_pnl.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q051 | [reconcileRacePNL:13](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_pnl.go#L13) | IGNORE delivery_jobs+finance_races+pnl_settings+settings | RC | 0〜N変更 | 新 | ○ | N |
| Q052 | [racePNLPending:29](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_pnl.go#L29) | SELECT finance_races+pnl_settings+settings+delivery_jobs+pnl_delivery_pages | 注入 | 1 | 新 | ○ | N |
| Q053 | [racePNLEligible:48](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_pnl.go#L48) | SELECT finance_races+pnl_settings+settings+delivery_jobs+pnl_delivery_pages | DB | 1 | 新 | 型 | N |
| Q054 | [racePNLPageReady:67](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_pnl.go#L67) | SELECT pnl_delivery_pages+delivery_jobs | 注入 | 1 | 新 | ○ | N |
| Q055 | [RacePNLPage:76](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_pnl.go#L76) | SELECT pnl_delivery_pages | DB | 0/1 | 新 | ○ | N |
| Q056 | [PrepareRacePNLPages:95](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_pnl.go#L95) | SELECT delivery_jobs | 既定+ | 0/1 | 新 | 時 | N |
| Q057 | [PrepareRacePNLPages:103](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_pnl.go#L103) | SELECT pnl_delivery_pages | 既定 | 0/1 | 新 | ○ | N |
| Q058 | [PrepareRacePNLPages:118](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_pnl.go#L118) | INSERT pnl_delivery_pages | 既定 | 1挿入 | 新 | ○ | N |
| Q059 | [PrepareRacePNLPages:122](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_pnl.go#L122) | INSERT delivery_jobs | 既定 | 1挿入 | 新 | ○ | N |

## infrastructure/racing_delivery_race.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q060 | [racingResultPublication:27](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_race.go#L27) | SELECT delivery_jobs | 注入 | 0/1 | 新 | ○ | N |
| Q061 | [raceNoticeGateDetail:56](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_race.go#L56) | SELECT finance_races+operations+settings | 注入 | 0/1 | 新 | 型 | N |
| Q062 | [raceNoticeGateDetail:94](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_race.go#L94) | SELECT finance_races+operations | 注入 | 0/1 | 新 | ○ | N |
| Q063 | [raceNoticeGateDetail:157](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_race.go#L157) | SELECT delivery_jobs | 注入 | 0/1 | 新 | ○ | N |
| Q064 | [racingUnprovenResultDetail:195](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_race.go#L195) | SELECT delivery_jobs | 注入 | 0/1 | 新 | ○ | N |
| Q065 | [reconcileClose:252](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_race.go#L252) | IGNORE delivery_jobs+finance_races+operations+settings | RC | 0〜N変更 | 新 | ○ | N |
| Q066 | [expireRaceNotices:269](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_race.go#L269) | UPDATE delivery_jobs+finance_races+settings | RC | 0〜N変更 | 新 | ○ | N |

## infrastructure/racing_delivery_transition.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q067 | [SaveWeeklyRoleTransition:12](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_transition.go#L12) | INSERT weekly_role_transitions | TX | 1挿入 | 新 | ○ | F |
| Q068 | [WeeklyRoleTransitions:19](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_transition.go#L19) | SELECT weekly_role_transitions | TX | 0〜N | 新 | ○ | F |
| Q069 | [RacingWeekActivation:37](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_transition.go#L37) | SELECT operations | TX | 0/1 | 新 | ○ | F |

## infrastructure/racing_dm_delivery.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q070 | [ReconcileDM:17](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_dm_delivery.go#L17) | IGNORE dm_control | DB | 0/1変更 | 新 | ○ | D |
| Q071 | [ReconcileDM:20](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_dm_delivery.go#L20) | IGNORE dm_delivery_jobs+finance_races+tickets+dm_settings+fgb_accounts+dm_control+settings+delivery_jobs | DB | 0〜N変更 | 新 | 時 | D |
| Q072 | [ClaimDM:49](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_dm_delivery.go#L49) | SELECT dm_delivery_jobs | RC+ | 0/1 | 新 | ○ | D |
| Q073 | [ClaimDM:59](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_dm_delivery.go#L59) | UPDATE dm_delivery_jobs | RC | 0/1変更 | 新 | ○ | D |
| Q074 | [DMEligible:71](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_dm_delivery.go#L71) | SELECT finance_races+dm_settings+fgb_accounts+dm_control+settings+delivery_jobs | DB | 1 | 新 | ○ | D |
| Q075 | [CheckpointDM:84](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_dm_delivery.go#L84) | UPDATE dm_delivery_jobs | DB | 1変更必須 | 新 | 時 | D |
| Q076 | [FinishDM:106](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_dm_delivery.go#L106) | UPDATE dm_delivery_jobs | DB | 1変更必須 | 新 | 時 | D |

## infrastructure/racing_dm_retry.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q077 | [RetryDMAs:30](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_dm_retry.go#L30) | SELECT management_audit | TX | 0/1 | 新 | ○ | D |
| Q078 | [RetryDMAs:41](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_dm_retry.go#L41) | SELECT dm_delivery_jobs | TX+ | 0/1 | 新 | ○ | D |
| Q079 | [RetryDMAs:60](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_dm_retry.go#L60) | UPDATE dm_delivery_jobs | TX | 0/1変更 | 新 | ○ | D |

## infrastructure/racing_dm_settings.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q080 | [RacingDMSetting:19](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_dm_settings.go#L19) | SELECT dm_settings+fgb_accounts | DB | 1 | 新 | ○ | D |
| Q081 | [SetRacingDMSetting:52](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_dm_settings.go#L52) | SELECT dm_settings | TX+ | 0/1 | 新 | ○ | D |
| Q082 | [SetRacingDMSetting:59](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_dm_settings.go#L59) | UPSERT dm_settings | TX | 1キー | 新 | ○ | D |
| Q083 | [SetRacingDMEnabled:77](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_dm_settings.go#L77) | SELECT management_audit | TX | 0/1 | 新 | ○ | D |
| Q084 | [SetRacingDMEnabled:87](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_dm_settings.go#L87) | SELECT dm_control | TX+ | 0/1 | 新 | ○ | D |
| Q085 | [SetRacingDMEnabled:91](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_dm_settings.go#L91) | UPSERT dm_control | TX | 1キー | 新 | ○ | D |

## infrastructure/racing_finance.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q086 | [racingDatabaseTime:36](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L36) | SELECT DB UTC 時刻（µs） | 注入 | 1 | 新 | 時 | F |
| Q087 | [Transact:59](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L59) | SELECT master | RC+ | 0/1 | 新 | ○ | F |
| Q088 | [Transact:67](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L67) | SAVEPOINT racing_work | RC | 制御 | 例 | — | F |
| Q089 | [Transact:76](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L76) | ROLLBACK TO SAVEPOINT | RC | 制御 | 例 | — | F |
| Q090 | [ticketSchemaReady:89](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L89) | information_schema で契約確認 | RC | 1 | 例 | — | F |
| Q091 | [standardSalesRaw:128](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L128) | SELECT standard_sales | TX | 0/1 | 新 | ○ | F |
| Q092 | [StandardSales:149](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L149) | SELECT standard_profile_approvals+settings | TX | 1 | 新 | ○ | F |
| Q093 | [Master:185](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L185) | SELECT master | TX | 0/1 | 再 | ○ | F |
| Q094 | [Schedule:192](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L192) | SELECT schedules | TX | 0/1 | 新 | ○ | F |
| Q095 | [Account:212](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L212) | SELECT fgb_accounts | TX | 0/1 | 新 | ○ | F |
| Q096 | [Accounts:216](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L216) | SELECT fgb_accounts | TX | 0〜N | 新 | ○ | F |
| Q097 | [JoinedAt:234](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L234) | SELECT fgb_ledger | TX | 0/1 | 新 | ○ | F |
| Q098 | [LastPurchaseAt:244](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L244) | SELECT fgb_ledger | TX | 1 | 新 | 型 | F |
| Q099 | [BalanceAt:250](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L250) | SELECT fgb_ledger | TX | 0/1 | 新 | ○ | F |
| Q100 | [HasFinancialChanges:260](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L260) | SELECT fgb_ledger | TX | 1 | 新 | ○ | F |
| Q101 | [SaveAccount:267](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L267) | UPSERT fgb_accounts | TX | 1キー | 新 | ○ | F |
| Q102 | [Race:314](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L314) | SELECT finance_races | TX | 0/1 | 新 | 型 | F |
| Q103 | [LatestRace:318](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L318) | SELECT finance_races | TX | 0/1 | 新 | 型 | F |
| Q104 | [PreviousStarts:327](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L327) | SELECT finance_races | TX | 0〜N | 新 | ○ | F |
| Q105 | [SaveRace:374](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L374) | UPSERT finance_races | TX | 1キー | 新 | 型 | F |
| Q106 | [ticketList:423](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L423) | Q107〜109 の読取を委譲 | TX | 0〜N | 束 | — | F |
| Q107 | [CurrentTickets:440](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L440) | SELECT tickets | TX | 0〜N | 新 | ○ | F |
| Q108 | [TicketsForRace:444](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L444) | SELECT tickets | TX | 0〜N | 新 | ○ | F |
| Q109 | [RaceTickets:448](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L448) | SELECT tickets | TX | 0〜N | 新 | ○ | F |
| Q110 | [InsertTicket:466](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L466) | INSERT tickets | TX | 1+ID | 新 | ○ | F |
| Q111 | [FinishTicket:477](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L477) | UPDATE tickets | TX | 1変更必須 | 新 | 型 | F |
| Q112 | [Receipt:492](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L492) | SELECT fgb_receipts | TX | 0/1 | 新 | ○ | F |
| Q113 | [InsertReceipt:498](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L498) | INSERT fgb_receipts | TX | 1挿入 | 新 | ○ | F |
| Q114 | [AppendLedger:504](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance.go#L504) | INSERT fgb_ledger | TX | 1挿入 | 新 | ○ | F |

## infrastructure/racing_finance_audit.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q115 | [Audit:30](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance_audit.go#L30) | SELECT fgb_accounts+tickets | TX | 1 | 新 | ○ | F |
| Q116 | [Audit:36](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance_audit.go#L36) | SELECT tickets | TX | 1 | 新 | ○ | F |
| Q117 | [Audit:39](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance_audit.go#L39) | SELECT tickets+finance_races+fgb_ledger | TX | 1 | 新 | ○ | F |
| Q118 | [Audit:57](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance_audit.go#L57) | SELECT tickets+finance_races | TX | 0〜N | 新 | ○ | F |
| Q119 | [Audit:148](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance_audit.go#L148) | SELECT tickets+fgb_ledger | TX | 1 | 新 | ○ | F |
| Q120 | [Audit:161](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance_audit.go#L161) | SELECT fgb_ledger+tickets | TX | 1 | 新 | ○ | F |
| Q121 | [financeJournal:168](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance_audit.go#L168) | SELECT fgb_ledger | TX | 0〜N | 新 | ○ | F |
| Q122 | [ValidateSettlementLedger:201](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance_audit.go#L201) | SELECT tickets+fgb_accounts+fgb_ledger | TX | 1 | 新 | 列 | F |

## infrastructure/racing_management.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q123 | [lockRacingManagement:16](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_management.go#L16) | UPSERT 管理行をロック | RC+ | 1キー | 新 | ○ | O |
| Q124 | [loadRacingSettings:26](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_management.go#L26) | SELECT settings | 注入 | 0/1 | 新 | ○ | O |
| Q125 | [validateAdmin:57](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_management.go#L57) | SELECT management_audit | TX | 0/1 | 新 | ○ | O |
| Q126 | [recordManagement:80](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_management.go#L80) | INSERT management_audit | TX | 1挿入 | 新 | 型 | O |
| Q127 | [SaveRacingSettings:103](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_management.go#L103) | SELECT finance_races | TX | 1 | 新 | ○ | O |
| Q128 | [SaveRacingSettings:112](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_management.go#L112) | UPDATE operations | TX | 0/1変更 | 新 | ○ | O |
| Q129 | [SaveRacingSettings:126](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_management.go#L126) | UPSERT settings | TX | 1キー | 新 | ○ | O |
| Q130 | [boundary:148](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_management.go#L148) | SELECT operations | TX | 0/1 | 新 | 型 | O |
| Q131 | [RacingPermission:169](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_management.go#L169) | SELECT schedules | TX | 1 | 新 | ○ | O |
| Q132 | [SetRacingSuspended:213](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_management.go#L213) | UPDATE operations | TX | 0/1変更 | 新 | ○ | O |
| Q133 | [SetRacingSuspended:219](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_management.go#L219) | UPDATE operations | TX | 0/1変更 | 新 | ○ | O |
| Q134 | [verifyRacingHealth:254](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_management.go#L254) | SELECT finance_races | TX | 1 | 新 | 型 | O |
| Q135 | [verifyRacingHealth:278](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_management.go#L278) | SELECT finance_races+fgb_receipts | TX | 1 | 新 | ○ | O |
| Q136 | [flagRacingFault:329](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_management.go#L329) | UPDATE operations | TX | 0/1変更 | 新 | ○ | O |

## infrastructure/racing_operations.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q137 | [FirstManagedWeek:23](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_operations.go#L23) | SELECT operations | TX | 0/1 | 新 | 型 | O |
| Q138 | [ConfirmRacingActivation:102](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_operations.go#L102) | SELECT finance_races | TX | 1 | 新 | ○ | O |
| Q139 | [ConfirmRacingActivation:112](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_operations.go#L112) | INSERT operations | TX | 1挿入 | 新 | ○ | O |
| Q140 | [activateLegacyFixture:169](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_operations.go#L169) | SELECT finance_races | TX | 0/1 | 新 | ○ | O |
| Q141 | [activateLegacyFixture:179](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_operations.go#L179) | INSERT operations | TX | 1挿入 | 新 | ○ | O |
| Q142 | [ConfirmActualSchedule:368](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_operations.go#L368) | INSERT schedules | TX | 1挿入 | 新 | ○ | O |
| Q143 | [racingSchedulesThrough:379](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_operations.go#L379) | SELECT schedules | TX | 0〜N | 新 | ○ | O |

## infrastructure/racing_pnl_settings.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q144 | [RacingPNLEnabled:14](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_pnl_settings.go#L14) | SELECT pnl_settings | DB | 0/1 | 新 | ○ | N |
| Q145 | [SetRacingPNLEnabled:32](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_pnl_settings.go#L32) | SELECT management_audit | TX | 0/1 | 新 | ○ | N |
| Q146 | [SetRacingPNLEnabled:43](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_pnl_settings.go#L43) | SELECT pnl_settings | TX+ | 0/1 | 新 | ○ | N |
| Q147 | [SetRacingPNLEnabled:50](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_pnl_settings.go#L50) | UPSERT pnl_settings | TX | 1キー | 新 | ○ | N |

## infrastructure/racing_read.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q148 | [SaveRankingConsent:41](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_read.go#L41) | DELETE fgb_ranking_consents | TX | 0/1変更 | 新 | ○ | R |
| Q149 | [SaveRankingConsent:47](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_read.go#L47) | INSERT fgb_ranking_consents | TX | 1挿入 | 新 | ○ | R |
| Q150 | [RankingConsents:56](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_read.go#L56) | SELECT fgb_ranking_consents+fgb_accounts | TX | 0〜N | 新 | ○ | R |
| Q151 | [WalkRaces:92](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_read.go#L92) | SELECT finance_races | TX | 0〜N | 分 | 型×4 | R |
| Q152 | [TicketPage:117](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_read.go#L117) | SELECT tickets | TX | 0〜N | 分 | ○×2 | R |
| Q153 | [WalkSettledTickets:142](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_read.go#L142) | SELECT tickets+finance_races | TX | 0〜N | 分 | ○×8 | R |
| Q154 | [LedgerPage:177](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_read.go#L177) | SELECT fgb_ledger | TX | 0〜N | 分 | ○×2 | R |
| Q155 | [WalkLedger:199](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_read.go#L199) | SELECT fgb_ledger | TX | 0〜N | 分 | ○×8 | R |
| Q156 | [MasterForWeek:219](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_read.go#L219) | SELECT schedules+master | TX | 0/1 | 新 | ○ | R |

## infrastructure/racing_settlement_read.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q157 | [SettlementTickets:14](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_settlement_read.go#L14) | SELECT tickets+fgb_ledger | TX | 0〜N | 新 | 型 | R |

## infrastructure/racing_standard_batch.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q158 | [standardAdminPlan:37](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_standard_batch.go#L37) | SELECT management_audit | TX | 1 | 新 | 型 | S |
| Q159 | [standardAdminPlan:53](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_standard_batch.go#L53) | SELECT standard_profile_approvals | TX | 1 | 新 | ○ | S |
| Q160 | [ApplyStandardAdmin:83](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_standard_batch.go#L83) | SELECT management_audit | TX | 0/1 | 新 | ○ | S |
| Q161 | [ApplyStandardAdmin:99](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_standard_batch.go#L99) | INSERT standard_profile_approvals | TX | 1挿入 | 新 | ○ | S |

## infrastructure/racing_standard_sales.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q162 | [ApproveStandardProfile:41](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_standard_sales.go#L41) | SELECT management_audit | TX | 0/1 | 新 | ○ | S |
| Q163 | [ApproveStandardProfile:51](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_standard_sales.go#L51) | SELECT standard_profile_approvals | TX | 1 | 新 | ○ | S |
| Q164 | [ApproveStandardProfile:58](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_standard_sales.go#L58) | INSERT standard_profile_approvals | TX | 1挿入 | 新 | ○ | S |
| Q165 | [ChangeStandardSale:89](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_standard_sales.go#L89) | SELECT management_audit | TX | 0/1 | 新 | ○ | S |
| Q166 | [ChangeStandardSale:105](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_standard_sales.go#L105) | SELECT standard_profile_approvals | TX | 1 | 新 | ○ | S |
| Q167 | [saveStandardSales:164](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_standard_sales.go#L164) | UPSERT standard_sales | TX | 1キー | 新 | ○ | S |

## interfaces/racing_prompt_db.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q168 | [addContext:41](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_prompt_db.go#L41) | INSERT discord_prompts | DB | 1挿入 | 新 | ○ | P |
| Q169 | [addContext:47](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_prompt_db.go#L47) | DELETE discord_prompts | DB | 0〜100 | 新 | ○ | P |
| Q170 | [claimContext:60](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_prompt_db.go#L60) | UPDATE discord_prompts | DB | 0/1変更 | 新 | ○ | P |
| Q171 | [claimContext:69](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_prompt_db.go#L69) | SELECT discord_prompts | DB | 0/1 | 新 | ○ | P |

## interfaces/racing_standard_editor.go

| ID | 関数:行 | 現行 SQL の対象 | 接続 | 行数 | 方針 | 生成 | 試験 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Q172 | [standardEditorModalReady:51](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_standard_editor.go#L51) | SELECT discord_prompts | DB | 0/1 | 新 | ○ | P |

## sqlc 生成元と既存利用

生成元 23 定義に対応する実行位置。`New` は 7 箇所で、クエリ実行の数には含めない。呼出元のパスは `infrastructure/` 以下。「なし」はこの基準の自作 Go 本体から直接参照されていないという意味で、削除許可を表さない。

| 定義:行 | 戻り契約 | 生成コードの行 | 自作本体の参照 |
| --- | --- | --- | --- |
| [CreateGuild:1](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/query.sql#L1) | :execresult | [24](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/query.sql.go#L24) | [guild.go:21](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/guild.go#L21)、[system_user.go:41](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/system_user.go#L41) |
| [FindByIDGuild:4](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/query.sql#L4) | :one | [210](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/query.sql.go#L210) | なし |
| [FindByDiscordIDGuild:9](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/query.sql#L9) | :one | [136](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/query.sql.go#L136) | [system_user.go:39](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/system_user.go#L39)、[token.go:36](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/token.go#L36) |
| [DeleteGuild:14](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/query.sql#L14) | :exec | [88](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/query.sql.go#L88) | なし |
| [CreateToken:17](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/query.sql#L17) | :execresult | [72](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/query.sql.go#L72) | [token.go:49](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/token.go#L49) |
| [FindByIDToken:27](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/query.sql#L27) | :one | [274](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/query.sql.go#L274) | なし |
| [FindByUserIDToken:32](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/query.sql#L32) | :one | [332](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/query.sql.go#L332) | なし |
| [DeleteToken:37](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/query.sql#L37) | :exec | [124](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/query.sql.go#L124) | なし |
| [CreateSystemUser:40](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/query.sql#L40) | :execresult | [33](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/query.sql.go#L33) | [system_user.go:26](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/system_user.go#L26) |
| [FindByIDSystemUser:43](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/query.sql#L43) | :one | [231](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/query.sql.go#L231) | なし |
| [FindByDiscordIDSystemUser:48](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/query.sql#L48) | :one | [157](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/query.sql.go#L157) | [token.go:23](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/token.go#L23) |
| [DeleteSystemUser:53](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/query.sql#L53) | :exec | [98](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/query.sql.go#L98) | なし |
| [CreateSystemUserGuild:56](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/query.sql#L56) | :execresult | [47](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/query.sql.go#L47) | [system_user.go:67](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/system_user.go#L67) |
| [FindByIDSystemUserGuild:59](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/query.sql#L59) | :one | [255](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/query.sql.go#L255) | なし |
| [FindByGuildIDSystemUserGuild:64](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/query.sql#L64) | :many | [175](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/query.sql.go#L175) | なし |
| [FindBySystemUserIDSystemUserGuild:68](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/query.sql#L68) | :many | [297](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/query.sql.go#L297) | なし |
| [DeleteSystemUserGuild:72](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/query.sql#L72) | :exec | [114](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/query.sql.go#L114) | なし |
| [CreateRacingMaster:1](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/racing.sql#L1) | :exec | [22](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/racing.sql.go#L22) | [racing.go:46](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing.go#L46) |
| [ReadRacingMaster:5](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/racing.sql#L5) | :one | [64](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/racing.sql.go#L64) | [racing.go:61](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing.go#L61) |
| [LockRacingMaster:8](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/racing.sql#L8) | :one | [53](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/racing.sql.go#L53) | [racing.go:113](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing.go#L113) |
| [RecentRacingSchedules:11](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/racing.sql#L11) | :many | [86](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/racing.sql.go#L86) | [racing.go:84](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing.go#L84) |
| [ReadRacingWeek:14](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/racing.sql#L14) | :one | [75](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/racing.sql.go#L75) | [racing.go:128](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing.go#L128) |
| [CreateRacingSchedule:17](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/racing.sql#L17) | :exec | [39](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/db/sqlc/racing.sql.go#L39) | [racing.go:151](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing.go#L151) |

## テスト専用：89 箇所

fixture・接続試験・検証用の直書き。実装の移行率には含めず、テスト専用スキーマ・外部 DB の拒否・明示 DSN を維持する。E=ExecContext、Q=QueryContext、R=QueryRowContext、e=Exec。行番号は基準 SHA の呼出し位置。

| ファイル | 種別と行番号 |
| --- | --- |
| [config/database_test.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/config/database_test.go#L102) | R102, E106, E109, R113 |
| [infrastructure/racing_admin_jobs_integration_test.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_admin_jobs_integration_test.go#L16) | R16, E23, E24, E59, E89, R101, E109, E110, E111, E113, E118, R129, E141, E144 |
| [infrastructure/racing_course_integration_test.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_course_integration_test.go#L31) | E31, R96 |
| [infrastructure/racing_delivery_diagnostics_integration_test.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_diagnostics_integration_test.go#L22) | E22 |
| [infrastructure/racing_delivery_legacy_integration_test.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_legacy_integration_test.go#L84) | E84, R149, E152, E172, E211 |
| [infrastructure/racing_delivery_lifecycle_integration_test.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_lifecycle_integration_test.go#L24) | E24, R64, R84 |
| [infrastructure/racing_delivery_pnl_test.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_pnl_test.go#L15) | R15, E19, E38 |
| [infrastructure/racing_delivery_test.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_delivery_test.go#L28) | E28, E32, E74, E99, E103, R115, E133, E138, E139, R156, R173, E178, E183, E184, E185, E186, E187, E188 |
| [infrastructure/racing_dm_delivery_test.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_dm_delivery_test.go#L29) | E29, E50, E77, E86, E100, E110 |
| [infrastructure/racing_finance_test.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_finance_test.go#L306) | E306, R427, E428, E435 |
| [infrastructure/racing_p5_integration_test.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_p5_integration_test.go#L45) | R45, R90, R209, R258, R281, Q334 |
| [infrastructure/racing_r01_integration_test.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_r01_integration_test.go#L170) | E170, E214, E226, E237 |
| [infrastructure/racing_standard_integration_test.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_standard_integration_test.go#L69) | E69, E72, E79, E86, E90, E108, E305, E314, E316, E320 |
| [infrastructure/racing_standard_sales_integration_test.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_standard_sales_integration_test.go#L34) | E34, E82, R102, E126, E208, E214 |
| [interfaces/racing_prompt_db_test.go](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/interfaces/racing_prompt_db_test.go#L48) | e48, E85, e129 |
