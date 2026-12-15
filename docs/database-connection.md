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
Bot はパスワードを起動時に一度だけ解決する。`cannot read DBPASSWORD_FILE` なら
マウント先、通常ファイルかどうか、nonroot の読取権限を確認する。`mutually exclusive` は
両方式の二重指定。いずれも金融ワーカー・Discord 接続の開始前に起動を中止する。

設定の検証後は、5 秒以内の起動時 Ping と金融処理を並行して開始する。
`database job=startup_ping` の失敗だけでは終了せず、ワーカーは再試行する。
**プロセスの起動成功だけを移行成功とみなさない**。`errno=1045` ならファイルを
再指定する前に、接続先・ユーザーと既存 Secret が実際の DB 認証に対応しているかを
管理者が確認する。パスワードの表示や自動変更はしない。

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

通常のCIでGoテスト・vet・ビルド・コンテナビルドを確認する。

### 本番用イメージと使い捨て DB の結合試験

CI で MariaDB 移行試験が選ばれた場合は、空のスキーマへの適用直後に同じ DB を使って次を検証する。
パスワードはテスト専用の固定値（両端の空白・記号・末尾 CRLF を含むファイル）であり、
実環境の Secret や Discord は使わない。イメージの `USER` は上書きしない。

- 本番の起動コマンドをネットワークなしで実行し、ファイルの欠落・読取不可・設定競合で
  起動に失敗することを確認する。起動ログやエラーの本文は CI に転載しない。
- 同じイメージに静的なテストバイナリと読取専用のファイルをマウントする。
  nonroot で環境変数方式・ファイル方式の Ping と一時テーブルの読み書きを確認する。
  Bot にはファイルのパスだけを渡し、模擬 Gateway・コマンド同期・SIGTERM による
  停止までを確認する。DB と模擬 Discord はコンテナ内の loopback に限定する。
- ログへのテスト用の値・パスの混入、平文の環境変数への展開、対象テストのスキップは失敗扱い。

ローカルで再現する場合は Linux/amd64 の隔離 Docker 環境で、同じリビジョンの Bot と
マイグレーターをビルドする。ホスト側にも指定バージョンの Go が必要。DB ポートのホスト公開は不要。
従来どおり `SFS_TEST_BOT_IMAGE` なしで移行スクリプトを使う場合は移行試験のみ行う。

```bash
set -euo pipefail
revision=$(git rev-parse HEAD)
go_version=$(git show "$revision":.go-version)
git archive "$revision" | docker build --build-arg GO_VERSION="$go_version" -t sfs-bot-ci:local -
git archive "$revision" | docker build -f Dockerfile.migration --build-arg GO_VERSION="$go_version" \
  --build-arg SOURCE_REVISION="$revision" -t sfs-migration-ci:local -
SFS_TEST_BOT_IMAGE=sfs-bot-ci:local \
  bash scripts/test-racing-migration.sh sfs-migration-ci:local "$revision"
```

この試験は bind mount を使う。**実際の Swarm Secret の配布先・実効権限、
旧設定を含むロールバックは後続のインフラ PR で別途検証する。**

### DB 接続だけを個別に確認する場合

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

Bot の起動から停止までは、別途 [Discord コマンド同期の隔離試験](discord-command-sync.md) を参照。
