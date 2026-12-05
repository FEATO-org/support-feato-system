# SFS 本番DBマイグレーション設計（提案）

状態: マイグレーター初期実装・設計レビュー待ち。ローカル空DBでの初回適用・verify・再plan成功（利用者報告）。正式GHCR公開の実装あり（Workflow実行未検証）。インフラ側の本番実行経路・本番適用は未完了。

## 1. 背景と目的

SFSの正式コンテナ公開とSwarmへの配備は分離されている。現行の本番イメージはDistrolessであり、起動時にDBスキーマを変更しない。Makefileの `migrate` / `migrate.dry` は `db/schema.sql` と mysqldef を使用するが、本番での安全な実行経路は未整備である。競馬運用文書には旧レプリカ停止、バックアップ、差分確認、適用の順序が既に記載されている。本設計はこれをSFS共通の本番運用に具体化する。

競馬ワーカーの `failure=database` はマイグレーション不足と断定できない。現行の分類ではMySQL 1054/1146は `schema` であり、認証、DBの存在、権限等も切り分ける必要がある。

非目標: SFS本体のDB接続契約（DBUSER、DBPASSWORD、DBHOST、sfs）や既存データモデルの変更、DBエンジンの変更、起動時の自動DDL、GitHub-hosted runnerからの本番DB接続、MariaDBポートの公開。

## 2. 採用方針

- 正本は引き続き `db/schema.sql`。sqlcの生成と実DBへの適用を区別する。
- 本番Botと分離した明示実行の一回限りのマイグレーションジョブを使用する。リリース公開はDBを書き換えない。
- SFSリポジトリはスキーマ、実行ツール、検証・配布物を管理する。インフラリポジトリは本番ジョブの実行、ネットワーク、Secret、バックアップ、Botの切替を管理する。
- 正式版のデプロイ操作をマイグレーションの承認とし、インフラ側でplan・停止・バックアップ・再plan・apply・verifyを自動実行する。mysqldefが生成するDDLの種類は制限しない。正式版のスキーマレビューが破壊的変更の事前確認となる。

### 方式比較

| 方式 | 評価 |
| --- | --- |
| Bot起動時にDDL | 非採用。再起動・複数タスク・自動ロールバックと競合する |
| 管理端末のmake migrate | 開発・緊急用。本番のネットワーク到達性とツール版を保証しにくい |
| 専用Swarmジョブ | 推奨。既存の非公開DBネットワーク・Secretを使い、実行主体と版を限定できる |

## 3. リリース成果物と再現性

実装段階では同一の正式リリース対象SHAからBotイメージと専用マイグレーターイメージ（Botと同じGHCRパッケージの別タグ）を生成する。マイグレーターには対象のschema.sql、固定版のmysqldef、最小限の実行ラッパーを含める。ツール取得元・版・SHA-256または検証可能なdigestを固定し、実行時にダウンロードしない。現行のセットアップスクリプトはv0.17.11を指定するが、MariaDB導入版に対する互換性は未検証であり、v0.17.11での空DB検証は成功しており、既存DBとの差分更新とCI検証を継続する。現行MakefileのCLIオプションを新しい版に無検証で移植しない。

正式バージョン、ソースSHA、Bot digest、マイグレーターdigest、schema.sqlのSHA-256、ツール版を対応付ける。既存のリリース制御、予約、Resume、タグの上書き禁止を維持し、必要な成果物が揃わない状態では配備可能としない。可変タグmain/latestだけで本番マイグレーション対象を決めない。初期導入で既発行版を扱う場合は正式タグ/SHAから固定したスキーマと検証済みツールを使う別途承認の保守手順とし、既存の正式成果物を付け替えない。

## 4. 本番実行環境

