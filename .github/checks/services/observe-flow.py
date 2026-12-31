"""Run a real Collector, three shop processes, Redis Streams and MySQL on loopback."""
from contextlib import contextmanager
import hashlib
import http.client
import json
import os
from pathlib import Path
import secrets
import select
import socket
import subprocess
import sys
import time

root = Path(sys.argv[1])
secret = secrets.token_hex(24)
policy = root / "policy.json"
order = str(9007199254742000 + secrets.randbelow(10**12))
trace = "1" * 32
upstream = "2" * 16
not_sampled = "3" * 32
amount = "1234567890123456.1200"
env = dict(os.environ, HF_POLICY_TOKEN=secret, HF_POLICY_SOURCE=str(policy))


def expect(actual, expected):
    if actual != expected:
        raise AssertionError((actual, expected))


def eventually(check):
    deadline = time.monotonic() + 12
    while not check():
        if time.monotonic() >= deadline:
            raise TimeoutError("condition at line " + str(check.__code__.co_firstlineno))
        time.sleep(.06)


def write(enabled, ms):
    raw = json.dumps(dict(enabled=enabled, timeout_ms=ms)).encode()
    tmp = policy.with_suffix(".new")
    tmp.write_bytes(raw)
    tmp.replace(policy)
    return hashlib.sha256(raw).hexdigest()


@contextmanager
def child(role, cmd):
    with (root / (role + ".log")).open("w") as log:
        p = subprocess.Popen(cmd, env=env, text=True, stdout=subprocess.PIPE, stderr=log)
        try:
            yield p
        finally:
            if p.poll() is not None:
                raise RuntimeError(role + " exited before SIGTERM")
            p.terminate()
            try:
                p.communicate(timeout=18)
            except subprocess.TimeoutExpired:
                p.kill()
                p.wait()
                raise
            expect(p.returncode, 0)


@contextmanager
def shop(role):
    args = ["serve"] if role == "writer" else ["observe", role]
    with child(role, [root / "shop", *args, "127.0.0.1:0"]) as p:
        if not select.select([p.stdout], [], [], 12)[0]:
            raise TimeoutError(role)
        line = p.stdout.readline().strip()
        if not line.startswith("LISTEN 127.0.0.1:"):
            raise RuntimeError(role + " startup failed")
        yield line.split()[-1]


def call(host, path, body=None, headers=None, status=200):
    c = http.client.HTTPConnection(host, timeout=5)
    try:
        head = {"Content-Type": "application/json", **(headers or {})}
        c.request("GET" if body is None else "POST", path, None if body is None else json.dumps(body), head)
        r = c.getresponse()
        expect((path.split("/")[1], r.status), (path.split("/")[1], status))
        if "X-Request-ID" in head:
            expect(r.getheader("X-Request-ID"), head["X-Request-ID"])
        data = r.read().decode()
        if status < 300:
            return data if path == "/metrics" else json.loads(data)
    finally:
        c.close()


def metrics(addr):
    data = call(addr, "/metrics")
    if any(x in data for x in (secret, order, "case-14")):
        raise AssertionError("high-cardinality or private metric labels")
    return dict(line.split() for line in data.splitlines() if not line.startswith("#"))


def settled(job):
    # The handler returns before redisjob.Queue commits its state and XACKs.
    # Use Redis inline commands, so the runner needs no extra client software.
    prefix = "hf:observed:receipts"
    with socket.create_connection(("127.0.0.1", 16379), timeout=2) as conn:
        with conn.makefile("rb") as f:
            conn.sendall(f"HGET {prefix}|job|{job} state\r\n".encode())
            if f.readline() != b"$4\r\n" or f.readline() != b"done\r\n":
                return False
            conn.sendall(f"XPENDING {prefix}:stream receipts\r\n".encode())
            return f.readline() == b"*4\r\n" and f.readline() == b":0\r\n"


