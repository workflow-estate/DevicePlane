#!/bin/sh
# Local TLS fixture and disposable release key. No external traffic.
set -eu
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
api=
web=
cleanup() {
  for pid in "$web" "$api"; do
    if [ -n "$pid" ]; then kill "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; fi
  done
  rm -rf "$tmp"
}
trap cleanup EXIT
go build -o "$tmp/" ./cmd/...
export DEVICEPLANE_URL=http://127.0.0.1:${PORT:-18092}
export SSL_CERT_FILE="$tmp/server.pem"
openssl genpkey -algorithm ED25519 -out "$tmp/sign.pem"
openssl pkey -in "$tmp/sign.pem" -pubout -out "$tmp/public.pem"
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=localhost \
  -addext subjectAltName=IP:127.0.0.1 -keyout "$tmp/tls.key" -out "$SSL_CERT_FILE" 2>/dev/null
"$tmp/deviceplane" -simulate -state "$tmp/state.json" -port "${PORT:-18092}" &
api=$!
python3 - "$tmp" <<'PY' &
import hashlib, http.server, json, pathlib, ssl, sys
root = pathlib.Path(sys.argv[1])
payload = root / "payload"
payload.mkdir()
class Handler(http.server.SimpleHTTPRequestHandler):
    def __init__(self, *args, **kwargs):
        super().__init__(*args, directory=str(payload), **kwargs)

server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
tls.load_cert_chain(root / "server.pem", root / "tls.key")
server.socket = tls.wrap_socket(server.socket, server_side=True)
plan = json.loads(pathlib.Path("examples/upgrade.json").read_text())
items = plan["bundle"]["artifacts"] = {}
for name in ("firmware", "driver"):
    data = ("fixture-" + name).encode()
    (payload / name).write_bytes(data)
    items[name] = dict(url=f"https://127.0.0.1:{server.server_port}/{name}",
                       size=len(data), sha256=hashlib.sha256(data).hexdigest())
(root / "unsigned.json").write_text(json.dumps(plan))
server.serve_forever()
PY
web=$!
sleep 1
kill -0 "$api"
kill -0 "$web"
run() {
  "$tmp/dp-agent" -once -sim "$1" -trust-key "$tmp/public.pem" -cache "$tmp/cache"
}
run canary
run second
"$tmp/dpctl" rollout examples/upgrade.json >/dev/null
run canary | grep 'artifact verification failed'
"$tmp/dpctl" sign "$tmp/unsigned.json" "$tmp/sign.pem" >"$tmp/signed.json"
"$tmp/dpctl" rollout "$tmp/signed.json" >/dev/null
run canary | grep 'verified firmware and driver'
kill "$web"
wait "$web" 2>/dev/null || true
web=
run second | grep 'verified firmware and driver'
"$tmp/dpctl" status | grep '"status": "succeeded"'
