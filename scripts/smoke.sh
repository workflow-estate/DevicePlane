#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
pid=
cleanup() {
  if [ -n "$pid" ]; then kill "$pid" 2>/dev/null || true; wait "$pid" || true; fi
  rm -rf "$tmp"
}
trap cleanup EXIT
go build -o "$tmp/" ./cmd/...
port=${PORT:-18091}
export DEVICEPLANE_URL=http://127.0.0.1:$port
"$tmp/deviceplane" -simulate -state "$tmp/state.json" -port "$port" &
pid=$!
sleep 1
kill -0 "$pid"
run() { "$tmp/dp-agent" -once -owner hypervisor -sim "$@"; }
run canary
run second
"$tmp/dpctl" rollout examples/upgrade.json >/dev/null
test -z "$(run second)"
run canary -fail-health | grep rollback
test -z "$(run second)"
"$tmp/dpctl" status | grep '"status": "failed"'
"$tmp/dpctl" rollout examples/upgrade.json >/dev/null
run canary
run second
"$tmp/dpctl" status | grep '"status": "succeeded"'
