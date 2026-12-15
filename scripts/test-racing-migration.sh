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

# Full production-like legacy path, with deliberate incorrect approval first.
seed_legacy
snapshot > "$tmp/before"
plan="$(migrate plan)"
printf '%s\n' "$plan"
grep -q '^stage=standard_tickets_prepare.sql ' <<< "$plan"
grep -q '^stage=standard_tickets_finalize.sql ' <<< "$plan"
grep -q '^stage=standard_tickets_contract_v3.sql ' <<< "$plan"
grep -q '^stage=standard_tickets_trifecta.sql ' <<< "$plan"
grep -q '^stage=standard_tickets_wide.sql ' <<< "$plan"
grep -q '^stage=standard_tickets_trio.sql ' <<< "$plan"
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

# Verify safe resume at each known completed boundary, including partial stages.
for boundary in prepare finalize partial-v3 v3 partial-trifecta trifecta partial-wide wide partial-trio; do
  seed_legacy
  snapshot > "$tmp/before"
  root_sql sfs < db/migrations/standard_tickets_prepare.sql
  if [[ "$boundary" != prepare ]]; then
    root_sql sfs < db/migrations/standard_tickets_finalize.sql
  fi
  if [[ "$boundary" == partial-v3 ]]; then
    root_sql sfs -e "ALTER TABLE racing_standard_sales ADD COLUMN profile_id VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '';"
  fi
  if [[ "$boundary" =~ ^(v3|partial-trifecta|trifecta|partial-wide|wide|partial-trio)$ ]]; then
    root_sql sfs < db/migrations/standard_tickets_contract_v3.sql
    root_sql sfs -e "INSERT INTO racing_standard_sales (id,multi_win,profile_id,profile_digest) VALUES (1,1,'r4x1-b-v1',REPEAT('a',64));"
    if [[ "$boundary" == partial-trifecta ]]; then
      sed -n '1,/^  MODIFY COLUMN ticket_kind .*;$/p' db/migrations/standard_tickets_trifecta.sql | root_sql sfs
    elif [[ "$boundary" =~ ^(trifecta|partial-wide|wide|partial-trio)$ ]]; then
      root_sql sfs < db/migrations/standard_tickets_trifecta.sql
      if [[ "$boundary" == partial-wide ]]; then
        sed -n '1,/^  MODIFY COLUMN ticket_kind .*;$/p' db/migrations/standard_tickets_wide.sql | root_sql sfs
      elif [[ "$boundary" == wide || "$boundary" == partial-trio ]]; then
        root_sql sfs < db/migrations/standard_tickets_wide.sql
        if [[ "$boundary" == partial-trio ]]; then
          sed -n '1,/^  MODIFY COLUMN ticket_kind .*;$/p' db/migrations/standard_tickets_trio.sql | root_sql sfs
        fi
      fi
    fi
    plan="$(migrate plan)"
    grep -q '^stage=standard_tickets_trio.sql ' <<< "$plan"
    if [[ "$boundary" == wide || "$boundary" == partial-trio ]]; then
      [[ "$(grep -c '^stage=' <<< "$plan")" == 1 ]]
    else
      grep -q '^stage=standard_tickets_wide.sql ' <<< "$plan"
    fi
    if [[ "$boundary" == v3 || "$boundary" == partial-trifecta ]]; then
      grep -q '^stage=standard_tickets_trifecta.sql ' <<< "$plan"
    elif grep -q '^stage=standard_tickets_trifecta.sql ' <<< "$plan"; then
      echo 'Completed trifecta migration would be repeated' >&2
      exit 1
    fi
  fi
  apply_plan
  if [[ "$boundary" =~ ^(v3|partial-trifecta|trifecta|partial-wide|wide|partial-trio)$ ]]; then
    root_sql -N sfs -e "SELECT COUNT(*) FROM racing_standard_sales WHERE id=1 AND multi_win=1 AND profile_id='r4x1-b-v1' AND profile_digest=REPEAT('a',64) AND trifecta_enabled=0 AND wide_enabled=0 AND trio_enabled=0" | grep -qx 1
  fi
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
