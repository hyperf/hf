"""Exercise only the built binary and an external config mount on loopback."""
from contextlib import contextmanager
import http.client
import json
import os
from pathlib import Path
import re
import secrets
import select
import subprocess
import sys
import time

work = Path(sys.argv[1])
deploy = work / "deployed"
assert sorted(p.name for p in deploy.iterdir()) == ["SHA256SUMS", "app"]
env = dict(os.environ, HF_CONFIG_DIR=str(work / "settings"), HF_ENV="prod",
           HF_HTTP_ADDR="127.0.0.1:0", HF_CFG__APP__NAME="deployed",
           HF_CFG__DATABASE__DSN="m3:m3test@tcp(127.0.0.1:13306)/m3test?parseTime=true&loc=UTC",
           HF_CFG__REDIS__ADDR="127.0.0.1:16379", HF_CFG__REDIS__PREFIX="m16_"+secrets.token_hex(8),
           HF_CFG__SCHEDULE__RULE="* * * * * *")
if not __debug__:
    raise RuntimeError("run with assertions enabled")

def command(*args):
    p = subprocess.run(["./app", *args], cwd=deploy, env=env, timeout=20, check=True, capture_output=True)
    return p.stdout.decode().strip()


@contextmanager
def process(role, **overrides):
    with (work / (role + ".log")).open("ab") as log:
        p = subprocess.Popen(["./app", role], cwd=deploy, env=dict(env, **overrides), stdout=subprocess.PIPE, stderr=log)
        try:
            if role == "serve":
                assert select.select([p.stdout], [], [], 10)[0], "listener timeout"
                line = p.stdout.readline().decode().strip()
                assert re.fullmatch(r"LISTEN 127\.0\.0\.1:\d+", line), line
                yield int(line.split(":")[-1])
            else:
                yield p
            assert p.poll() is None, (role, p.returncode)
        finally:
            p.terminate()
            try:
                code = p.wait(10)
            except subprocess.TimeoutExpired:
                p.kill()
                p.wait()
                raise
            assert code == 0, (role, code)
            p.stdout.close()


def call(method, path, body=None, status=200, request="m16-test"):
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=8)
    try:
        conn.request(method, path, None if body is None else json.dumps(body),
                     {"Content-Type": "application/json", "X-Request-ID": request})
        res = conn.getresponse()
        data = res.read()
        assert res.status in (status if isinstance(status, tuple) else (status,)), (path, res.status, data[:150])
        if res.status >= 400:
            return None
        return json.loads(data) if res.getheader("Content-Type").startswith("application/json") else data.decode()
    finally:
        conn.close()


def wait_result(job, value):
    until = time.monotonic()+12
    while time.monotonic() < until:
        data = call("GET", "/jobs/"+job, status=(200, 404))
        if data is not None:
            assert data == {"id": job, "value": value}, data
            return
        time.sleep(.1)
    raise AssertionError("no result for "+job)


assert command("app", "info") == "name=deployed env=prod features=http,rpc,orm,cache,queue,schedule,metrics"
assert command("catalog", "migrate") == command("catalog", "migrate") == "catalog ready"
with process("serve", HF_CFG__REDIS__ADDR="127.0.0.1:0") as port:
    assert call("GET", "/healthz") == "ok"
    call("GET", "/readyz", status=503)
print("external prod profile, migration twice, Redis unavailable: live 200, ready 503")

item_id = str(10**17+secrets.randbelow(10**17))
item = {"id": item_id, "name": "M16-示例商品"}
key = "item-"+item_id
with process("serve") as port:
    assert call("GET", "/readyz") == "ready"
    call("POST", "/items", {"id": "0", "name": "bad"}, 422)
    call("POST", "/items", dict(item, extra=True), 400)
    assert call("POST", "/items", item, 201) == item
    assert call("POST", "/items", item) == item
    call("POST", "/items", dict(item, name="different"), 409)
    msg = dict(jsonrpc="2.0", method="/catalog/find", params={"id": item_id}, id="rpc-1")
    assert call("POST", "/rpc", dict(msg, method="/app/ping", params={}))["result"] == {"name": "deployed"}
    reply = call("POST", "/rpc", msg, request="catalog-lookup")
    assert reply["result"] == item and reply["id"] == "rpc-1", reply
    assert call("GET", "/items/"+item_id) == item
    assert call("GET", "/items/%31"+item_id[1:]) == item
    print("HTTP 201/200/409/422/400, MySQL -> typed JSON-RPC -> cached HTTP read")
    path = "/items/"+item_id+"/jobs"
    assert call("POST", path, status=202, request="shop-dispatch") == {"id": key}
    call("GET", "/jobs/"+key, status=404)
    with process("worker"):
        wait_result(key, item["name"])
        assert call("POST", path, status=202) == {"id": key}
        call("POST", "/jobs/"+key, {"value": "different"}, 409)
        call("POST", "/jobs/notice", {"value": "go"}, 202)
        wait_result("notice", "go")
        tick = command("schedule", "--once")
        assert re.fullmatch("tick:[0-9]+", tick)
        wait_result(tick, "scheduled")
        with process("schedule"):
            future = "tick:"+str(int(time.time())+2)
            wait_result(future, "scheduled")
    metrics = call("GET", "/metrics")
    for role in ["http", "server", "sql", "redis", "producer"]:
        assert re.search('hf_operations_total{role="'+role+'"} [1-9]', metrics), role
    assert key not in metrics and "shop-dispatch" not in metrics
    print("independent worker, replay, conflict, manual and automatic UTC ticks, Prometheus roles verified")
with process("serve") as port:
    assert call("GET", "/items/"+item_id) == item
    wait_result(key, item["name"])
for role in ("serve", "worker", "schedule"):
    log = (work/(role+".log")).read_text()
    assert not any(s in log for s in ["m3test", item_id, item["name"]])
def span(name, role, request="shop-dispatch"):
    records = [json.loads(line) for line in (work/(name+".log")).read_text().splitlines() if line.startswith("{")]
    return next(x for x in records if x["role"] == role and x["request_id"] == request)
http_span, producer, consumer = span("serve", "http"), span("serve", "producer"), span("worker", "consumer")
assert http_span["trace_id"] and http_span["trace_id"] == producer["trace_id"] == consumer["trace_id"]
assert producer["parent_span_id"] == http_span["span_id"] and consumer["parent_span_id"] == producer["span_id"]
rpc, cache, sql = [span("serve", role, "catalog-lookup") for role in ("server", "redis", "sql")]
assert rpc["trace_id"] and rpc["trace_id"] == cache["trace_id"] == sql["trace_id"]
assert cache["parent_span_id"] == rpc["span_id"] and sql["parent_span_id"] == cache["span_id"]
print("trace RPC -> cache -> SQL, escaped ID and ping verified")
print("trace HTTP -> producer -> consumer, restart readback, SIGTERM exit 0 for serve/worker/schedule")
