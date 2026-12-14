#!/bin/sh
# Run the tests against a throwaway PostgreSQL: a cluster in a temp directory, reachable on a
# Unix socket only, removed afterwards. Needs the PostgreSQL server binaries (PG_BIN, or the
# newest /usr/lib/postgresql/*/bin) and, as root, the postgres system user to run them as.
set -eu
PG_BIN=${PG_BIN:-$(ls -d /usr/lib/postgresql/*/bin 2>/dev/null | sort -V | tail -n 1)}
[ -x "$PG_BIN/initdb" ] || { echo "no PostgreSQL server binaries; set PG_BIN" >&2; exit 1; }
dir=$(mktemp -d)
as=""
if [ "$(id -u)" = 0 ]; then
	chown postgres "$dir"
	as="runuser -u postgres --"
fi
cleanup() {
	$as "$PG_BIN/pg_ctl" -D "$dir/data" -m immediate stop >/dev/null 2>&1 || true
	rm -rf "$dir"
}
trap cleanup EXIT INT TERM
$as "$PG_BIN/initdb" -D "$dir/data" -U postgres --auth=trust --locale=C.UTF-8 --encoding=UTF8 >/dev/null
$as "$PG_BIN/pg_ctl" -D "$dir/data" -l "$dir/log" -w \
	-o "-c listen_addresses='' -c unix_socket_directories='$dir' -c fsync=off" start >/dev/null
MODELVAULT_TEST_PG="postgres://postgres@/postgres?host=$dir" go test "$@" ./...