Swarm Managerから、既存の database-network にだけ所属する一時サービス（1タスク、再起動なし、ポート公開なし）を起動する。standaloneのdocker runが非attachableなoverlayへ参加できる前提を置かない。replicated-job対応の実際のEngine版を確認し、非対応時はreplicatedの単発タスクと終了状態の確認を検証する。Docker socketをジョブに渡さない。ログと終了結果を回収後、一時サービスを削除する。Secret、DB、Volumeは削除しない。

DB名sfs、ホストsystem_mariadb、ポート3306は現行構成に合わせる候補とし、実DBで名前、接続先、ユーザーの認証と権限を確認する。マイグレーターではホストとポートを別々に扱う。BotのDBHOST契約は変更しない。

BotのDBユーザーに追加のDDL権限を常設しない。マイグレーション専用ユーザーとSwarm Secretを推奨し、必要なDDL・メタデータ参照権限を隔離DBで特定して対象sfsに限定する。初回DB作成やGRANTはDB管理者の別作業とする。既存mariadb_app_passwordを利用する暫定手順は実際の権限とリスクを確認した場合に限る。root Secretを通常ジョブへ渡さない。ジョブはSecretファイルを読み、採用ツールで確認済みの安全な認証経路（例: プロセス内のMYSQL_PWD）を使う。秘密を引数、サービス環境設定、ログ、Git、Artifacts、シェルトレースに出さない。Bot側の既存環境変数方式は本設計では変更しない。

## 5. 実行契約

| モード | 動作 |
| --- | --- |
| preflight | 認証・接続先・DB存在・MariaDB版・実行権限・対象版を照合。DDLなし |
| plan | mysqldefのdry-runを実行し、適用候補SQLと計画ハッシュを保存。DDLなし |
| apply | 承認済みplan、対象版、対象DB、バックアップ記録を照合し、再計画が一致した場合だけ実行 |
| verify | 実スキーマの差分が空であること、必要な制約・データ整合・代表クエリを確認。DDLなし |

初期実装は下記のローカル手順で実行できる構成とした。preflightは接続・DB・MariaDBエンジンを確認するが、DDL権限の完全性は保証しない。verifyはスキーマ差分ゼロの確認までを実装し、金融データ等の業務整合性検証は別途必要。applyは事前承認したSQLのみを、接続を維持したDBロックの下で実行する。非協調のDDLやBotの書き込みはロックで防げないため、保守停止は必須。バックアップIDと書き込み停止の入力はインフラ側の自動処理または運用者による確認で渡す。

## 6. 本番配備順序

1. 正式版・digest・schema hashを固定し、現行Bot版とDBの状態を記録する。DB認証/権限の不備やDB未作成を先に解消する。初回作成と既存DBの更新を混同しない。
2. preflight、初回planを実行する。DDLのロック時間・容量・互換性を評価し、保守時間と切り戻し方を決定する。
3. 競馬の新規受付を停止し、拘束・未精算券・管理/配送ジョブを照合する。全Botレプリカと旧CLIなどの書き込みを停止する。ジョブが重複しないよう運用ロックを取得し、再実行・並行デプロイを禁止する。ロックの実装は管理側の排他とDB側の協調ロックの実効性を検証して決める（短命の別接続でGET_LOCKするだけでは不可）。
4. 整合性のあるsfsバックアップを取得し、隔離先への復元可能性を確認する。バックアップ後にplanを再取得し、固定された正式版の差分ハッシュを自動承認する。
5. applyを一回実行し、終了を確認する。DROP、型縮小、制約変更を含め、mysqldefが生成するDDLをすべて許可する。データ消失はあり得るため、正式リリースのレビューとバックアップを必須とする。任意SQL入力やmysqldefで表現できないデータ変換は対象外。
6. verifyで差分ゼロ、スキーマ制約、バックアップ前後の主要データ（口座、券、台帳、番組、結果、receipt、配送・管理状態）の保持と整合を確認する。
7. インフラ側で固定digestのBotに切替え、DB接続、競馬ワーカー、Discord管理機能を確認し、受付を明示的に再開する。運用記録を残す。

