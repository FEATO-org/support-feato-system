# 現行動作の監査：変えてはいけない契約

[計画](plan.md) / [計測条件](baseline.md) / [改善順](backlog.md)

リポジトリ内に `AGENTS.md` はない。[ARCHITECTURE](../../ARCHITECTURE.md)、[EEW](../../EEW.md)、[DB 接続](../database-connection.md)、[DB 移行](../database-migration.md)、[リリース](../release.md)、[Racing 技術設計](../racing/architecture.md)・[検証](../racing/validation.md)・[通常馬券](../racing/standard-tickets.md)・[運用](../racing/operations.md)と現行コードを突き合わせた。過去の実験報告は当時の版に対する記録で、現在の既定値の根拠にはしない。

#32 は Dice・Character・SystemUser、乱数注入、手動 DI、登録 Tx を整理し、#33 は EEW 受信・通知判断・Discord 送信を分離した。いずれも当時未検証だった MariaDB 実接続・認可・終了処理は今も独立して扱う。Wire の復活や新しい HTTP サーバーの追加は不要。`cmd` には HTTP 受信口がなく、P2P は WebSocket クライアント、旧 OAuth は HTTP クライアントを返すコードである。

## 実行経路と障害の範囲

| 段階 | 現在の挙動 | 保全・改善する点 |
| --- | --- | --- |
| 起動 | `cmd/server/main.go:run` が SIGINT/SIGTERM context を作成。`config.NewDB` の設定エラーは終了、`checkDatabase` の Ping は 5 秒で打切り、失敗しても起動を続ける | 「開けた」と「疎通できた」を分ける。`sql.Open` は接続確立の保証ではない |
| 金融 | `startRacingFinance` は Discord セッションを開く**前**に起動。`Reconcile(task,true)` は DB 状態で受付可否を決定 | Gateway Open の失敗時も 15 秒ごとの再接続待ちと並行して金融を継続。セッション生成エラー・通常登録の panic は同じ復旧経路ではない |
| Discord | Open 後に `startRacingDiscord`。管理→一般の順で Interaction を振分け。初期の一般側は未設定。管理を許可 Guild に登録し、DB の導入先が許可対象なら `/race`・`/fgb` を登録、atomic pointer で差替え、他の許可先から旧 2 名前だけを整理 | 取得失敗と未導入を区別。旧スコープ削除と新規登録は別の失敗点。#116 の診断と #60 の同期を混ぜない |
| 通常機能 | `interfaces/discord.go` が Guild ごとに登録後、コマンド・ping/pong・離脱通知・Component の handler を追加。通常登録は失敗時 `log.Panicf` | `DeleteApplicationCommands` は通常終了から呼ばれず、全取得・全削除型。再利用せず所有する名前・型・スコープのみ管理する |
| EEW | `ReceiveEEW` → DTO 変換 → `EEW.Handle` → `EEWDiscordNotifier.Send/Edit`。556 の通知、取消・試験表示、メンション抑制。重複制御は mutex とプロセス内状態。警報 5 分、取消・保持 24 時間、未来許容 1 分 | Discord 送信中の待ち合わせが終わるか #61 で試験。通知ポートに context がなく、再起動後も状態が永続するとは限らない |
| 終了 | 通常時は context 終了 → EEW の done → racingWorkers.Wait → Discord Close。defer でも cancel/Wait、その後 DB Close | 途中 return・登録失敗・送信中・複数回の停止を試す。Wait の重複と Close の位置を整理する際、終了前に DB を閉じない |

`cmd/server/racing.go` の `WaitGroup.Go` は 7 箇所（金融、handler 解除待ち、登録、管理、公開配送、旧公開照合、DM）。別に EEW で `go` 1 箇所、専用シミュレーター 2 本で各 1 箇所。`interfaces.RacingTimer.Run` はタイマーごとに初回即時・直列実行し、失敗時にはジッター付き倍増、成功で復帰。Go の明示的な起動箇所数であり、SDK が作る goroutine の実測数ではない。

