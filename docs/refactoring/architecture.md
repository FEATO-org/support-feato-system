# 依存グラフと再編先

[計画](plan.md) / [型・利用箇所](types.md) / [取引と SQL](sql.md)

## 現在の全パッケージ

`go list -mod=readonly -json ./...` の Imports をモジュール相対名で全列挙。外部欄は直接参照している第三者パッケージと `database/sql`。標準 Go のその他のパッケージ・推移依存は省いた。括弧は本体/テストの Go ファイル数。テスト専用の 1 件を含む 18 パッケージ。

| 呼ぶ側 | 直接依存（モジュール内） | 外部・SQL |
| --- | --- | --- |
| cmd/server (2/1) | config, infrastructure, interfaces, usecase | sql, discordgo, mysql |
| cmd/migration (2/2) | なし | sql, mysql |
| cmd/racing (5/1) | config, domain/racing, infrastructure, usecase | sql |
| cmd/racing-engine-sim (1/0) | usecase | なし |
| cmd/racing-p3-sim (1/0) | usecase | なし |
| cmd/racing-standard-sim (1/0) | usecase | なし |
| cmd/racing-v9-sim (1/0) | usecase | なし |
| config (6/4) | なし | sql, mysql, oauth2, oauth2/google |
| db/sqlc (4/0) | なし | sql |
| domain/fgb (1/1) | なし | なし |
| domain/model (5/0) | なし | なし |
| domain/racing (14/13) | なし | なし |
| domain/repository (4/0) | domain/model, domain/racing | なし |
| infrastructure (28/15) | db/sqlc, domain/fgb, domain/model, domain/racing, domain/repository, usecase | sql, mysql, discordgo, go-gimei, oauth2 |
| interfaces (28/18) | config, domain/fgb, domain/model, domain/racing, usecase | sql, discordgo, websocket |
| usecase (35/18) | domain/fgb, domain/model, domain/racing, domain/repository | x/text/width |
| utility (1/0) | なし | なし |
| docs/racing/validation/wakuren (0/1) | テストのみ：domain/fgb, domain/racing | なし |

TestImports / XTestImports で増える内部辺は、表末尾と `infrastructure → interfaces`、`interfaces → infrastructure`。異なるテストバイナリの辺を本体の循環と誤認しない。現在、純粋な domain から SQL・外部 SDK への逆辺はない。先に直す境界は、`interfaces` が prompt を DB に直接保存することと、永続化をしない機能まで `usecase` 一括 import になることである。

## 旧 → 新：選んだ構成と移行単位

同一モジュール・手動 DI のまま、利用側を起点に小さい機能から移す。以下の `internal/` は目標であって現存パスではない。Go の `internal` 化は外部 import を破壊し得るため、公開利用の有無を確認してから一機能ずつ切り替える。型名の変更と保存 JSON の変更は同時にしない。

| 順 | 現在（主な型・利用側） | 移行先と理由 | 移す前の条件 |
| --- | --- | --- | --- |
| 1 | `domain/model.Dice`、`usecase.Dice` | `internal/dice`。式と結果・注入した乱数源だけ。永続化層不要 | コマンド名・引数・式・異常系・固定乱数の出力一致 |
| 2 | `model.Character`、`usecase.Character` と `CharacterGenerator`、`infrastructure/character.go` | `internal/character` に値と利用側契約。名前生成ライブラリだけ外側のアダプターへ | 性別指定・読み・表示順と fake 差替えを維持 |
| 3 | `model.SystemUser/Guild`、`repository.SystemUserRepository` → `usecase.SystemUser` → `infrastructure/system_user.go` | `internal/identity` が登録用ポートを所有し、`internal/identity/persistence` で変換・単一 Tx。Guild 単独 CRUD の常設は不要 | #64 で重複・rollback・関連 ID を固定。#62 の操作者条件は Discord 側 |
| 3a | `model.Token`、`repository.GuildRepository/TokenRepository`、`infrastructure/{guild,token,oauth2}.go`、`config/oauth2.go` | #63 で利用の確認が取れたものだけ identity 側に残す。不要ならコードの撤去を先行し、DB 列・テーブル削除は別審査 | コンストラクターへの本体からの呼出しは見当たらない。外部の利用・資格情報廃止は未確認。自動で認証機能を増やさない |
| 4 | `interfaces/p2p_earthquake.go` → `usecase.EEW` と `EEWNotifier` → `infrastructure/discord_eew.go` | `internal/eew` に通知判断・状態・通知ポート。`internal/transport/p2p` と `internal/transport/discord` に受送信 | #61 で取消可能な送信と待ち合わせを検証。再接続時に状態を作り直さない |
| 5 | `domain/repository.Racing` と Err 群、`usecase.Racing`、`infrastructure/racing.go` | `internal/racing/usecase` が不変マスターと連続週確定のポートを所有。`internal/racing/persistence` が SQL と型変換を担当 | `errors.Is`、前週一致、一意競合、旧版の読込を維持 |
| 6 | `domain/racing`、`usecase/racing_*` | `internal/racing/domain` に馬・番組・エンジン・価格・的中ルール。`internal/racing/usecase` に予約・購入・精算・進行。集計は読取ポートに依存。検証用シミュレーションは `internal/racing/simulation` | #71・#80・#94、次期エンジン変更との同時移動を避ける。まずファイル単位で分担し、循環を生む機械的な小分けをしない |
| 7 | `domain/fgb`、`usecase/racing_finance*.go` と横断 Tx | `internal/fgb` の純粋な金融計算と Racing のアプリケーション取引に分担（下表）。FGB 専用 DB や抽象サービスはまだ作らない | 競走別・日次・週次を同じ原子性で監査。履歴・指紋・時刻・順序の差分なし |
| 8 | `interfaces/racing_*.go`、`infrastructure/racing_*` | Discord と永続化を分割。prompt の最小ポートは操作確認を消費する側へ。配送/DM は DB による claim と Discord I/O を切り離す | #60・#62・#116・#131 の結果を再確認。現行の確認・旧 Component・配送識別子と期限を固定 |
| 横断 | `config`、`cmd/server`、検証 CLI、`utility` | 設定と接続生成は `internal/platform`、起動の組立は `internal/app`、管理は `internal/cli/racing`。[3 入口](commands.md)へ。`utility.StringArrayUnique` は内部 import がなく、汎用基盤に移さず利用確認後に削除候補 | `cmd/migration` は独立したまま。共通化は 2 つ目の実利用と同じ変更理由を確認してから |