通常のSwarm start-first更新は非互換DDLの前後で旧・新タスクを並行稼働させるため、そのまま使わない。保守停止と全旧タスクの終了を確認してから切替える。既存deploy_swarm.shのinfra/app/system順を一律変更するのではなく、既設MariaDBが健全であることと、SFSのマイグレーションゲートをインフラ側の後続PRで設計する。初回構築はDB準備を先行する。

## 7. 障害・ロールバック

MariaDBのDDLは複数文全体の原子的なロールバックを保証しない。apply失敗時はBotを停止したまま実DBを再調査し、残差分とデータ整合を確認する。自動再試行、無条件の逆DDL、Volume初期化、旧版への自動切替は禁止する。互換性が確認できる場合のみ旧イメージでの復旧を選択する。復元が必要なら承認・復元テスト・バックアップ後に発生した取引の扱いを決める。取引再開後の古いバックアップへの復元は残高や券を失わせるため別途判断する。データ変換が必要な変更は宣言的DDLだけで処理せず、別途レビュー可能な移行手順・再実行条件を用意する。

## 8. 検証計画と受入条件

SFS側CI（隔離DB、テスト用認証情報のみ）:
- 実導入MariaDB版に合わせた空のsfsへの適用と再planゼロ。
- 直前の正式版スキーマおよび代表データからの更新、再実行、主要クエリと残高・台帳整合の確認。
- 認証失敗、権限不足、DB不在、破壊的差分、planの変更、部分失敗、同時実行、秘密非出力の負のテスト。
- sqlc生成との整合、Goテスト、マイグレーターのビルドとdigest/schema hash照合。

インフラ側検証（隔離Swarm）:
- 非公開overlay上のDNS・DB接続、Secretの読み込み、単発実行の終了コード回収と掃除。
- Bot停止・適用・検証・再開、途中失敗時にBotを再開しないこと。
- バックアップ復元、旧版との互換性判断、マイグレーションとデプロイの排他。

初回の本番適用は正式版のデプロイ操作による承認を必要とする。受入条件は空DB・既存DB・再適用の検証成功、破壊的変更を含む生成DDLの適用、版の固定、秘密非出力、失敗時停止、復元確認。今回のPRでこれらを実施したとは扱わない。

## 9. 後続作業

1. SFS側: 初期マイグレーターのローカル実DB検証、採用mysqldef版の互換性確定、正式リリースへの成果物追加のWorkflow検証、業務整合性検証の追加。
2. インフラ側: 単発Swarmジョブと専用Secret、DB権限、バックアップと保守停止、固定digestによるデプロイゲート。
3. 両リポジトリの隔離環境検証後、管理者の承認で初回適用。

DBの現存状態、利用者権限、現行Engine版、採用ツール版、旧版スキーマの取得可能性、許容保守時間は未確定。実際の障害復旧はDB接続とスキーマ状態の診断を先行する。


## 10. 初期実装とローカル検証

実装ファイルは `cmd/migration/main.go`、`cmd/migration/main_test.go`、`Dockerfile.migration`。BotのDockerfile、DB接続、既存Makefileは変更しない。CIではGoテストおよび専用イメージの非公開ビルドを実施する設定を追加した。正式リリースWorkflowでは同一SHAからマイグレーターをビルドし、Botの公開処理より先にGHCRへ公開する。

mysqldef v0.17.11のタグ付きソースで `MYSQL_PWD`、`--dry-run`、`--enable-drop-table`、`-P` と出力形式を確認した。ビルド時にGo moduleのバージョンを固定しsumdbを使用する。起動時もバイナリのGo build metadataを照合する。既存版を初期検証の基準とする。MariaDB 13.0.2で空DBへの適用は確認済み（利用者報告）。既存DBからの更新は未確認。

