#!/usr/bin/env bash
# Build offline after a move, then verify only the generated binary on loopback.
set -euo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off GOTOOLCHAIN=local GORACE=atexit_sleep_ms=0 PYTHONDONTWRITEBYTECODE=1
unset HF_HTTP_ADDR HF_HTTP_MAX_JSON_BYTES HF_SHUTDOWN_GRACE HF_ORDER_DIR HF_JOB_DIR HF_API_READER HF_API_WRITER PYTHONOPTIMIZE
go version
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
go build -mod=readonly -o "$work/hf" ./src/cmd/hf
cd "$work"
export GOPROXY=off GOMODCACHE="$work/empty"
./hf new app example.org/services
./hf make api desk app
./hf make job receipt app
./hf make rpc billing app
./hf make rpc inventory app
cp app/wired/manifest.json before
cp app/wired/zz_hyperf.gen.go assembly
if ./hf make rpc billing app >failure.log 2>&1; then exit 1; fi
# Make a different module collide with a generated command.
mkdir app/modules/custom
cat >app/modules/custom/entry.go <<'GO'
package custom
import "context"
//hyperf:command rpc duplicate
func Existing(context.Context, []string) (string, error) { return "", nil }
GO
if ./hf make rpc duplicate app >failure.log 2>&1; then exit 1; fi
grep -q "duplicate command rpc duplicate" failure.log
[[ ! -e app/modules/rpc_duplicate ]]
cmp before app/wired/manifest.json
cmp assembly app/wired/zz_hyperf.gen.go
rm app/modules/custom/entry.go
rmdir app/modules/custom
./hf check app
echo 'duplicate RPC module and command rejected; assembly unchanged'
mv app moved
mkdir deploy
(cd moved && go vet -mod=readonly ./... && go test -race -mod=readonly -count=1 ./... && go build -race -trimpath -mod=readonly -o ../deploy/shop .)
cd deploy
export HF_ORDER_DIR="$PWD/orders"
python3 - <<'PY'
import http.client
import json
import select
import subprocess

def command(*args, failure=None):
    result = subprocess.run(["./shop", *args], capture_output=True, text=True, timeout=10)
    if failure is None:
        assert result.returncode == 0, result.stderr
        return json.loads(result.stdout)
    assert result.returncode == 1 and not result.stdout and failure in result.stderr, result

def request(method, path, body=None, status=200, media="application/json"):
    conn = http.client.HTTPConnection(host, timeout=5)
    try:
        conn.request(method, path, body, {"Content-Type": media})
        response = conn.getresponse()
        data = response.read()
        assert response.status == status, (path, response.status, data)
        if status == 200:
            assert response.getheader("Content-Type") == "application/json"
            return json.loads(data)
    finally:
        conn.close()

def call(method, params, code=None):
    message = {"jsonrpc": "2.0", "id": "test-1", "method": method, "params": params}
    reply = request("POST", "/rpc", json.dumps(message))
    assert reply["jsonrpc"] == "2.0" and reply["id"] == "test-1", reply
    assert reply["context"]["request_id"] == "test-1", reply
    if code is not None:
        assert reply["error"]["code"] == code and "result" not in reply, reply
    else:
        assert "error" not in reply, reply
        return reply["result"]

proc = subprocess.Popen(["./shop", "serve", "127.0.0.1:0"], stdout=subprocess.PIPE, text=True)
try:
    assert select.select([proc.stdout], [], [], 10)[0], "server not ready"
    line = proc.stdout.readline().strip()
    assert line.startswith("LISTEN 127.0.0.1:"), line
    host = line.split()[-1]
    endpoint = "http://" + host + "/rpc"
    for name in ("billing", "inventory"):
        method = "/" + name + "/echo"
        expected = {"text": "深圳 42", "service": name}
        assert command("rpc", name, endpoint, expected["text"]) == expected
        assert call(method, [expected["text"]]) == expected
        assert call(method, {"text": expected["text"]}) == expected
    print("offline RPC: two typed clients, two services, one POST /rpc, named and positional params")
    call("/missing/echo", {}, -32601)
    for params in ({"Text": "x"}, {"text": None}, {"text": "x", "extra": 1}, [], ["a", "b"], {"text": " "}):
        call("/billing/echo", params, -32602)
    command("rpc", "billing", endpoint, " ", failure="rpc: -32602")
    command("rpc", "billing", "http://" + host + "/absent", "x", failure="rpc: HTTP 404")
    command("rpc", "billing", "http://user@localhost/rpc", "x", failure="discovery: invalid configuration")
    request("POST", "/rpc", "{", 400)
    request("POST", "/rpc", "{}", 415, "text/plain")
    request("POST", "/rpc", " " * ((1 << 20) + 1), 413)
    print("RPC errors: unknown method, invalid params, invalid endpoint and HTTP 400/404/413/415")
    request("GET", "/desk/v1/notes/7", status=401)
    assert command("job", "receipt", "a7", "invoice")["name"] == "receipt"
    print("existing API auth and job command retained")
finally:
    if proc.poll() is None:
        proc.terminate()
    try:
        proc.wait(timeout=10)
    except subprocess.TimeoutExpired:
        proc.kill()
        proc.wait()
        raise
    assert proc.returncode == 0, proc.returncode
print("RPC process: graceful stop verified")
PY
