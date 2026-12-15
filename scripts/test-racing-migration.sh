#!/usr/bin/env bash
# Run only against a disposable Docker network and MariaDB container.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
image="${1:?migration image required}"
revision="${2:?source revision required}"
db_image="${SFS_TEST_MARIADB_IMAGE:-mariadb:13.0.2}"
suffix="$$-$RANDOM"
network="sfs-migration-test-$suffix"
db="sfs-migration-db-$suffix"
tmp="$(mktemp -d)"
cleanup() {
  docker rm -f "$db" >/dev/null 2>&1 || true
  docker network rm "$network" >/dev/null 2>&1 || true
  rm -rf "$tmp"
}
trap cleanup EXIT
printf '%s' 'isolated-app-password' > "$tmp/password"
chmod 0444 "$tmp/password"
docker network create "$network" >/dev/null
docker run -d --name "$db" --network "$network" --network-alias db \
  -e MARIADB_ROOT_PASSWORD=isolated-root-password \
  -e MARIADB_DATABASE=sfs -e MARIADB_USER=migration_test \
  -e MARIADB_PASSWORD=isolated-app-password \
  "$db_image" --character-set-server=utf8mb4 --collation-server=utf8mb4_uca1400_ai_ci >/dev/null
root_sql() {
  docker exec -i "$db" sh -c 'export MYSQL_PWD="$MARIADB_ROOT_PASSWORD"; exec mariadb --protocol=TCP -h 127.0.0.1 -u root "$@"' sh "$@"
}
for attempt in $(seq 1 90); do
  if root_sql -N -e 'SELECT 1' >/dev/null 2>&1 &&
     root_sql -N -e "SELECT COUNT(*) FROM mysql.user WHERE User='migration_test'" | grep -qx 1; then
    break
  fi
  sleep 2
done
root_sql -N -e 'SELECT VERSION(), @@collation_server'
root_sql -N -e 'SELECT VERSION()' | grep -Eq '^13\.0\.2-MariaDB'
root_sql -N -e 'SELECT @@collation_server' | grep -Fxq 'utf8mb4_uca1400_ai_ci'
migrate() {
  local mode="$1"; shift
  docker run --rm --network "$network" \
    -v "$tmp/password:/migration-password:ro" \
    -e MIGRATION_DB_HOST=db -e MIGRATION_DB_USER=migration_test \
    -e MIGRATION_DB_PASSWORD_FILE=/migration-password \
    -e "MIGRATION_EXPECTED_REVISION=$revision" \
    "$@" "$image" "$mode"
}
reset_db() {
  root_sql -e 'DROP DATABASE IF EXISTS sfs; CREATE DATABASE sfs CHARACTER SET utf8mb4 COLLATE utf8mb4_uca1400_ai_ci; GRANT ALL PRIVILEGES ON sfs.* TO migration_test@"%";'
}
seed_legacy() {
  reset_db
  root_sql sfs < cmd/migration/testdata/legacy_racing.sql
}
snapshot() {
  root_sql -B -N sfs -e '
    SELECT id,race_id,discord_id,horse_id,odds_tenths,stake,ticket_state,active,payout,result_id,created_us FROM racing_tickets ORDER BY id;
    SELECT * FROM fgb_accounts ORDER BY discord_id;
    SELECT * FROM fgb_ledger ORDER BY id;
    SELECT * FROM fgb_receipts ORDER BY operation_key;
    SELECT AUTO_INCREMENT FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name="racing_tickets";'
}
apply_plan() {
  local plan hash
  plan="$(migrate plan)"
  printf '%s\n' "$plan"
  hash="$(sed -n 's/^plan_sha256=//p' <<< "$plan")"
  [[ "$hash" =~ ^[0-9a-f]{64}$ ]]
  migrate apply -e "MIGRATION_APPROVED_PLAN=$hash" \
    -e MIGRATION_BACKUP_ID=isolated-fixture -e MIGRATION_WRITERS_STOPPED=yes
  migrate verify | grep -Fx 'schema_diff=empty'
  migrate plan | grep -Fx -- '-- Nothing is modified --'
}
# Empty database is still handled by ordinary declarative migration.
reset_db
apply_plan

# Bot イメージを渡した場合のみ、空の移行済み DB を次のリセットまで共用する。
# テスト専用ユーザーはコンテナ内の loopback 限定。末尾の空白は値の一部。
if [[ -n "${SFS_TEST_BOT_IMAGE:-}" ]]; then
  printf '%s\r\n' ' secret-fixture @:/%+ ' > "$tmp/bot-password"
  chmod 0444 "$tmp/bot-password"
  if ! root_sql > "$tmp/bot-setup" 2>&1 <<'SQL'