実行するDDLはmysqldefのdry-runで生成し、対象DB・接続先・サーバー識別情報・認証アカウント・対象ソースSHA・スキーマSHA-256・ツール版と合わせたSHA-256で承認する。DROP候補を見落とさないためdry-runでだけ `--enable-drop-table` を指定し、mysqldefの直接applyは呼ばない。DDL種類の制限を撤廃し、生成されたSQLバッチを改変せず、ハッシュ照合後にロックを維持した同一接続で実行する。複合ALTER、型変更、DROP等も対象となる。外部からSQLを入力する機能は設けない。不明なdry-run形式やSkipped出力は拒否する。データ消失やロック時間は正式版レビューで評価する。接続先は単一MariaDBサーバーに固定すること（複数バックエンドや接続先の切替には未対応）。

### 設定

| 環境変数 | 用途 |
| --- | --- |
| MIGRATION_DB_HOST | DBホスト名（必須、ポートを含めない） |
| MIGRATION_DB_PORT | ポート（既定3306） |
| MIGRATION_DB_USER | DBユーザー（必須） |
| MIGRATION_DB_PASSWORD_FILE | パスワードファイル（必須、nonrootから読めること） |
| MIGRATION_APPROVED_PLAN | plan出力のplan_sha256（apply必須） |
| MIGRATION_EXPECTED_REVISION | 承認対象の40桁SHA（apply必須） |
| MIGRATION_BACKUP_ID | バックアップ運用記録ID（apply必須） |
| MIGRATION_WRITERS_STOPPED | yes（apply必須、書き込み停止の明示確認） |

DB名は既存SFSと同じsfsに固定。接続のTLS設定は現行の内部ネットワーク利用を想定しpreferredであり、TLS必須化は別途検討する。

### ローカルの空DBで検証

以下は本番ではなく使い捨てのローカルDB用。パスワードもテスト専用。事前にPRブランチをcheckoutする。

```bash
go test ./cmd/migration

revision=$(git rev-parse HEAD)
git archive "$revision" | docker build -f Dockerfile.migration \
  --build-arg GO_VERSION="$(git show "$revision":.go-version)" \
  --build-arg SOURCE_REVISION="$revision" \
  -t sfs-migration:local -

docker network create sfs-migration-test
docker run -d --name sfs-migration-db --network sfs-migration-test \
  -e MARIADB_ROOT_PASSWORD=local-test-root \
  -e MARIADB_DATABASE=sfs -e MARIADB_USER=app \
  -e MARIADB_PASSWORD=local-test-password mariadb:13.0.2
# DBの初期化完了を確認してから進む。
docker logs sfs-migration-db

secret_dir=$(mktemp -d)
printf '%s' local-test-password > "$secret_dir/password"
chmod 0444 "$secret_dir/password"

migration() {
  docker run --rm --network sfs-migration-test \
    -e MIGRATION_DB_HOST=sfs-migration-db \
    -e MIGRATION_DB_USER=app \
    -e MIGRATION_DB_PASSWORD_FILE=/run/secrets/db_password \
    --mount "type=bind,src=$secret_dir/password,dst=/run/secrets/db_password,readonly" \
    "$@"
}

migration sfs-migration:local preflight
migration sfs-migration:local plan
```

出力SQLが期待するDDLであることと、plan_sha256を確認する。空の使い捨てDBに限り、バックアップ記録IDをlocal-emptyとする。実DBでは取得済みかつ復元検証済みのバックアップを使用する。

```bash
# plan出力の64桁ハッシュを設定
approved='<plan_sha256>'
migration \
  -e MIGRATION_APPROVED_PLAN="$approved" \
  -e MIGRATION_EXPECTED_REVISION="$revision" \
  -e MIGRATION_BACKUP_ID=local-empty \
  -e MIGRATION_WRITERS_STOPPED=yes \
  sfs-migration:local apply
migration sfs-migration:local verify
migration sfs-migration:local plan
```

