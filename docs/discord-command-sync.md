# Discord コマンド同期の運用手順

## 初回起動・更新の前に

**同一 Application・同一 Guild のコマンドを SFS だけが管理することが前提です。** [Discord の Guild 一括更新](https://docs.discord.com/developers/interactions/application-commands#bulk-overwrite-guild-application-commands)は、スラッシュ以外の User・Message コマンドも含めて置換します。

1. 管理者が Application ID と対象の `GUILD_IDS` を照合します。各 Guild の登録一覧（`GET /applications/{application_id}/guilds/{guild_id}/commands`）と個別権限を管理者用の記録に控えます。トークンや応答本文を運用ログ・Issue に貼らないでください。
2. 既存の登録経路を棚卸しした結果、SFS が所有するのは次の6件のスラッシュコマンドです。同名でも別種別は管理外です。ほかの登録や別の書き込み元がある場合、**起動前に分離**してください。同名・同種別を他の仕組みが使う場合は一覧だけで識別できません。
3. 旧 Bot と手動登録スクリプトを停止し、停止完了後に新 Bot を1つだけ起動します。[インフラ側の Compose](https://github.com/FEATO-org/it-infrastructure-server/blob/develop/deploys/app/compose.yml) の SFS は `replicas: 1`、更新は `stop-first` です。稼働中の設定と切り戻し時の順序は別途確認してください。プロセス内の直列化は分散ロックではありません。新旧が重なると旧版が新定義を上書きし得ます。
4. 完了ログ、実際の登録範囲、管理者と一般メンバーそれぞれの表示・実行可否を確認します。ID の維持は仮定しません。[削除・改名で個別権限は失われます](https://docs.discord.com/developers/interactions/application-commands#edit-application-command-permissions)。必要なら管理者が設定を再確認・再適用します。Bot は個別権限の更新 API を呼びません。

| 範囲 | 一括更新の内容 |
| --- | --- |
| 許可 Guild（core） | `/dice`、`/generate-character`、`/create-system-user`、`/race-admin` |
| 許可 Guild のうち DB の導入先（all） | core と `/race`、`/fgb` |
| Global、許可外、許可リストから外した旧 Guild | 操作しない。必要な整理は管理者が別途所有範囲を確認して実施 |

`GUILD_IDS` は正の10進 ID のカンマ区切りです。前後の空白と重複は除きます。途中の空要素など不正な ID が1件でもあれば設定エラーです。リスト全体が空なら `reason=no_guilds` として同期しません。

## 同期と障害対応

- 最初の READY で Application ID を確認し、処理の受付を開始してから全許可 Guild を同期します。再接続では重複起動しません。DB の設定行なし・空・許可外は全許可 Guild が core です。DB 障害や不正 ID は未設定とは区別し、置換しません。
- 設定は既定5秒間隔で確認し、変更も未完了分もなければ Discord の登録 API は使いません。変更時は対象の登録一覧を確認し、新しい公開先の PUT の成功後に旧公開先を core に戻します。各 PUT の直前にも導入先を読み直します。更新直後に設定が変わった場合は次回確認時に収束します。旧投稿の操作も現在の Guild・本人・権限を照合します。
- `discord job=command_sync status=ok` が全体の完了です。`operation=list` は既存一覧、`operation=overwrite` は Guild ごとの結果です。`guild_ref` は Guild ID の10進文字列を改行なしで SHA-256 にかけた先頭12桁（16進数）です。成功と失敗は同じ参照値で追えます。

```text
discord job=command_sync guild_ref=ad5736686512 operation=overwrite command=all failure=forbidden http_status=403 discord_code=50013 elapsed=120ms retry=false
```

| ログ | 対応 |
| --- | --- |
| `reason=unmanaged` | 想定外のコマンド。同期と終了時削除を止めます。所有者を確認・分離してから再起動します。不明な名前を廃止済みとみなして削除しません。 |
| `failure=invalid_registry` / `reason=invalid_response` | 定義・処理の不足、または応答の件数、ID、種別、名前などの不一致。再検証されます。失敗した Guild は成功扱いにしません。 |
| `operation=settings` | DB 接続・スキーマと設定値を確認します。既存登録を保ったまま再試行します。 |
| `retry=false` | 400 は定義、401 は認証、403 は導入先・権限、404 は対象を確認します。修正後に計画再起動します。金融処理は継続します。 |
| `failure=network` / `timeout` / `server` / `unknown` | 未完了分だけ再試行します。1回の処理は既定20秒、待機幅は5秒から最大1分まで倍増し、半分から全幅の間で待ちます。 |
| `failure=rate_limit` | [Discord の待機指定](https://docs.discord.com/developers/topics/rate-limits#exceeding-a-rate-limit)と SDK の bucket を尊重します。指定時間が長い場合は通常の再試行上限より優先します。 |

[discordgo v0.29.0](https://github.com/bwmarrin/discordgo/blob/v0.29.0/restapi.go) は空の Guild を Global と解釈します。SFS は空 ID と空の一括更新を許可しません。登録 API に限り 429 の SDK 内 sleep と 502 の即時再送を無効にし、同期側で待機します。502 の型情報が失われた場合は `unknown` です。ログには取得できた型付き HTTP ステータス・Discord コードだけを使います。SDK のデバッグ表示は有効にしないでください。

## 開発専用の終了時削除

通常は無効です。**本番、共有 Application、複数プロセス、start-first、稼働条件が不明な場合には有効にしないでください。** `DISCORD_SINGLE_PROCESS=true` は運用者による専用・排他運用の確認であり、他プロセスを検出・停止する機能ではありません。ID の一致だけで他プロセスの所有権は証明できません。

ローカル開発例（ID は開発専用の実値に置換）:

```dotenv
APP_MODE=development
GUILD_IDS=123456789012345678
DISCORD_DEVELOPMENT_APPLICATION_ID=234567890123456789
DISCORD_SINGLE_PROCESS=true
DISCORD_DELETE_COMMANDS_ON_SHUTDOWN=true
```

本番例（既存の `APP_MODE` は変更せず、開発専用 ID は設定しない）:

```dotenv
DISCORD_DELETE_COMMANDS_ON_SHUTDOWN=false
DISCORD_SINGLE_PROCESS=false
```

開発用の値と両フラグは完全一致だけを許可します。専用 ID と READY の Application ID が不一致・欠落の場合も削除しません。削除を要求していて安全条件を満たさない場合は `reason=unsafe_configuration` です。ブランチ名やタグでは判定しません。終了時削除の有無は起動時同期に影響しません。

SIGINT / SIGTERM で同期・再試行と処理中の操作を止め、Session を閉じる前に別の context で削除します。停止全体は8秒、削除は残り時間の半分か3秒の短い方までです。最後に同期成功した Guild ごとの応答にある管理対象 ID だけを使います。送信結果が不明な Guild は除外します。一覧を全削除したり、空の PUT を送ったりしません。[404 / 10063](https://docs.discord.com/developers/topics/opcodes-and-status-codes#json-json-error-codes) は削除済みとして扱います。429 や時間切れの場合、残りは次回起動時の同期に任せます。SIGKILL・OOM 時にも削除は保証されません。

## 切り戻し

新 Bot の単独停止を確認し、記録した定義・権限と旧版の互換性を確認してから旧版だけを起動します。旧版の個別登録では新版の追加分が残る可能性があります。差分は管理者が整理し、権限を再確認してください。コマンド同期のために DB を復元したり、取引を再投入したりする必要はありません。

## ローカル検証

`go test -race ./cmd/server ./interfaces` で模擬 REST・Gateway、設定変更中の操作、再試行、停止順序を確認します。外部の Discord には接続しません。

実際の起動処理から SIGTERM までを DB 接続込みで確認する場合だけ、ループバックの使い捨て MariaDB に空の `sfs` を作り、`db/schema.sql` を適用します。`SFS_DB_SECRET_TEST_HOST=127.0.0.1:<port>`、`SFS_DB_SECRET_TEST_USER=fixture`、`SFS_DB_SECRET_TEST_FILE` にテスト用パスワードファイルのパスを設定し、`SFS_COMMAND_TEST_MARIADB=true go test -race -count=1 -run '^TestServerSIGTERM$' ./cmd/server` を実行します。通常のワーカーが起動するため既存の DB は使わないでください。
