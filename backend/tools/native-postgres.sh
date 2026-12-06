#!/usr/bin/env bash
set -euo pipefail

# native-postgres.sh runs native qualification commands beside a disposable real
# PostgreSQL cluster. Every child shares the same process and network namespace,
# while migration and test programs retain their existing native entrypoints.
# The launcher owns only its freshly created directory and never reuses an
# existing developer database or silently disables PostgreSQL durability settings.

if [[ $# -eq 0 ]]; then
  printf '%s\n' 'Usage: GETTOK_POSTGRES_BIN=/path/to/postgres/bin native-postgres.sh command [args...]' >&2
  exit 2
fi

# These settings identify only the disposable cluster and its loopback test role;
# callers provide their command without shell re-evaluation of its arguments.
native_pg_bin="${GETTOK_POSTGRES_BIN:-}"
if [[ -z "$native_pg_bin" ]]; then
  native_pg_bin="$(dirname "$(command -v pg_ctl)")"
fi
native_pg_port="${GETTOK_TEST_PG_PORT:-55481}"
native_pg_root="$(mktemp -d "${TMPDIR:-/tmp}/gettok-native-postgres.XXXXXXXX")"
native_pg_started=false

# cleanup joins the owned postmaster before removing its newly created data.
# Failed test commands keep their original exit status; no other cluster or
# source directory is selected by this lifecycle cleanup.
cleanup() {
  local native_status=$?
  trap - EXIT INT TERM
  if [[ "$native_pg_started" == true ]]; then
    "$native_pg_bin/pg_ctl" -D "$native_pg_root/data" -m fast -w stop >/dev/null || native_status=1
  fi
  if [[ "${GETTOK_KEEP_TEST_DATA:-false}" == true ]]; then
    printf 'Native test data retained at %s\n' "$native_pg_root"
  else
    rm -rf -- "$native_pg_root"
  fi
  exit "$native_status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

"$native_pg_bin/initdb" -D "$native_pg_root/data" -U native_test --auth-host=trust --auth-local=trust --encoding=UTF8 --locale=C >/dev/null
"$native_pg_bin/pg_ctl" -D "$native_pg_root/data" -l "$native_pg_root/postgres.log" -w start \
  -o "-h 127.0.0.1 -p $native_pg_port -k '' -c shared_buffers=16MB -c max_connections=40 -c fsync=on -c synchronous_commit=on -c full_page_writes=on" >/dev/null
native_pg_started=true
"$native_pg_bin/createdb" -h 127.0.0.1 -p "$native_pg_port" -U native_test native_gettok_test
"$native_pg_bin/createdb" -h 127.0.0.1 -p "$native_pg_port" -U native_test native_payments_test
export GETTOK_NATIVE_DATABASE_URL="postgresql://native_test@127.0.0.1:$native_pg_port/native_gettok_test?sslmode=disable"
export GETTOK_PAYMENTS_TEST_DATABASE_URL="postgresql://native_test@127.0.0.1:$native_pg_port/native_payments_test?sslmode=disable"
"$@"
