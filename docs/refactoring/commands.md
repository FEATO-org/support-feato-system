# CLI の互換表と移行判定

[計画](plan.md) / [実行結果](baseline.md)

`go list` で main は **7**。起票時の 6 に `racing-standard-sim` が加わった。入口は **server / migration / sfsctl** にする。通常 Bot に管理・検証 CLI を同梱しない。以下の右辺は **未実装の移行先**。`sfsctl racing` を `ctl` と略記し、同名のフラグは省略せず互換とする。

## 入口・引数・出力

| 現在（`cmd/` 以下） | 移行先 | 指定・省略時の値 | 入出力・接続 |
| --- | --- | --- | --- |
| `server` | `server` | CLI の解析なし。SIGINT/TERM。Bot と DB の環境設定を使用 | 常駐。接続・終了案内は stdout、log は stderr。`run` がエラーなら 1、正常終了は 0。通常コマンド登録の panic は別。実運用では `-h` も起動を試みるためテストに使わない |
| `migration preflight/plan/apply/verify` | 同じ 4 モード | 位置引数ちょうど 1、フラグなし。イメージの CMD は preflight、単体では引数必須。環境設定は後述 | DB 接続、テキスト形式の状態・計画は stdout。エラーは stderr と 1。`-h` も失敗。指定順で起動するスクリプトとは別プロセス |
| `racing init` | `ctl init` | `-seed` 必須（int64、明示 0 可）、`-dry-run=false -master-version=2`（1/2） | `RacingInitialization` JSON。dry-run は DB 不要、それ以外は初回のみ書込。最大 100 候補を順に検査 |
| `racing schedule` | `ctl schedule` | `-seed` 必須、`-week` 必須（JST 月曜 YYYY-MM-DD）、`-dry-run=false`、`-schedule-version` 未指定は master 1→1、2→4。明示時 1〜4 | `Schedule` JSON。dry-run も DB を読み、確定時のみ書込。実行順は init → 連続する週の schedule |
| `racing finance <操作>` | `ctl finance <操作>` | 下表の 16 操作 | DB。照会でも同一金融 Tx を使う場合があり、単なる SELECT 権限だけで足りるとは限らない |
| `racing operations <操作>` | `ctl operations <操作>` | 下表の 9 操作 | digest は DB 不要。他は DB、30 秒の期限。変更には明示の `-apply` が必要 |
| `racing trial-report` | `ctl report trial` | `-week=""`（last / JST 月曜）、`-from="" -until=""`。week と日付範囲は排他。省略時は累計 | DB 読取。開始含む・終了除く。出力は Period/AsOf、競走・取引・参加・台帳・資産等の集計 JSON |
| `racing simulate` | `ctl simulate schedule -mode=structure` | `-masters=100 -seeds=2 -weeks=52 -seed=1 -schedule-version=1 -p011-candidate=false`。候補フラグは明示版より優先し 2 を選ぶ | DB 不要。構造検査と独立履歴は別の連番。`RacingSimulation` 単一 JSON。失敗週も報告出力後に 1 の場合あり |
| `racing-engine-sim` | `ctl simulate engine` | `-seed=1 -weeks=1 -races=1000 -comparisons=100 -masters=1 -diagnostics=false -config=""`。省略は設定 1 | DB 不要。master/schedule 1/1 の固定入力を反復。`EngineSimulationReport` 単体、複数 master は seed 順の **配列**。条件・engine は 1 |
| `racing-v9-sim` | `ctl simulate schedule -mode=season` | `-profile=V9 -seed=7301 -masters=2 -weeks=2 -workers=4 -distribution=0`。BASE=1/2、M=2/2、V9=2/3（master/schedule） | DB 不要。1 枠 1 競走、設定 2。`V9Season` を master ごとに **JSONL**。stderr は elapsed と generation-sum |
| `racing-v9-sim -distribution=N` | `ctl simulate distribution -distribution=N` | 上と同じ引数。N>0 なら番組生成と profile 選択を行わず、N マスターを比較 | `V9MasterMetrics` 単一 JSON。stderr は elapsed。master 数・週・workers の正数制約は残る |
| `racing-p3-sim` | `ctl simulate odds -profile=p3` | `-seed=25001 -masters=15 -weeks=520 -workers=4 -economy=false` | DB 不要。2/3、調子 1、engine 1/設定 2、odds 1。`P3OddsReport` を master ごとの JSONL で出力 |
| `racing-p3-sim -economy` | `ctl simulate economy -profile=p3` | 上と同じ。先頭の master **だけ** 100 口座の経済試験。残りは通常の odds | `Economy` を先頭行に追加。旧集計器の入力は `-masters=1` の単独行にする |
| `racing-standard-sim` | `ctl simulate odds -profile=standard` または `ctl simulate economy -profile=standard` | `-mode=generate -dataset="" -seed=25001 -weeks=52 -budget=100 -model=R2 -strategy=uniform -caps=C -source="" -temperature=15` | DB 不要。全モードで dataset 必須。6 モードごとに異なる入出力。下表参照 |

