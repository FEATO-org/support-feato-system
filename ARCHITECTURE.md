# アーキテクチャ

`cmd/server` が依存関係を明示的に組み立て、Discord接続とEEW受信の起動・終了を管理する。`interfaces` はDiscordイベントとP2P地震情報を受信し、外部DTOをアプリケーションのデータへ変換する。`usecase` はダイス、キャラクター、システムユーザーの処理を機能別に提供し、`domain` はモデルと永続化契約を保持する。`infrastructure` は名前生成ライブラリとDBアクセスを実装し、`db/sqlc` は生成済みSQLを提供する。

依存は原則としてアダプターからユースケース、ドメインへ向ける。外部ライブラリの具体型をドメインに導入しない。新しい機能は必要なユースケースを追加し、Discordコマンドの入力・応答を `interfaces/discord_command.go` に登録する。認可、公開範囲と障害時の判断は [Discordコマンドの権限と応答](docs/discord-commands.md) を参照。永続化や外部サービスは利用側が必要とする契約を定義し、実装を `infrastructure` に置いて `cmd/server` で接続する。

依存の組み立ては手動で行う。旧Wire定義は空で生成コードも使用されておらず、この規模ではコード生成が不要である。EEWは `interfaces` の受信とDTO変換、`usecase` の状態管理・通知判断、`infrastructure` のDiscord通知に分かれる。通知処理は直列化して重複を防ぐ。詳細は [EEW.md](EEW.md) を参照。

## サーバーの起動と終了

1. `cmd/server` の `run` で SIGINT / SIGTERM を受け、起動設定を一度だけ読む。設定不備・初期化失敗は秘密値を含めず呼び出し元に返す。DDL は実行しない。
2. `server.serve` は DB の接続確認（5秒）と金融 reconcile を並行して開始する。DB 一時障害・Gateway 障害・コマンド登録失敗は別々に扱う。Gateway の再接続は SDK 任せにせず取消可能なループを一つだけ使う。
3. 初めて有効な READY を受けたら通常・Racing ハンドラーを準備し、管理ジョブ・配送・EEW を開始する。受付開始後に `commandOwner.run` で登録する。再接続でこれらを二重起動しない。READY の Bot ユーザー ID と Application ID は別々に取得し、後から書き換わる State に依存しない。
4. シグナルで受付を止め、同期を含むワーカーと処理中の要求を取り消して完了を待つ。最後に Discord セッション、DB の順で各1回解放する。停止期限・障害時の手順は[運用手順](docs/racing/operations.md#サーバーの設定と停止)を参照。

## Discord コマンドの所有範囲

`interfaces.DiscordCommand` は定義と要求ごとのハンドラーを組にする。`cmd/server/commands.go` で通常コマンドに `RacingAdminCommand()` と `RacingDiscordCommands()` を加え、種別・名前で一意なレジストリを構築する。コンポーネント・モーダルは CustomID で別に処理する。Racing の設定・権限の確認は登録状態と独立している。サブコマンドの追加は既存定義と該当ハンドラーを更新する。

`commandSync` が Guild スコープの唯一の書き込み元。起動時と対象変更時に既存定義を確認し、対象 Guild を先に一括同期する。並行の登録タイマーや通常終了時の全削除はない。同期成功時に確認した ID はプロセス内だけで管理し、再起動時は全許可 Guild を再同期する。

開発専用かつ単独稼働を明示した場合だけ、全ワーカー停止後、Session を閉じる前に期限付きで所有 ID を削除する。設定・権限への影響と再試行・停止条件は[コマンド同期の運用手順](docs/discord-command-sync.md)を参照。

## 検証

新機能のレビューでは[セキュリティ受入条件](docs/security/README.md)に沿って、実行権限と公開先、再送時の整合性、隔離試験の結果、復旧条件を確認する。

検証: `go test ./...`、`go vet ./...`、`go test -race ./...`、`go build ./...`。外部サービスやMariaDBの実接続には別途環境が必要。