def exercise():
    with shop("writer") as writer:
        call(writer, "/orders", dict(id=order, amount=amount, tenant="demo", note="private-order",
             placed_at="2024-02-29 23:59:59.123456", payload={"private": "hidden"}, version=1), status=201)
    first = write(True, 1200)
    with shop("orders") as orders:
        env["HF_RPC_NODES"] = json.dumps([{"url": "http://" + orders + "/rpc", "weight": 1}])
        with shop("gateway") as gateway:
            def control(body=None, status=200):
                return call(gateway, "/policy", body, {"Authorization": "Bearer " + secret}, status)
            def submit(tid, rid, flags, status, key=order):
                return call(gateway, "/receipts/" + key, {}, {"Traceparent": f"00-{tid}-{upstream}-{flags}",
                            "X-Request-ID": rid}, status)
            call(gateway, "/policy", status=403)
            expect(control(), {"versions": [first], "pinned": False})
            second = write(False, 1100)
            eventually(lambda: control()["versions"][0] == second)
            submit("4" * 32, "paused", "01", 503)
            control(dict(expected=first, rollback=first), 409)
            expect(control(dict(expected=second, rollback=first))["pinned"], True)
            write(True, 5)
            control(dict(expected=first, resume=True), 503)
            expect(control(), {"versions": [first, second], "pinned": True})
            third = write(True, 1300)
            result = submit(trace, "case-14", "01", 202)
            expect(result["version"], first)
            path = "/results/" + result["job"]
            call(gateway, path, status=404)
            # Let the originating request expire before starting the consumer.
            time.sleep(1.35)
            expect(control()["versions"][0], first)
            expect(control(dict(expected=first, resume=True)), {"versions": [third, first, second], "pinned": False})
            write(True, 5)
            eventually(lambda: int(metrics(gateway)['hf_operation_errors_total{role="config"}']) >= 2)
            expect(control()["versions"][0], third)
            write(True, 1300)
            print("policy: hot disable, stale operator rejected, pinned rollback, failed and successful resume, bad release retained")
            with shop("worker") as worker:
                def complete(key):
                    # Wait on the worker counter before checking the actual stored value.
                    return int(metrics(worker)['hf_operations_total{role="consumer"}']) >= key
                eventually(lambda: complete(1) and settled(result["job"]))
                expected = dict(id=order, amount=amount, version=1)
                expect(call(gateway, path), expected)
                result = submit(not_sampled, "no-sample", "00", 202)
                expect(result["version"], third)
                eventually(lambda: complete(2) and settled(result["job"]))
                expect(call(gateway, "/results/" + result["job"]), expected)
                print("Redis: both jobs done, no pending deliveries")
                for addr, roles in ((gateway, ["http","client","attempt","producer","config"]),
                                    (orders, ["server","sql"]), (worker, ["consumer","redis"])):
                    data = metrics(addr)
                    for role in roles:
                        key = 'hf_operations_total{role="' + role + '"}'
                        if int(data[key]) < 2:
                            raise AssertionError(key)
                expect(data['hf_operations_total{role="redis"}'], "2")
                print("shop: HTTP -> typed RPC -> MySQL and producer -> Redis Streams -> consumer -> Redis, two exact receipts")
                print("metrics: all 9 active roles, no request labels, sampling off still included")

            submit("5" * 32, "missing", "01", 404, "9007199254741499")


