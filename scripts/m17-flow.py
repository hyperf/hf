"""Run a deployed service and both worker protocols against isolated fixtures."""
from contextlib import contextmanager
import http.client
import json
import os
from pathlib import Path
import re
import secrets
import select
import socket
import subprocess
import sys
import time

if not __debug__:
    raise RuntimeError("run with assertions enabled")

work = Path(sys.argv[1])
deploy = work / "deployed"
prefix = "m17_" + secrets.token_hex(8)
stream = prefix + ":registry|stream"
group = "registry"
env = dict(os.environ, HF_CONFIG_DIR=str(work / "settings"), HF_ENV="prod",
           HF_HTTP_ADDR="127.0.0.1:0", HF_JOB_DIR=str(work / "jobs"),
           HF_CFG__DATABASE__DSN="m3:m3test@tcp(127.0.0.1:13306)/m3test?parseTime=true&loc=UTC",
           HF_CFG__REDIS__ADDR="127.0.0.1:16379", HF_CFG__REDIS__PREFIX=prefix,
           HF_CFG__SERVICES__GREETING__PREFIX="verified")


def command(*args, failure=None, **overrides):
    p = subprocess.run(["./app", *args], cwd=deploy, env=dict(env, **overrides),
                       timeout=20, capture_output=True, text=True)
    if failure is not None:
        assert p.returncode != 0 and failure in p.stderr, args[0]
        assert "private-marker" not in p.stdout + p.stderr
    else:
        assert p.returncode == 0, (args[0], p.returncode)
    return p.stdout.strip()


@contextmanager
def process(*args):
    role = " ".join(args)
    with (work / (role+".log")).open("wb") as log:
        p = subprocess.Popen(["./app", *args], cwd=deploy, env=env, stdout=subprocess.PIPE, stderr=log)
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
            finally:
                p.stdout.close()
            assert code == 0, (role, code)


def http_call(method, path, data=None, status=(200,)):
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=8)
    try:
        conn.request(method, path, None if data is None else json.dumps(data),
                     {"Content-Type": "application/json"})
        r = conn.getresponse()
        assert r.status in status, (path, r.status)
        return json.loads(r.read())
    finally:
        conn.close()


# Inline commands contain only fixture keys, group names and Redis-generated
# stream IDs. Read RESP2 replies without installing a client on the runner.
def redis(*args):
    def read():
        head = f.readline()
        assert head.endswith(b"\r\n"), "truncated Redis reply"
        kind, value = head[:1], head[1:-2]
        if kind == b"+":
            return value.decode()
        if kind == b":":
            return int(value)
        if kind in (b"$", b"*"):
            size = int(value)
            if size == -1:
                return None
            if kind == b"*":
                return [read() for _ in range(size)]
            body = f.read(size)
            assert f.read(2) == b"\r\n"
            return body.decode()
        raise AssertionError("unexpected Redis reply for " + args[0])

    with socket.create_connection(("127.0.0.1", 16379), timeout=2) as conn:
        with conn.makefile("rb") as f:
            conn.sendall((" ".join(args) + "\r\n").encode())
            return read()


def eventually(check):
    deadline = time.monotonic() + 12
    while not check():
        if time.monotonic() >= deadline:
            raise AssertionError("timed out waiting for " + check.__name__)
        time.sleep(.05)


def acknowledged():
    return (projection.exists() and projection.read_bytes() == "job:verified:你好".encode()
            and redis("XPENDING", stream, group)[0] == 0)


def replayed():
    fields, = redis("XINFO", "GROUPS", stream)
    info = dict(zip(fields[::2], fields[1::2]))
    return (info["name"] == group and info["last-delivered-id"] == replay_id
            and info["pending"] == 0 and acknowledged())


def legacy_result():
    reply = http_call("GET", "/jobs/item-"+item["id"], status=(200, 404))
    return reply.get("value") == item["name"]


assert command("catalog", "migrate") == "catalog ready"
assert command("service", "greeting", "你好") == "command:verified:你好"
with process("serve") as port:
    assert http_call("POST", "/services/greeting", {"text": "你好"}) == {"value": "http:verified:你好"}
    rpc = dict(jsonrpc="2.0", method="/greeting/run", params={"text": "你好"}, id="m17")
    assert http_call("POST", "/rpc", rpc)["result"] == {"value": "rpc:verified:你好"}
    item = {"id": str(10**17 + secrets.randbelow(10**17)), "name": "M17-商品"}
    assert http_call("POST", "/items", item, (201,)) == item
    assert http_call("GET", "/items/"+item["id"]) == item
    print("one deployed service: command, HTTP and RPC use verified config; MySQL create and cached read passed")

    # Reject malformed envelopes before XADD and withhold private input from diagnostics.
    command("jobs", "publish", '{"private-marker":1}', failure="invalid message")
    assert redis("XLEN", stream) == 0
    projection = work / "jobs/results/greeting/job-test17.txt"
    message = command("job", "greeting", "test17", "你好")
    assert json.loads(message) == {"id": "test17", "name": "greeting", "payload": {"text": "你好"}}
    assert command("jobs", "publish", message) == "published"
    assert redis("XLEN", stream) == 1
    # Model a consumer lost after XREADGROUP. Age this fixture entry instead
    # of sleeping for the 30-second reclaim threshold.
    assert redis("XGROUP", "CREATE", stream, group, "0") == "OK"
    entry = redis("XREADGROUP", "GROUP", group, "abandoned", "STREAMS", stream, ">")[0][1][0][0]
    assert redis("XPENDING", stream, group)[0] == 1
    assert redis("XCLAIM", stream, group, "abandoned", "0", entry, "IDLE", "31000", "JUSTID") == [entry]
    with process("jobs", "work"), process("worker"):
        eventually(acknowledged)
        print("Redis Streams: XAUTOCLAIM, job:verified projection, XPENDING 1 -> 0 after ACK")
        assert command("jobs", "publish", message) == "published"
        replay_id = redis("XREVRANGE", stream, "+", "-", "COUNT", "1")[0][0]
        assert replay_id != entry
        eventually(replayed)
        response = http_call("POST", "/items/"+item["id"]+"/jobs", status=(202,))
        assert response == {"id": "item-"+item["id"]}
        eventually(legacy_result)
        assert redis("XLEN", stream) == 2 and redis("XLEN", prefix+":tasks|stream") >= 1
        print("duplicate delivery projected the same bytes; registry and reliable ticket streams isolated")

# A valid envelope with no handler cannot be acknowledged. The process
# exits with a generic diagnostic, leaving the message available for repair.
bad = {"id": "m17-bad", "name": "private-marker", "payload": {"text": "private-marker"}}
other = {"HF_CFG__REDIS__PREFIX": prefix+"_bad"}
assert command("jobs", "publish", json.dumps(bad), **other) == "published"
command("jobs", "work", failure="job worker failed", **other)
assert redis("XPENDING", prefix+"_bad:registry|stream", group)[0] == 1
assert redis("XPENDING", stream, group)[0] == 0
print("unknown job left pending; errors redacted; SIGTERM exit 0 for serve, jobs work and worker")