| 処理 | 通常間隔 / 試行期限 | 失敗時・再開点 |
| --- | --- | --- |
| 金融 / 登録 | 5 秒 / 各 20 秒 | 通常の retry 上限 1 分。金融は永続状態から再開。登録は同期済み Guild をプロセス内で保持 |
| 管理ジョブ | 5 秒 / 5 分 | 6 分の lease。条件付きで期限切れ running を再取得、完了時の token と件数を確認 |
| 公開配送 / DM | 別タイマーで 5 秒 / 各 85 秒 | 公開は 1 回最大 32 件、配送処理の設定値 75 秒。DM は別キュー。外部 I/O 中に SQL Tx を保持しない |
| 旧公開照合 | 15 秒 / 5 秒 | retry 上限 5 分。通知有効・許可 Guild を確認し候補と再読結果が同じ時のみ公開証拠を記録 |
| Interaction | 操作ごとに 20 秒 | 一部の初回応答前の確認は 1.5 秒で制限。処理全体の期限と初回応答を混同しない |

## 操作の認可・公開範囲

- 通常 3 種は `BuildCommands` と `BuildCommandHandlers` の別定義。`/dice` は式、`/generate-character` は性別、`/create-system-user` は呼出者と Guild を使う。基準 SHA では「管理者」の説明と登録ハンドラーの明示的権限確認が一致せず、`ServerErrorInteractionRespond` が内部エラーをそのまま返す。#62 / PR #134 の適用前の記録。#133・#134 統合後の登録診断・権限・応答は [課題表](backlog.md) を優先する。
- `/race-admin` は既定の管理者権限、DM 不許可、実行時にも許可 Guild、Member/User、Bot 除外、ID、管理者権限を確認する。設定、開催、監査、補正、発売、各種再試行は別操作。確認時は actor・Guild・Channel・有効期限・interaction を拘束し、設定版と対象を再検査する。
- `/race` は next・course・schedule・bet・tickets・notifications・horse・trainer・result・ranking。`/fgb` は join・leave・balance・history・ranking・report。`RacingDiscord.Handle` が導入 Guild と本人を確認。通常コマンドの Guild 制限、通知先、本人操作の Channel 拘束は別の条件である。公開 DTO に内部能力・シードや本人の台帳を含めない。
- `racingDBPromptStore` の期限は DB 時刻で 120 秒。claim は条件付き UPDATE 後に再照合する。同じ interaction の再実行では変更件数 0 もあり得る。#131 の `handlePrivatePromptButton` は本人の非公開確認を取得 → 応答確認 → 金融操作 → 元のメッセージを編集。応答確認失敗と commit 後の編集失敗を区別し、再操作で二重計上しない。公開投稿には同じ編集経路を使わない。

## DB と競走の一巡

`db/schema.sql` の 29 表は、Identity 4、マスター・週間番組 2、FGB 4、競走・価格承認・馬券 4、運用・管理・配送等 15。宣言 DDL と生成クエリは別物で、`make model.build` は DB に適用しない。専用 migration は `readRacingState` から必要段階を判別する。旧券は prepare → backfill 検査 → finalize → contract_v3、途中版は残段階だけを対象とする。DDL の暗黙 commit を前提に停止・バックアップ・同じ計画の確認・残差検証が必要。Bot は起動時に DDL を適用せず、`ticketSchemaReady` は契約不備で金融処理を拒否する。

