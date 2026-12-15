# SFSのDB接続パスワード設定

Bot（`cmd/server`）と競馬管理CLI（`cmd/racing` の共通DB接続）は
`DBUSER`、`DBHOST`、DB名 `sfs` を従来どおり使用する。

| DBPASSWORD_FILE | DBPASSWORD | 動作 |
| --- | --- | --- |
| 空・未設定 | 非空 | 従来方式（値を変更しない） |
| 非空 | 空・未設定 | 指定ファイルを直接読む |
| 非空 | 非空 | 設定競合としてエラー |
| 空・未設定 | 空・未設定 | 設定不足としてエラー |

ファイルは通常ファイル（シンボリックリンクの参照先を含む）で、最大64 KiB（改行込み）。
末尾のCR/LFのみ除去し、空白を保持する。空・埋め込み改行・NUL・読取不能はエラーとし、
環境変数へのフォールバックや再設定は行わない。設定エラーにパスワードやファイルパスを含めない。
Botは設定エラーなら起動を中止する。一時的なDB接続障害時の起動時Pingとワーカーの再試行は変更しない。

開発用Compose、Makefileの開発用DB操作は従来のDBPASSWORD方式のまま。
明示的な `RACING_DB_DSN` は隔離・保守DB向けの独立した上書き設定として維持する。
正式マイグレーターの `MIGRATION_DB_PASSWORD_FILE` も変更しない。

## 本番移行（別リポジトリ・別PR）

1. SFSの対応PRをdevelopに取り込み、正式リリースで対応済みイメージのdigestを確認する。
2. FEATO-org/it-infrastructure-server の `deploys/app/compose.yml` で当該サービスの
   `DBPASSWORD` を削除し、次の差分を適用する。他の設定・ネットワークは維持する。
3. 既存の外部Secret `mariadb_app_password` を再利用する。MariaDBのユーザー・Secret・
   スキーマ・Volume・権限は変更しない。Secretは必要なサービスだけに配布し、
   distroless/nonrootが読めるマウント権限を隔離Swarmで確認する。
4. デプロイスクリプト、環境変数テンプレート、運用文書、versions.mdを確認する。
   他サービスの環境設定は削除しない。適用前に旧digestと旧Compose、旧認証経路を確保する。
5. 承認を得てデプロイし、サービスのEnvにDBPASSWORDが存在しないことを値を表示せず確認する。
   起動時の `database job=startup_ping status=ok` と代表的な機能、再試行・ログを確認する。
   Secretの内容、DSN、全環境変数のダンプを出力しない。

```yaml
services:
  sfs-discord-server:
    # 正式リリースの対応済みdigestを別途指定
    environment:
      DBUSER: ${MARIADB_USER:-app}
      DBHOST: system_mariadb:3306
      DBPASSWORD_FILE: /run/secrets/mariadb_app_password
    secrets:
      - source: mariadb_app_password
        target: mariadb_app_password
secrets:
  mariadb_app_password:
    external: true
```

旧イメージはDBPASSWORD_FILEを認識しないため、切り戻しは旧digest・旧Compose・旧認証経路を
一体で復元する。Swarmの自動ロールバックでイメージと環境設定・Secretの組が一致することを
隔離環境で検証する。切り戻し不要の判断後に暫定DBPASSWORDの保管・配布を廃止する。
既存Secretが実DBの認証情報と一致していることが前提であり、Secretの再利用だけでは
過去のパスワード不一致は自動解消されない。本PRでは本番変更を行わない。

## 検証

[SystemUser登録の統合テスト](system-user-registration.md)は下記のパスワード試験とは異なり、専用の空DBを使う。

通常のCIでGoテスト・vet・ビルド・コンテナビルドを確認する。

隔離MariaDB（DB名sfs、使い捨てテストユーザー、CREATE TEMPORARY TABLES権限、
loopbackのみの公開ポート）を準備し、テスト専用パスワードをファイルに格納して実行する。
本番DB・本番Secretは使用しない。

```sh
SFS_DB_SECRET_TEST_HOST=127.0.0.1:13306 \
SFS_DB_SECRET_TEST_USER=app \
SFS_DB_SECRET_TEST_FILE=/path/to/disposable-test-password \
go test -count=1 -run '^TestDBPasswordMariaDB$' ./config
```

環境変数方式・ファイル方式の両方でPing、接続先、接続単位の一時テーブルへの書き込みと読み取りを確認する。
テスト環境変数未指定時はスキップする。永続テーブルを作成・変更しない。

追加でLinuxの隔離Docker環境では、テストバイナリをCGO_ENABLED=0でビルドし、
本番と同じdistrolessイメージのnonrootユーザーで実行できる。テスト用ファイルのみを
UID 65532で読める権限でマウントし、loopbackの隔離DBへhost networkで接続する。
本番環境では実行しない。

```sh
CGO_ENABLED=0 go test -c -o /tmp/sfs-config.test ./config
docker run --rm --network host --user 65532:65532 \
  --mount type=bind,src=/tmp/sfs-config.test,dst=/probe,readonly \
  --mount type=bind,src=/path/to/disposable-test-password,dst=/run/secrets/test-password,readonly \
  -e SFS_DB_SECRET_TEST_HOST=127.0.0.1:13306 \
  -e SFS_DB_SECRET_TEST_USER=app \
  -e SFS_DB_SECRET_TEST_FILE=/run/secrets/test-password \
  --entrypoint /probe gcr.io/distroless/static-debian11 \
  -test.run '^TestDBPasswordMariaDB$' -test.v
```

実際のSwarm Secretマウントの権限確認は後続のインフラPRで実施する。
