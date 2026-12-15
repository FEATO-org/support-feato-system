# アーキテクチャ

`cmd/server` が依存関係を明示的に組み立て、Discord接続とEEW受信の起動・終了を管理する。`interfaces` はDiscordイベントとP2P地震情報を受信し、外部DTOをアプリケーションのデータへ変換する。`usecase` はダイス、キャラクター、システムユーザーの処理を機能別に提供し、`domain` はモデルと永続化契約を保持する。`infrastructure` は名前生成ライブラリとDBアクセスを実装し、`db/sqlc` は生成済みSQLを提供する。

依存は原則としてアダプターからユースケース、ドメインへ向ける。外部ライブラリの具体型をドメインに導入しない。新しい機能は必要なユースケースを追加し、Discordコマンドの入力・応答を `interfaces/discord_command.go` に登録する。認可、公開範囲と障害時の判断は [Discordコマンドの権限と応答](docs/discord-commands.md) を参照。永続化や外部サービスは利用側が必要とする契約を定義し、実装を `infrastructure` に置いて `cmd/server` で接続する。

依存の組み立ては手動で行う。旧Wire定義は空で生成コードも使用されておらず、この規模ではコード生成が不要である。EEWは `interfaces` の受信とDTO変換、`usecase` の状態管理・通知判断、`infrastructure` のDiscord通知に分かれる。通知処理は直列化して重複を防ぐ。詳細は [EEW.md](EEW.md) を参照。

## サーバーの起動と終了

1. `cmd/server` の `run` で SIGINT / SIGTERM を受け、起動設定を一度だけ読む。設定不備・初期化失敗は秘密値を含めず呼び出し元に返す。DDL は実行しない。
2. `server.serve` は DB の接続確認（5秒）と金融 reconcile を並行して開始する。DB 一時障害・Gateway 障害・コマンド登録失敗は別々に扱う。Gateway の再接続は SDK 任せにせず取消可能なループを一つだけ使う。
3. 初めて有効な READY を受けたら通常・Racing ハンドラーを準備し、管理ジョブ・配送・EEW を開始する。受付開始後に `commandOwner.run` で登録する。再接続でこれらを二重起動しない。READY の Bot ユーザー ID と Application ID は別々に取得し、後から書き換わる State に依存しない。
4. シグナルで受付を止め、同期を含むワーカーと処理中の要求を取り消して完了を待つ。最後に Discord セッション、DB の順で各1回解放する。停止期限・障害時の手順は[運用手順](docs/racing/operations.md#サーバーの設定と停止)を参照。

コマンド同期は #60 で置換する。現行の `legacyCommandOwner` は終了時削除を提供しない。後続の所有者が開発専用 Application・単一プロセス等を確認したときだけ提供できる `commandCleanup` は、明示フラグ・確認済みの開発モード・接続した Application ID の完全一致をさらに要求する。全ワーカー終了後、セッションを閉じる前の専用 context で実行する。失敗・時間切れでも本体の解放を進める。同期が未終了なら削除しない。

## 検証

検証: `go test ./...`、`go vet ./...`、`go test -race ./...`、`go build ./...`。外部サービスやMariaDBの実接続には別途環境が必要。