期待値: applyが成功し、verifyと再planの差分が空になる。続けて旧スキーマと代表データからの更新、誤パスワード、間違った承認ハッシュ、破壊的差分、同時実行を隔離環境で確認する。旧スキーマは実際の旧正式タグから取得する。v0.17.11で現行スキーマのCHECK制約やMariaDB固有の出力を正しく扱えるかを重点確認し、問題がある場合はツール版の更新と出力契約のテストを先行する。

テスト環境の削除は対象が上記の使い捨て環境であることを確認してから行う。

```bash
docker rm -f -v sfs-migration-db
docker network rm sfs-migration-test
rm -f "$secret_dir/password"
rmdir "$secret_dir"
```

正式イメージ公開はWorkflowに組み込んだが、復元手順・インフラ側の自動化の実機確認・業務データの整合性検証が未完了であるため、本番適用は別途承認する。


### ローカル実行記録（2026-12-05、利用者報告）

- 対象SHA: `9bb3b189273535d76af579a9fb7f172b58579b83`
- schema SHA-256: `7a1ace3656ffea1d0c471cbcd8b61be2ddd9b995fc1ef9d83b4309df8b7be20a`
- MariaDB: 13.0.2-MariaDB-ubu2604、mysqldef: v0.17.11。
- イメージビルド、plan、プレースホルダー承認値の拒否、空DBへのapply、独立verify（schema_diff=empty）、再plan（Nothing is modified）が成功したと報告された。
- 既存データ保持・有効形式の誤った承認ハッシュ・破壊的差分・同時実行の実機検証は未確認。この記録はDDL制限撤廃前の実装に対するもので、新しいバッチ実行方式の実機検証は未実施。

## 11. 正式GHCR公開の実装

既存のBotパッケージ `ghcr.io/feato-org/support-feato-system` に、マイグレーター専用の不変運用タグを追加する。

- `migration-YYYY-MM-DD.N`
- `migration-sha-<40桁SHA>`

Botの正式タグ、SHAタグ、main/latestの意味を変えない。マイグレーター用の可変タグは作らない。専用イメージのOCIラベルには正式バージョン、リリース対象SHA、コンポーネント種別、schema SHA-256を入れる。PublishのJob Summaryでタグとdigest固定参照を記録する。既存GitHub Release本文の厳密な検証形式を維持するため、本文には追記せず、正式版から対応するマイグレータータグを特定する。

既存の予約を検証して対象SHAを確定した後、同一SHAから専用OCIアーカイブをビルドし、検証済みアーカイブを公開ジョブに渡す。マイグレーターの版タグ・SHAタグを検証してから既存Bot公開処理へ進む。Resumeでは一致する既存manifestを再利用し、不足タグだけ補う。不一致・計画後のdigest変更では停止する。Dry-runでは公開しない。専用Dockerfileがない旧リリースは従来どおり扱う。公開は複数タグにまたがるため原子的ではなく、途中失敗でマイグレーターだけ公開済みになる場合は同じ正式版のResumeを使う。既存のリリース制御スクリプトの取得元を保持し、新しい補助スクリプトはmain上のWorkflow実行SHAから取得する（Resume対象SHAから任意の公開コードを実行しない）。

このPRの公開Workflowは未実行。既存Bot公開との統合、GitHub APIの一時的な不整合、Registryの競合、正式Releaseへの専用成果物の追加記録方式などは実行結果を確認する。インフラ側は公開済みの固定digestとスキーマhashを照合して利用する。

## 参照

- [現行リリース運用](release.md)
- [競馬運用・P5からの移行](racing/operations.md)
- [スキーマ](../db/schema.sql)、[Makefile](../Makefile)、[Dockerfile](../Dockerfile)、[mysqldefセットアップ](../tools/setup-mysqldef.sh)
- [sqldef公式](https://github.com/sqldef/sqldef)、[Docker overlay](https://docs.docker.com/engine/network/drivers/overlay/)、[Docker Secret](https://docs.docker.com/engine/swarm/secrets/)