def verify():
    raw = (root / "traces.json").read_text()
    logs = "".join((root / (role + ".log")).read_text() for role in ("gateway", "orders", "worker"))
    for x in (secret, order, amount, "private-order", "SELECT ", "Bearer "):
        if x in raw or x in logs:
            raise AssertionError("sensitive field reached exporter or log")
    edges = dict(http=None, client="http", attempt="client", server="attempt", sql="server",
                 producer="http", consumer="producer", redis="consumer")
    spans = {}
    smoke = {}
    missing = {}
    for line in raw.splitlines():
        for resource in json.loads(line)["resourceSpans"]:
            service = next(a["value"]["stringValue"] for a in resource["resource"]["attributes"] if a["key"]=="service.name")
            for scope in resource["scopeSpans"]:
                for span in scope["spans"]:
                    if service == "hf-collector-test":
                        smoke[span["name"]] = span
                    if span["traceId"] == not_sampled:
                        raise AssertionError("unsampled trace exported")
                    if span["traceId"] == "5" * 32:
                        role = span["name"].removeprefix("hf.")
                        if role in missing:
                            raise AssertionError("duplicate span on final request")
                        missing[role] = span
                    if span["traceId"] == trace:
                        role = span["name"].removeprefix("hf.")
                        expect(service, "shop." + ({"sql":"orders","server":"orders","consumer":"worker","redis":"worker"}.get(role,"gateway")))
                        attrs = {a["key"]: a["value"]["stringValue"] for a in span["attributes"]}
                        expect(attrs, {"hf.role":role, "hf.request_id":"case-14"})
                        expect(span["status"]["code"], 1)
                        if role in spans:
                            raise AssertionError("duplicate role in single request")
                        spans[role] = span
    expect(smoke["hf.sql"]["parentSpanId"], smoke["hf.http"]["spanId"])
    expect(smoke["hf.sql"]["status"]["code"], 2)
    expect(set(missing), {"http", "client", "attempt", "server", "sql"})
    for role, span in missing.items():
        parent = edges[role]
        expect(span["parentSpanId"], upstream if parent is None else missing[parent]["spanId"])
        expect(span["status"]["code"], 1 if role == "sql" else 2)
    print("last 404 before SIGTERM: 5 linked spans, successful SQL lookup, no producer")
    expect(set(spans), set(edges))
    for role, parent in edges.items():
        expect(spans[role]["parentSpanId"], upstream if parent is None else spans[parent]["spanId"])
    if int(spans["consumer"]["startTimeUnixNano"]) <= int(spans["http"]["endTimeUnixNano"]):
        raise AssertionError("consumer did not run after request")
    rows = [json.loads(line) for line in logs.splitlines() if line.startswith("{")]
    expect(len([r for r in rows if r.get("trace_id")==not_sampled and not r["sampled"]]), 8)
    linked = [r for r in rows if r.get("trace_id")==trace]
    expect(len(linked), 8)
    for row in linked:
        span = spans[row["role"]]
        expect((row["request_id"], row["span_id"], row["parent_span_id"]),
               ("case-14", span["spanId"], span["parentSpanId"]))
    print("Collector: 8 linked spans across 3 processes, 8 matching logs, 0 unsampled exports, no business data")
    print("delayed job retained its trace after HTTP deadline; SIGTERM drained SDK batches")


with socket.socket() as sock:
    sock.bind(("127.0.0.1", 0))
    port = sock.getsockname()[1]
cfg = root / "otel.yaml"
cfg.write_text(f"""
receivers:
  otlp:
    protocols:
      http:
        endpoint: 127.0.0.1:{port}
exporters:
  file:
    path: {root}/traces.json
    flush_interval: 100ms
service:
  telemetry:
    metrics:
      level: none
  pipelines:
    traces:
      receivers: [otlp]
      exporters: [file]
""")
with child("collector", [root / "otelcol", "--config", cfg]) as collector:
    def ready():
        if collector.poll() is not None:
            raise RuntimeError("Collector exited")
        try:
            with socket.create_connection(("127.0.0.1", port), timeout=1):
                return True
        except OSError:
            return False
    eventually(ready)
    env["OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"] = f"http://127.0.0.1:{port}/v1/traces"
    subprocess.run(["go","test","-mod=readonly","-race","-count=1","-timeout=45s","-v","./telemetry/otlp",
                    "-run","^TestOTLPCollector$"], check=True, timeout=180,
                   env=dict(env, M14_COLLECTOR_URL=env["OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"]))
    exercise()
verify()
