# SystemUser登録とMariaDB統合テスト

`/create-system-user` は新規登録専用。登録済みのDiscordユーザーに別のGuildを追加する操作にはしない。
ユーザー・新しいGuild・関連行を同じトランザクションに保存し、コミット成功後にだけ入力モデルへ採番結果を反映する。
失敗時は結果を `nil` とし、入力とそのGuild一覧を変更しない。コミットの応答自体が失われた場合はDB上の成否が不明なので、再登録の前に保存状態を照合する。

新規Guildの `sheet_id` は未指定ならSQLの `NULL`、指定があればその値を保存する。
既存Guildの名前・シートIDは上書きせず、保存済みの情報を返す。
Botの共通DB設定では日時列を `time.Time` に変換しないため、登録用のsqlcクエリでは必要な4列だけを読む。

## 隔離DBで実行する

本番・共有環境の接続情報は使わない。使い捨てのMariaDBをループバックだけに公開し、
新規の `sfs_system_user_test_*` DBにリポジトリの `db/schema.sql` をそのまま適用する。
以下はリポジトリ直下からの準備例。ポート13364が空いていることを確認しておく。

```sh
(
  set -eu
  pw=$(openssl rand -hex 20)
  cid=$(docker run -d --rm -p 127.0.0.1:13364:3306 \
    -e MARIADB_RANDOM_ROOT_PASSWORD=1 \
    -e MARIADB_DATABASE=sfs_system_user_test_64 \
    -e MARIADB_USER=fixture -e MARIADB_PASSWORD="$pw" mariadb:11.8)
  trap 'docker stop "$cid" >/dev/null' EXIT
  for n in $(seq 1 60); do
    if docker exec "$cid" healthcheck.sh --connect --innodb_initialized >/dev/null 2>&1; then break; fi
    sleep 1
  done
  docker exec -i "$cid" sh -c \
    'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -u "$MARIADB_USER" "$MARIADB_DATABASE"' < db/schema.sql
  export SFS_SYSTEM_USER_TEST_DSN="fixture:$pw@tcp(127.0.0.1:13364)/sfs_system_user_test_64"
  go test -race -mod=readonly -count=20 -shuffle=on -run '^TestSystemUser' ./infrastructure
)
```

- DSNはパラメーターなしのTCP、IPアドレスはループバックに限る。アプリの環境変数は読まない。
  テストは専用DB名、MariaDB、対象3表のInnoDBと空状態、同じテストの多重起動がないことを確認する。
- 準備済みDBでの試験には、対象表への `SELECT`・`INSERT`・`DELETE` と同じユーザーの実行中SQL件数の参照を使う。
  テスト自体はDDLを実行せず、各ケース終了時に合成IDのデータだけを削除する。異常終了時は使い捨てDBを作り直す。
- 通常CIは `SFS_SYSTEM_USER_TEST_DSN` 未設定のため接続先ガードの単体テストだけを実行し、実DBテストは明示的にスキップする。
  `go test -v -run '^TestSystemUser' ./infrastructure` で区別できる。

## 検証結果と残る問題

MariaDB 11.8.9、InnoDB、既定のREPEATABLE READで実施。登録用とは独立した接続からユーザー・Guild・関連行を照合した。

- 通常登録、既存Guildの再利用、複数Guildへの登録、名前・シートID・採番結果の一致を確認した。
- 2個目の関連行で主キー重複（1062）、関連行挿入中のcontext取消、参照先Guildの並行削除で登録を失敗させた。いずれも部分行は残らない。並行削除は既定でスナップショット競合（1020）、登録側をREAD COMMITTEDにすると外部キー違反（1452）になった。
- 並行登録では、既存ユーザー8人を置き、空のGuild表に試験用トランザクションで挿入待ちを作る。2接続の待機箇所を確認後に解放した。既存ユーザーは、空の `TEXT UNIQUE` 索引で別ユーザー同士が先に競合するのを避けるために置く。アプリにはロックを追加していない。

| 同じ未登録Guildへの2件の登録 | 確認した待機箇所 | 成功 / 失敗 | 追加されたユーザー / Guild / 関連行 |
| --- | --- | --- | --- |
| 同じユーザー | Guild挿入・ユーザー挿入 | 1 / 1（1062） | 1 / 1 / 1 |
| 異なるユーザー | 両方ともGuild挿入 | 2 / 0 | 2 / **2** / 2 |

`-race` を付けて100回ずつ実行し（固定シード50回・別シード50回）、両条件で毎回表の結果を再現した。競合を意図的に作った試験であり、通常運用での発生率ではない。
`guilds.discord_id` に一意制約がないため、別ユーザーが両方とも未登録と判定すると同じGuildが2行できる。この重複は未解決で、以後の検索先も一意に決まらない。

## 別Issue案：Guildの重複監査と一意制約の導入

1. 読み取り専用でDiscord IDごとの重複、名前・シートIDの差異、`system_user_guilds` と `tokens` の参照先を監査する。異なるシートIDや認証情報を機械的に統合せず、判断できない組は保留する。
2. 全書き込み元を停止し、バックアップの復元を隔離DBで確認する。旧IDと採用IDの対応、変更前の関連行を退避し、参照の張り替え・複合主キー衝突の解消・重複削除を検証する。一意制約追加と競合時の再取得を組み合わせ、上記試験を「2人が1つのGuildを共有」に更新する。
3. 再開前に参照整合性・件数・シート紐付け・重複ゼロを照合する。不一致なら書き込み停止を保ち、制約とアプリを旧版へ戻し、退避した行・参照を復元して再照合する。再開後に新規更新があれば一括巻き戻しはしない。

この試験ではスキーマ変更・本番データ調査・移行を行わない。