`racing` と engine は `flag.ContinueOnError`、通常 0、引数・業務エラー 1。ルートの `racing -h`、`finance` の引数なし・help、`operations` の help は stdout の usage で 0。`racing` または `operations` の引数なしは 1。個別の `-h` は stderr で 0。通常 JSON は改行付き 2 スペース整形。V9/P3/standard はグローバル flag、help は stderr と 0、未知フラグは 2、解析後の不正値・処理エラーは 1。成功 JSON は非整形。業務エラーと診断を JSONL に混ぜない。

### finance：フラグの解釈と返却型

全操作で文字列 `-race -date -user -request -consent -reason -actor -guild` は空、整数 `-available-delta -debt-delta -horse -stake` は 0 が既定。下表は処理へ渡すフラグ。各サブコマンドで同じ FlagSet を組むため、表にないフラグでも構文上は受理される場合がある。追加の位置引数はエラー。引数の厳格化は互換移行と別に判断する。

| 操作 | 引数 | 成功時の stdout |
| --- | --- | --- |
| open / show / close / start / result / settle | race（JST 月曜/01〜14）。順に発売・照会・締切・発走・結果確定・精算。show は独立 | `PublicFinanceRace` JSON |
| cancel-race | race, reason, guild, actor, request | `PublicFinanceRace` JSON。中止後の返還は settle で処理 |
| daily / weekly | date（JST 日付 / 週の月曜） | `ok` と改行 |
| audit | なし | `FinanceAudit` JSON。残高・拘束・精算の不一致があれば出力後に 1。DB エラー時は報告前の終了もある |
| join / leave | user, request。join は consent も使用 | `ok` |
| buy / change | race, user, request, horse, stake。horse は馬 ID。旧単勝の経路 | `ok`。receipt の JSON にはしない |
| cancel-ticket | race, user, request | `ok` |
| correct | user, request, actor, reason, available-delta, debt-delta | `ok`。訂正の前後と操作者の監査を維持 |

### operations：確認と冪等性

既定は文字列空、数値 0、真偽 false。A は `-guild -actor -request` の 3 フラグ。`-message` と `-confirmed-absent` は同時指定不可。送達不明時の判断材料であり、通常の再試行で常に片方を要求するわけではない。未送信を確認できない場合に勝手に後者を補わない。

| 操作 | 引数 | 成功時の stdout |
| --- | --- | --- |
| status | なし | `RacingOperationsStatus` に CurrentWeek、CurrentItemDelay、ClockDifference、Versions、Runtime、Delivery を加えた JSON |
| preview | なし | `RacingActivation` JSON |
| activate | `-week -slot`（1〜14）、A、`-apply`。preview を再取得して比較 | status と同形式。設定確定後の診断失敗と未確定を区別 |
| reconcile | `-apply`、任意 `-admissions` | `RacingOperationsStatus` JSON。エラーでも状態を先に出力し得る |
| retry-delivery | `-job -apply`、必要時 `-message` または `-confirmed-absent` | 本文なし |
| retry-dm | `-race -user -apply`、A、必要時 `-message` または `-confirmed-absent` | 本文なし |
| standard-profile-digest | `-profile` | `StandardProfileApproval` JSON。ローカル計算のみ |
| standard-profile-approve | `-profile -digest -apply`、A | `StandardProfileApproval` JSON |
| standard-sales | `-market`（contract/win/place/quinella/exacta）、`-state`（on/off）、A、`-apply`。承認済み `-profile -digest` は有効化用。`-prediction-ready` は互換用 | `StandardSaleChange` JSON。発売済みの凍結契約は不変 |

### standard：ファイル契約

| mode | 移行先末尾 | 処理・出力 |
| --- | --- | --- |
| generate | odds | `-source` は非空、weeks は正。`O_EXCL` で 0600 のファイルを新規作成。Header（版 1、入力 SHA・seed・各版）→ Race（Start, Week, Division, Entries, Finish）反復 → End（Races）の JSONL。stdout は SHA256/PlannedSlots/Races |
| analyze | odds | dataset 読込。temperature と Header/Races/Bins |
| structure | odds | temperature と Header/Races/Mixed/Mixed100/Groups |
| candidate | odds | model/caps と認証可否・不成立理由、差分、Bins |
| economy | economy | 旧価格の temperature/budget、Header/Races/Scenarios |
| candidate-economy | economy | model/caps/budget/strategy、Header/Races/Scenarios。strategy の help は uniform/favorite/middle/longshot/all/balance |

生成途中の失敗でファイルが残り得る。End と件数、digest を確認し、途中ファイルを入力に再利用しない。データセットと init 出力は検証者限定。candidate のモデル指定は比較の入力であり、運用中の発売承認ではない。

## JSON の比較元