1. **初期化・番組。** `ScreenRacingMasterVersion` は候補最大 100、各 52 週、資格・間隔・4 週窓を検証。`RacingRepository.Initialize/Confirm` が管理行をロックし、週確定ではマスター行と直近 8 週の再検証を経て一括保存。`ConfirmActualSchedule` は生成外で得た成立履歴を Tx 内で比較し、相違時は履歴変更エラー。JST 月曜と枠で週・競走 ID を固定する。
2. **管理開始。** `PreviewRacingActivation` と `ConfirmRacingActivation` の週・枠の一致を確認。初回管理境界、開始前の未開催扱い、操作監査を合わせる。`RacingOperations.reconcile` は 1 回最大 64 遷移。週次精算待ち、未作成の週、競走状態の順に確認し、停止中の新規受付と既存取引の回復を区別する。
3. **発売。** `Open → freezeRace` は馬・調教師・直前出走・調子とその seed、競走 seed、エンジン入力、オッズを保存。乱数源は `NewRacingFinanceWithAdmissions` で注入し、再開で再抽選しない。締切は予定 5 分前。未発売のまま締切を過ぎた枠を遡及発売しない。
4. **購入・取消。** `runTicketOperation` が操作・指紋と receipt、時刻、参加、残高、既存の有効券・買い目・上限を照合。改券では旧券終了・解放と新券追加・拘束を同一 Tx に置く。`active=1` の一意性は競走×本人×券種×選択キー。終了済みは NULL。拘束額は有効券の stake 合計と一致する。`fgb_receipts.operation_key`、`fgb_ledger(kind,reference_id)` は一意。
5. **発走・確定。** `BettingOpen → BettingClosed → Running → ResultConfirmed → Settled`。実発走の制約を満たさないときの中止と `Cancelled → Refunded` は別経路。`ConfirmResult` は凍結した入力で計算し、確定結果を再使用。`SettleRace` は対象券・台帳と確定順を検査し、`settleFinanceTicket` が払戻・損失・返還を一度だけ反映する。旧券・取消券を再精算しない。
6. **残高・監査。** `writeFinanceLedger` は差額と前後残高を同時記録。残高と負債は負にしない。週次は利用可能分だけを返済し、ロールの要否と遷移を保存。通常の失敗は rollback。管理中の金融不変条件違反は SAVEPOINT まで戻し、必要な障害状態・監査だけを commit する。[実 DB の既知の失敗](baseline.md)を「差額ゼロ」と誤読しない。
7. **配送。** `Reconcile → Claim → Checkpoint → Finish`。DB 時刻、送信先、lease token、送信意図と message ID を照合。結果確定と公開済み `published_us` は異なる。次回案内は前の精算後 5 分と必要な公開完了の遅い方以降。重複送信を避け、送達不明は手動照合へ。週次・収支のページ順、ロールの desired state、本人 DM は独立に復元する。

### 読戻しの基準

| 保存対象 | 基準 SHA の版 | 比較単位 |
| --- | --- | --- |
| master / schedule | master 1,2。通常初期化は 2。schedule 1〜4、既定は master 1 → 1、2 → 4 | 元の版・seed・JST 週・枠・出走順・調教師・休養履歴。歴史的 V9 実験は 2/3 |
| frozen / result | 調子 1、engine 1。設定 1 と 2 を保持し発売時は 2。旧単勝 odds 1 | 保存済みの乱数入力、条件、順位、イベント列、result ID。再現試験に購入履歴を入力しない |
| 価格・精算 | 形式 1 と 2 は 300 F$、形式 3 は 1,000 F$。新規の形式 2 は廃止。形式 3 はルール 2 と承認 profile/digest に従う | 単勝・複勝・馬連・馬単。馬連は馬 ID 昇順、馬単は順序保持。新発売と旧契約を区別し再価格付けしない |
| 表示・集計 | FGB 同意版 2。DB 基準時刻、読取専用の一貫したスナップショット | 精算と公開の前後、同意前後、本人/公開境界、集計期間の開始を含み終了を除く |

## 構成・規模・保守性

Go 1.27.4、モジュールの最低指定は 1.26.0。`.go-version`、Compose の引数、migration ビルドの既定は 1.27.4。開発イメージは Air v1.67.4 と sqlc v1.31.1。`.air.toml` は単一ファイルでなく `./cmd/server` をビルドする。開発時の `make build` は生成を含み、`make build.ci` は登録済み生成物を使う。旧 Air の起動問題や DB 認証設定の追加を新規障害として起票しない。