CREATE USER 'fixture'@'127.0.0.1' IDENTIFIED BY ' secret-fixture @:/%+ ';
GRANT SELECT, INSERT, UPDATE, DELETE, CREATE TEMPORARY TABLES ON sfs.* TO 'fixture'@'127.0.0.1';
SQL
  then
    echo 'Cannot prepare the disposable Bot fixture' >&2; exit 1
  fi
  password_path=/run/secrets/mariadb_app_password
  mount_password=(--mount "type=bind,src=$tmp/bot-password,dst=$password_path,readonly")
  # 本番の CMD は不正設定なら外部接続前に終了する。ログ本文は CI に出さない。
  for mode in missing unreadable conflict; do
    extra=()
    want='cannot read DBPASSWORD_FILE'
    if [[ "$mode" == unreadable ]]; then
      cp "$tmp/bot-password" "$tmp/unreadable"
      chmod 0000 "$tmp/unreadable"
      extra=(--mount "type=bind,src=$tmp/unreadable,dst=$password_path,readonly")
    elif [[ "$mode" == conflict ]]; then
      extra=("${mount_password[@]}" -e DBPASSWORD=secret-conflict)
      want='DBPASSWORD_FILE and DBPASSWORD are mutually exclusive'
    fi
    status=0
    timeout 15s docker run --rm --pull=never --network none "${extra[@]}" \
      -e DISCORD_TOKEN=secret-token -e DBUSER=fixture -e DBHOST=127.0.0.1:3306 \
      -e "DBPASSWORD_FILE=$password_path" "$SFS_TEST_BOT_IMAGE" > "$tmp/boot" 2>&1 || status=$?
    if [[ "$status" != 1 ]] || ! grep -Fq "server stopped: $want" "$tmp/boot" ||
       grep -Eq "secret-|$password_path|job=" "$tmp/boot"; then
      echo "Unexpected Bot startup result: $mode" >&2; exit 1
    fi
  done

  # USER を上書きせず、同じイメージに静的テストバイナリだけを追加マウントする。
  # MariaDB のネットワーク名前空間で、DB・模擬 Discord ともに loopback を使う。
  probe() {
    local pkg="$1" test="$2" part
    shift 2
    CGO_ENABLED=0 go test -mod=readonly -c -o "$tmp/$test" "$pkg"
    chmod 0555 "$tmp/$test"
    if ! docker run --rm --pull=never --network "container:$db" "${mount_password[@]}" \
      --mount "type=bind,src=$tmp/$test,dst=/probe,readonly" --entrypoint /probe \
      -e SFS_DB_SECRET_TEST_NONROOT=true -e SFS_COMMAND_TEST_MARIADB=true \
      -e SFS_DB_SECRET_TEST_HOST=127.0.0.1:3306 -e SFS_DB_SECRET_TEST_USER=fixture \
      -e "SFS_DB_SECRET_TEST_FILE=$password_path" "$SFS_TEST_BOT_IMAGE" \
      -test.run "^$test$" -test.timeout 60s -test.v > "$tmp/probe" 2>&1 ||
      grep -Eq "secret-|$password_path" "$tmp/probe"; then
      echo "Failed Bot DB probe: $test" >&2; exit 1
    fi
    for part in "$@"; do
      grep -Fq -- "--- PASS: $test/$part " "$tmp/probe" || { echo "Missing probe: $test/$part" >&2; exit 1; }
    done
    echo "Passed nonroot Bot DB probe: $test"
  }
  probe ./config TestDBPasswordMariaDB environment file
  probe ./cmd/server TestServerSIGTERM bulk keep cleanup
fi

# Full production-like legacy path, with deliberate incorrect approval first.
seed_legacy
snapshot > "$tmp/before"
plan="$(migrate plan)"
printf '%s\n' "$plan"
grep -q '^stage=standard_tickets_prepare.sql ' <<< "$plan"
grep -q '^stage=standard_tickets_finalize.sql ' <<< "$plan"
grep -q '^stage=standard_tickets_contract_v3.sql ' <<< "$plan"
if migrate apply -e "MIGRATION_APPROVED_PLAN=$(printf '%064d' 0)" \
    -e MIGRATION_BACKUP_ID=isolated-fixture -e MIGRATION_WRITERS_STOPPED=yes; then
  echo 'Incorrect approval accepted' >&2; exit 1
fi
if migrate apply -e "MIGRATION_APPROVED_PLAN=$(sed -n 's/^plan_sha256=//p' <<< "$plan")" \
    -e MIGRATION_BACKUP_ID=isolated-fixture; then
  echo 'Missing writer-stop confirmation accepted' >&2; exit 1
fi
snapshot > "$tmp/after-rejection"
cmp "$tmp/before" "$tmp/after-rejection"
apply_plan
snapshot > "$tmp/after"
cmp "$tmp/before" "$tmp/after"
root_sql -N sfs -e "SELECT COUNT(*) FROM racing_tickets WHERE ticket_kind='win' AND BINARY selection=BINARY CONCAT('[',horse_id,']') AND BINARY selection_key=BINARY CAST(horse_id AS CHAR) AND odds_version='1' AND rule_version='1'" | grep -qx 3

# Verify safe resume at each known completed boundary, including a partial v3.
for boundary in prepare finalize partial-v3; do
  seed_legacy
  snapshot > "$tmp/before"
  root_sql sfs < db/migrations/standard_tickets_prepare.sql
  if [[ "$boundary" != prepare ]]; then
    root_sql sfs < db/migrations/standard_tickets_finalize.sql
  fi
  if [[ "$boundary" == partial-v3 ]]; then
    root_sql sfs -e "ALTER TABLE racing_standard_sales ADD COLUMN profile_id VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '';"
  fi
  apply_plan
  snapshot > "$tmp/after"
  cmp "$tmp/before" "$tmp/after"
done
# An inconsistent legacy backfill must not be finalized.
seed_legacy
root_sql sfs < db/migrations/standard_tickets_prepare.sql
root_sql sfs -e "UPDATE racing_tickets SET selection_key='999' WHERE id=1;"
plan="$(migrate plan)"
hash="$(sed -n 's/^plan_sha256=//p' <<< "$plan")"
if migrate apply -e "MIGRATION_APPROVED_PLAN=$hash" \
    -e MIGRATION_BACKUP_ID=isolated-fixture -e MIGRATION_WRITERS_STOPPED=yes; then
  echo 'Inconsistent backfill accepted' >&2; exit 1
fi
root_sql -N sfs -e "SELECT COUNT(*) FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='racing_tickets' AND index_name='uq_racing_ticket_active'" | grep -qx 3