フィールド名・入れ子・省略条件はリンク先の基準版を正とする。構造検証では CandidateAlgorithm が版により省略され、P3 の Economy は経済試験の先頭行のみ現れる。欠落・null・空配列・ゼロを同一視せず、JSONL の行単位と master 順を保持する。

| 入口 | 旧版の型と出力組立 |
| --- | --- |
| init / schedule / simulate | [RacingInitialization](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing.go#L20)、[Schedule](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/domain/racing/schedule.go#L14)、[RacingSimulation](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_simulation.go#L12) |
| finance / trial-report | [PublicFinanceRace](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_finance_race.go#L18)、[FinanceAudit](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_finance_store.go#L142)、[RacingTrial](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_trial.go#L17) |
| operations | [RacingOperationsStatus](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_operations.go#L16) と [診断出力の組立](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/cmd/racing/operations.go#L151)、[RacingActivation](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_management.go#L32)、[StandardSaleChange / StandardProfileApproval](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/infrastructure/racing_standard_sales.go#L13) |
| engine / V9 | [EngineSimulationReport](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_engine_simulation.go#L24)、[V9Season](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_v9_simulation.go#L106)、[V9MasterMetrics](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_v9_simulation.go#L30) |
| P3 / standard | [P3OddsReport](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/usecase/racing_p3_simulation.go#L24)、[standard のモードごとの出力](https://github.com/FEATO-org/support-feato-system/blob/cd79b169b9d61759eddbf78adfa9629ad101dfe4/cmd/racing-standard-sim/main.go#L23) |

## 移行手順・参照先

1. **標準 flag を採る。** 現在の構文、usage の送り先、終了コードの差が観測できる。木は浅く、補完・プラグインの要求はない。Cobra は階層のヘルプ・補完に利点がある一方、追加依存・解析/出力の差と比較コストが増える。`Run(ctx, args, getenv, stdout, stderr)` で依存を注入し、main は signal と exit を担当。V9/P3 は master ごとの出力順を保持し、例外・キャンセル時の全 worker 終了も試験する。
2. **配布は分離する。** Bot は `Makefile:build.bin`、`.air.toml`、Dockerfile 最終段の `/opt/app/server`。migration は `Dockerfile.migration` の専用バイナリ、mysqldef v0.17.11、schema、段階 SQL、revision。共通部品を増やす場合、後者は `cmd/migration` のみ COPY する点に注意。`sfsctl` は管理者が照合済みのソースから必要時にビルド。通常イメージ・正式リリースに自動追加しない。
3. **認証境界を維持する。** Bot/管理は `DBUSER, DBHOST` と `DBPASSWORD` または `DBPASSWORD_FILE`。明示 `RACING_DB_DSN` による上書きは管理 CLI のみ。DB 不要コマンドでは資格情報を解決しない。操作 ID は実行者権限の代替ではない。#85 と実行主体・権限・監査を確認する。migration は `MIGRATION_DB_HOST`、`MIGRATION_DB_PORT`（既定 3306）、`MIGRATION_DB_USER`、`MIGRATION_DB_PASSWORD_FILE`。apply ではさらに `MIGRATION_APPROVED_PLAN`、`MIGRATION_BACKUP_ID`、`MIGRATION_WRITERS_STOPPED` と `MIGRATION_EXPECTED_REVISION` を照合する。apply では対象・計画の再照合と専用ロック、verify では残差・未完了段階を確認する。
4. **呼出元を移す。** `README.md`、[検証](../racing/validation.md)、[運用](../racing/operations.md)、[DB 接続](../database-connection.md)、[DB 移行](../database-migration.md)、[リリース](../release.md)、`docs/racing/handoff`、`scripts/test-racing-migration.sh` と CI・公開 workflow を追跡。P0.1.1、P2、P2.1、P2.2、P3、P5、R01、standard 各検証報告と `p031-replay` の過去コマンドは当時 SHA で再現できるよう変更しない。新しい再現手順にこの対応表と新 SHA を記録する。
5. **集計の入力も移す。** `cmd/racing-p3-sim/aggregate.py` は `scripts/racing/aggregate.py` へ移す案。必須 `--odds --economy --binary --output --baseline`。15 JSONL 行・計 10 万競走以上、経済 100 口座・520×7 日が前提。`paths` と `method.commands` が旧ソース名を固定するため、ファイルだけ移してはいけない。[新旧比較](baseline.md)では旧報告と本基準を分けた。
6. **廃止は最後。** 旧 5 入口は新実装を呼ぶだけにして、少なくとも 1 回の通常リリースを並行利用期間とする案。移行済み運用記録・利用者確認、同じ親 SHA・シードでの新旧出力/エラー/DB 効果一致、複数 worker の停止・故障確認をすべて満たした後に削除する。外部インフラ・個人スクリプトはこのリポジトリの参照だけでは利用なしと判定できない。確認未了なら削除を延期し、期限と残件を見直す。