`config.NewDBWithEnv` は環境値とファイル指定を排他にし、通常ファイル最大 64 KiB、末尾改行を除去し空値・途中改行・NUL を拒否する。`DBUSER/DBHOST` と DB 名 sfs。管理 CLI は明示 DSN 時のみ別経路。`NOTIFY_CHANNEL_ID` は init 読込、`DISCORD_TOKEN/GUILD_IDS` は run で取得。旧 `config.NewOauth2` の起動時呼出しは見当たらない。通常 Compose の `google_secrets` 参照と `google_secret` 宣言、Dev Container 追加定義、旧読込名は一致していない。撤去案は #63 / PR #138 にあり、外部定義の変更とは別に扱う。設定値や秘密の内容は記録しない。

CI は main/develop 向け PR と手動実行。#114 で通常 push の重複検証と同一 PR の並行実行を整理した。develop への Markdown のみの変更でも Go 検証と Python テストは動くが、イメージと段階移行試験は省略される。CodeQL と main 正式公開は別経路。Docker とリリースの入口は [CLI 対応表](commands.md)に記載。

### 複雑度と日本語コメント

Go AST で本体 803 関数・メソッドを集計。分岐指標は 1 + if / for / range / 非 default の case・通信節 / `&&`・`||`。無名関数内は外側に合算した。中央値 4、30 以上 53 件。100 行以上 33 件、500 行以上の本体ファイル 10 件。行はコメント・空行込みの宣言開始〜終了で、数値は調査順の目安である。

| 対象 | ファイル行 / 関数行 / 分岐指標 | 最初に固定する説明と検証 |
| --- | ---: | --- |
| `interfaces/racing_admin.go:138 Handle` | 587 / 405 / 172 | 管理者、確認トークン、操作ごとの副作用。認可を共通入口から外さない |
| `interfaces/racing_delivery.go:144 deliver` | 511 / 312 / 105 | 送達不明の境界、再試行とページ順。送信と完了の間で停止 |
| `domain/racing/standard_certified.go:469 validateCertifiedOdds` | 618 / 150 / 84 | 整数の共通分布と版別検算。保存表を壊した入力を拒否 |
| `domain/racing/schedule.go:894 ValidateSchedule` | 1,072 / 179 / 83 | 予定枠と実履歴の差、旧版、乱数消費順。同一 seed で比較 |
| `domain/racing/master.go:396 validateMasterTotals` | 498 / 103 / 82 | 生成版による制約の違いをテストと整合 |
| `usecase/racing_finance_race.go` | 867 / 複数 / — | 新規発売・中止・払戻と週次の責務を別関数群として読み、同一 Tx と結果 ID を保つ |

本体の公開型 217 中 178、公開関数・メソッド 379 中 258 に宣言直前の説明がない。説明に仮名・漢字があるものは各 0、2 件。生成コード・テストを除外し、`TypeSpec.Doc` または `GenDecl.Doc`、`FuncDecl.Doc` を確認した。日本語文字の有無は品質そのものではない。

- **先に直す説明**：`usecase/racing_finance_store.go:Transact` の「全エラーで rollback」は障害ラッチ例外を落としている。`usecase/racing.go:Initialize` の先頭名は `InitializeRacing`。`cmd/racing-standard-sim` の model ヘルプと現行 profile の対象版を区別する。README の旧設定案と `config/racing_operations.go`・DB 管理の違いも明示する。
- **処理と一緒に整える**：上表に加え、`infrastructure/racing_finance.go` のロック後時刻、`racing_prompt_db.go` の再実行、`racing_timer.go` の直列実行、`config/database_password.go` の値の扱いを優先。既存の英語の根拠は落とさず、識別子から始まる日本語の説明で守る契約を書く。
- **対象外**：sqlc 生成物、外部コード、ライセンス、ビルドタグ等。P0 では実装を編集しない。P9 では意味の一致と例外の根拠を人が確認する。