最後に `domain/model` と `domain/repository` を廃止する。移行中の型別名を必要とする場合は、旧 import 利用者・削除対象 PR・廃止判定を同時に記録し、恒久的な再公開をしない。`db/schema.sql` と `db/sqlc` は据え置く。P2 で `db/queries` を検証し、名前と呼出元を維持した配置変更だけを先に行う。

## FGB / Racing は同じ取引の中で責務を分ける

| 判断・処理 | 決める側 | 変えてはいけないこと |
| --- | --- | --- |
| 残高、債務、拘束、初期付与、貸付・返済 | FGB：`Balances`、`Delta`、`Apply`、`InitialGrant`、`Loan`、`Repay`、`Reserve/Release/Forfeit` | 負数・桁あふれ拒否、拘束中の資金で返済しない。ゲーム固有の頭数や券種を渡さない |
| 参加・活動、週次のロール要否 | FGB：`Active` と `Role.Weekly/Leave`。通知の実行は Discord アダプター | 28 日境界、週の再処理、要否と実際の Discord 反映の区別 |
| 価格・発売・買い目・上限・的中・返還 | Racing：`OddsSnapshot`、`ValidateFinanceTicket`、`FinancePurchaseLimit`、`settleFinanceTicket`。`fgb.ValidStake*` と `Payout*` の券固有の条件はこちらへ | 保存した版・倍率・選択順・上限・整数の丸め順で判断。`fgb.Win` 等の呼出しを先に移し、共通の整数検算だけを残す |
| 操作キー・指紋、before/after、履歴、監査 | Racing の取引が原因・結果 ID を決め、FGB が差額を検算。`writeFinanceLedger` と receipt は同じ Tx に参加 | 同一操作の再実行は元の応答、異なる内容は競合。単独で残高だけ更新しない |
| SQL・ロック・DB 時刻 | `RacingFinanceStore.Transact` の実装が 1 接続を供給。`RacingFinanceTx` は利用側契約 | 先に管理行、次にマスター、DB 時刻、SAVEPOINT。エラー時の例外は障害記録のみ。[監査](audit.md)参照 |

`RacingFinanceTx` は 23 メソッドを持つが、単に小さくするため Tx ごと分割しない。例えば購入関数は口座・有効券・仕訳・受領記録だけを要求し、精算は確定着順と台帳検証も要求する。必要なら受け取る引数の型を狭くし、同一の Tx 実体を各関数へ渡す。読み取りは `RacingReadStore.View` のスナップショットに残す。低水準の `*sql.Tx` を usecase に渡す、別々の repository が独自に commit する、配送を取引中に行う、のいずれも採らない。

## 許可する依存方向と検査

- `cmd/server → app → transport / persistence / platform / usecase`。`cmd/sfsctl → cli → usecase` を基本とし、必要な接続の注入は組立側で行う。`cmd/migration` は Bot と切り離す。`app` を他の機能から逆 import しない。
- `transport → 利用する usecase / 公開 DTO`、`persistence → 利用側のポート / domain / db/sqlc / database/sql`。通信アダプターから DB 実装を直接参照しない。SDK の具体型を内側へ渡さない。
- `racing/usecase → racing/domain + fgb`。`racing/simulation → racing/domain + fgb`。`fgb → racing` は禁止。純粋な domain に SQL・HTTP/Discord クライアント・設定取得・外部乱数源を持ち込まない。共通基盤から個別業務へ依存しない。
- P9 では `go list -deps -json ./...` の直接辺でモジュール境界を、到達集合で禁止依存を検査。テスト専用辺を別判定にする。P4 の移行中は現在の違反箇所をファイル・修正担当・期限付きで限定し、新規の逆辺を先に拒否する。既存 CI の verify に統合し、禁止例を加えた fixture が確実に失敗することを確認する。
