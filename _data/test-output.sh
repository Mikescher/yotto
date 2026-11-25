#!/usr/bin/env bash
# Starts the server on an alternate port, curls one route, prints the response with timings and stops
# the server again (always, via trap). Invoked by `make test-output`, which builds _build/yotto first.
#
#   make test-output ROUTE=/api/health
#   PORT=9700 ROUTE=/login make test-output

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$REPO_ROOT"

PORT="${PORT:-9635}"
ROUTE="${ROUTE:-/api/health}"
BIN="$REPO_ROOT/_build/yotto"
LOG="$REPO_ROOT/_run-data/test-output-server.log"

if [ ! -x "$BIN" ]; then
    echo "server binary not found at $BIN - run 'make build' first" >&2
    exit 1
fi

mkdir -p "$REPO_ROOT/_run-data"
: > "$LOG"

echo "==> starting server on 127.0.0.1:${PORT} (log: $LOG)" >&2
CONF_NS=local-host PORT="$PORT" "$BIN" serve >>"$LOG" 2>&1 &
SERVER_PID=$!

cleanup() {
    trap - EXIT INT TERM
    if kill -0 "$SERVER_PID" 2>/dev/null; then
        echo "==> stopping server (pid $SERVER_PID)" >&2
        kill -TERM "$SERVER_PID" 2>/dev/null || true
        for _ in $(seq 1 50); do
            kill -0 "$SERVER_PID" 2>/dev/null || break
            sleep 0.1
        done
        kill -KILL "$SERVER_PID" 2>/dev/null || true
        wait "$SERVER_PID" 2>/dev/null || true
    fi
}
trap cleanup EXIT INT TERM

ready=0
for _ in $(seq 1 100); do
    if curl -fsS --max-time 1 "http://127.0.0.1:${PORT}/api/health" >/dev/null 2>&1; then
        ready=1
        break
    fi
    if ! kill -0 "$SERVER_PID" 2>/dev/null; then
        echo "==> server exited before becoming ready - log follows:" >&2
        cat "$LOG" >&2
        exit 1
    fi
    sleep 0.1
done

if [ "$ready" -ne 1 ]; then
    echo "==> server did not become ready within 10s - log follows:" >&2
    cat "$LOG" >&2
    exit 1
fi

URL="http://127.0.0.1:${PORT}${ROUTE}"
echo "==> GET $URL" >&2
echo >&2

curl -sS -i \
    -w '\n--- timings ---\nhttp_code           %{http_code}\ntime_starttransfer  %{time_starttransfer}s\ntime_total          %{time_total}s\nsize_download       %{size_download} bytes\n' \
    "$URL"
