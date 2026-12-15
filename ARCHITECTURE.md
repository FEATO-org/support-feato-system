# アーキテクチャ

`cmd/server` が依存関係を明示的に組み立て、Discord接続とEEW受信の起動・終了を管理する。`interfaces` はDiscordイベントとP2P地震情報を受信し、外部DTOをアプリケーションのデータへ変換する。`usecase` はダイス、キャラクター、システムユーザーの処理を機能別に提供し、`domain` はモデルと永続化契約を保持する。`infrastructure` は名前生成ライブラリとDBアクセスを実装し、`db/sqlc` は生成済みSQLを提供する。

依存は原則としてアダプターからユースケース、ドメインへ向ける。外部ライブラリの具体型をドメインに導入しない。新しい機能は必要なユースケースを追加し、Discordコマンドの入力・応答を `interfaces/discord_command.go` に登録する。永続化や外部サービスは利用側が必要とする契約を定義し、実装を `infrastructure` に置いて `cmd/server` で接続する。

依存の組み立ては手動で行う。旧Wire定義は空で生成コードも使用されておらず、この規模ではコード生成が不要である。EEWは `interfaces` の受信とDTO変換、`usecase` の状態管理・通知判断、`infrastructure` のDiscord通知に分かれる。通知処理は直列化して重複を防ぐ。詳細は [EEW.md](EEW.md) を参照。

検証: `go test ./...`、`go vet ./...`、`go test -race ./...`、`go build ./...`。外部サービスやMariaDBの実接続には別途環境が必要。

## ユーザー登録と旧 Google OAuth の境界

Bot・管理 CLI・テストに Google の認可を始める処理はない。起動時の設定読み込みは #65 で終了しており、開発用 Compose と Dev Container にも Google の認証ファイルは不要。

| 対象 | 利用箇所と判断 |
| --- | --- |
| `NewOauth2`、`NewOauth2Interfaces` | 設定読込の単体テスト以外に利用がなく、固定 state の認可処理・専用依存とともに廃止。 |
| `NewTokenRepository`、`model.Token`、`NewGuildRepository` | 独立した保存処理を呼ぶ箇所がないため、契約・実装と不要な sqlc クエリを廃止。トークンの所有者規則を新たに決めない。 |
| `model.Guild`、`SystemUserRepository` | [`/create-system-user`](docs/system-user-registration.md) が使用。`CreateSystemUser`、`FindRegistrationGuild`、必要時の `CreateGuild`、`CreateSystemUserGuild` を同じトランザクションで実行する。 |
| `guilds`、`tokens` と外部キー | 既存データと移行互換性のため DDL・移行手順・スキーマ由来の sqlc 型を維持。Bot と CLI は旧 `tokens` を読み書きしない。競馬の確認操作は別の `racing_discord_prompts` を使う。 |

開発用 Compose はプロジェクト全体をマウントするため、作業ツリーに秘密ファイルを置かない。別管理の Swarm に旧 Google Secret のマウントが残る場合は、利用サービスと切り戻し先を確認してからインフラ側で別途見直す。Discord と [DB の認証設定](docs/database-connection.md) は引き続き必要。

再導入時は所有者・必要な権限・保管と失効の方針を先に決める。設定は利用時に読み、失敗は呼び出し元に返す。SDK 型は `infrastructure` に閉じ、リクエストごとに context と通信期限を指定する。推測困難な state をセッションごとに発行し、有効期限内の一致を確認して一度だけ消費する。秘密値・認可コード・トークンはログや応答に含めない。
