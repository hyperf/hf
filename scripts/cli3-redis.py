"""On Linux run python3 scripts/cli3-redis.py /path/to/hf [--redis-port 16379].

Requires Go and either redis-server on PATH or an explicitly supplied, dedicated
empty Redis 7+ on loopback. Run before other Data steps populate that instance.
Only keys with this run's random prefix are removed. No redis-cli is required.
"""
import argparse
from contextlib import contextmanager
import hashlib
import http.client
import json
import os
from pathlib import Path
import re
import secrets
import signal
import socket
import subprocess
import tempfile
import time


def check(ok, message):
    if not ok:
        raise RuntimeError(message)


def wait(probe, name, timeout=12):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        value = probe()
        if value:
            return value
        time.sleep(.05)
    raise TimeoutError(name)


def redis(port, *args):
    def read():
        line = stream.readline()
        check(line.endswith(b"\r\n"), "truncated Redis reply")
        kind, raw = line[:1], line[1:-2]
        if kind == b"+":
            return raw.decode()
        if kind == b":":
            return int(raw)
        check(kind in (b"*", b"$"), f"Redis rejected {args[0]}")
        n = int(raw)
        if n == -1:
            return None
        if kind == b"*":
            return [read() for _ in range(n)]
        data = stream.read(n)
        check(stream.read(2) == b"\r\n", "bad RESP string")
        return data.decode()

    with socket.create_connection(("127.0.0.1", port), timeout=2) as sock, sock.makefile("rb") as stream:
        parts = [str(a).encode() for a in args]
        sock.sendall(b"*%d\r\n" % len(parts) + b"".join(
            b"$%d\r\n" % len(p) + p + b"\r\n" for p in parts))
        return read()


@contextmanager
def isolated_redis(work, port):
    server = None
    if port is None:
        with socket.socket() as reserve:
            reserve.bind(("127.0.0.1", 0))
            port = reserve.getsockname()[1]
        server = subprocess.Popen(["redis-server", "--bind", "127.0.0.1", "--port", str(port),
                                   "--save", "", "--appendonly", "no", "--daemonize", "no"],
                                  cwd=work, stdout=subprocess.DEVNULL)
    try:
        def ready():
            if server:
                check(server.poll() is None, "redis-server exited")
            try:
                return redis(port, "INFO", "server")
            except ConnectionRefusedError:
                return False

        info = wait(ready, "Redis startup")
        if server:
            check(f"process_id:{server.pid}" in info.splitlines(), "unexpected Redis process")
        check(int(re.search(r"redis_version:(\d+)", info)[1]) >= 7, "Redis >= 7 required")
        check(redis(port, "DBSIZE") == 0, "use a dedicated empty Redis database")
        prefix = "cli3_" + secrets.token_hex(12)
        try:
            yield port, prefix
        finally:
            cursor, keys = "0", set()
            while True:
                cursor, page = redis(port, "SCAN", cursor, "MATCH", prefix + ":*")
                keys.update(page)
                if cursor == "0":
                    break
            if keys:
                check(all(k.startswith(prefix + ":") for k in keys), "foreign Redis keys")
                redis(port, "DEL", *keys)
                check(not redis(port, "EXISTS", *keys), "test keys survived cleanup")
    finally:
        if server:
            server.terminate()
            try:
                server.wait(5)
            except subprocess.TimeoutExpired:
                server.kill()
                server.wait()
                raise


def http_call(port, path, payload=None):
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=3)
    try:
        if payload is None:
            conn.request("GET", path)
        else:
            conn.request("POST", path, json.dumps(payload), {"Content-Type": "application/json"})
        response = conn.getresponse()
        check(response.status == (200 if payload is None else 202), f"{path}: HTTP {response.status}")
        body = response.read()
        return body == b"ok" if path == "/healthz" else json.loads(body)
    finally:
        conn.close()


def session_members(sid):
    # Build and app processes may have separate groups in the same session.
    for name in os.listdir("/proc"):
        if name.isdigit():
            try:
                if os.getsid(int(name)) == sid:
                    yield int(name)
            except ProcessLookupError:
                pass


@contextmanager
def dev(hf, project, env, roles=""):
    args = [hf, "dev"] + (["--with", roles] if roles else [])
    with tempfile.TemporaryFile() as log:
        p = subprocess.Popen(args, cwd=project / "modules/app", env=env, stdin=subprocess.DEVNULL,
                             stdout=log, stderr=subprocess.STDOUT, start_new_session=True)
        port = None
        try:
            def listening():
                check(p.poll() is None, f"dev {roles} exited before readiness")
                return re.search(rb"LISTEN 127\.0\.0\.1:(\d+)", os.pread(log.fileno(), 65536, 0))

            port = int(wait(listening, "hf dev readiness", 120)[1])
            check(http_call(port, "/healthz"), "wrong HTTP server")
            yield port
            check(p.poll() is None, f"dev {roles} stopped unexpectedly")
        finally:
            try:
                if p.poll() is None:
                    p.send_signal(signal.SIGINT)
                code = p.wait(15)
                check(code in (0, 130), f"dev {roles} exit {code}")
                wait(lambda: not list(session_members(p.pid)), "orphaned dev process", 2)
            finally:
                for pid in session_members(p.pid):
                    try:
                        os.kill(pid, signal.SIGKILL)
                    except ProcessLookupError:
                        pass
                p.wait()
            if port:
                with socket.socket() as probe:
                    probe.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
                    probe.bind(("127.0.0.1", port))
            check(not list(Path(env["TMPDIR"]).iterdir()), "dev left temporary files")


def fields(items):
    return dict(zip(items[::2], items[1::2]))


def exercise(hf, work, port, prefix):
    project, jobs, tmp = work / "demo", work / "jobs", work / "tmp"
    tmp.mkdir()
    env = {k: v for k, v in os.environ.items() if not k.startswith("HF_")}
    env.update(GOWORK="off", GOTOOLCHAIN="local", GOFLAGS="", TMPDIR=str(tmp), GOTMPDIR=str(tmp),
               HF_ENV="local", HF_HTTP_ADDR="127.0.0.1:0", HF_JOB_DIR=str(jobs),
               HF_CFG__REDIS__ADDR=f"127.0.0.1:{port}", HF_CFG__REDIS__PREFIX=prefix,
               HF_CFG__SCHEDULE__RULE="*/3 * * * * *")
    for args in (["new", "--preset", "minimal", "--with", "schedule", project, "example.org/demo"],
                 ["make", "job", "probe", project], ["build", project]):
        subprocess.run([hf, *args], env=env, cwd=work, timeout=180, check=True)
    env.update(GOPROXY="off", GONOPROXY="none")
    binary = project / "dist/app"
    checksum = (project / "dist/SHA256SUMS").read_text()

    def app(*args, data=None):
        return subprocess.run([binary, *args], cwd=project, env=env, input=data, stdout=subprocess.PIPE,
                              text=True, check=True, timeout=10).stdout.strip()

    def r(*args):
        return redis(port, *args)

    def enqueue(job_id, durable=False):
        msg = app("job", "probe", job_id, "value-" + job_id)
        check(json.loads(msg)["id"] == job_id, "wrong producer ID")
        if durable:
            check(json.loads(app("jobs", "dispatch", data=msg)) == {"status": "accepted"}, "dispatch")
        else:
            check(app("jobs", "publish", msg) == "published", "publish")

    def result(job_id):
        return jobs / "results/probe" / ("job-" + job_id + ".txt")

    def entries(stream):
        return [(key, json.loads(fields(values)["message"])["id"])
                for key, values in r("XRANGE", stream, "-", "+")]

    def ack(stream, group, key):
        groups = r("XINFO", "GROUPS", stream)
        if len(groups) != 1:
            return False
        item = fields(groups[0])
        return (item["name"] == group and item["last-delivered-id"] == key
                and item["pending"] == 0 and r("XPENDING", stream, group)[0] == 0)

    def queued(kind, job_id):
        key = prefix + ":" + kind
        check(r("ZRANGE", key + "|due", 0, -1) == [job_id] and
              r("HMGET", key + "|job|" + job_id, "state", "attempts") == ["scheduled", "0"],
              f"unexpected {kind} delivery of {job_id}")

    tasks, durable, registry = [prefix + ":" + kind + "|stream" for kind in ("tasks", "durable", "registry")]
    with dev(hf, project, env) as listener:
        check(http_call(listener, "/jobs/task", {"value": "task-value"}) == {"id": "task"}, "submit task")
        enqueue("registered")
        enqueue("durable", durable=True)
        # Include a full scheduler interval to catch accidental schedule startup.
        time.sleep(3.2)
        queued("tasks", "task")
        queued("durable", "durable")
        check(r("EXISTS", tasks, durable) == 0 and not r("XINFO", "GROUPS", registry), "implicit consumer")
        (reg_key, reg_id), = entries(registry)
        check(reg_id == "registered", "unexpected registry entry")
        print("default HTTP only, tasks and durable scheduled, registry unclaimed")

    with dev(hf, project, env, "jobs run"):
        # This exclusive consumer deletes its ticket in the ACK script.
        # A single job and a single generated stream ID allow exact matching.
        def durable_done():
            if not result("durable").exists():
                return False
            info = fields(r("XINFO", "STREAM", durable))
            key = info["last-generated-id"]
            return (info["entries-added"] == 1 and info["length"] == 0
                    and info["max-deleted-entry-id"] == key and ack(durable, "durable", key) and key)

        ticket = wait(durable_done, "durable ACK")
        status = json.loads(app("jobs", "status", "durable"))
        check(status["state"] == "done" and status["attempts"] == 1 and status["generation"] == 0
              and result("durable").read_text() == "VALUE-DURABLE", "durable result")
        queued("tasks", "task")
        check(not r("XINFO", "GROUPS", registry), "registry consumed by jobs run")
        print(f"jobs run durable id=durable ticket={ticket} attempts=1 ACK+XDEL pending=0")
    enqueue("durable-idle", durable=True)

    with dev(hf, project, env, "jobs work"):
        wait(lambda: result(reg_id).exists() and ack(registry, "registry", reg_key), "registry ACK")
        check(result(reg_id).read_text() == "VALUE-REGISTERED", "registry result")
        queued("tasks", "task")
        queued("durable", "durable-idle")
        print(f"jobs work registry id={reg_id} entry={reg_key} pending=0")
    enqueue("registry-idle")
    check([job_id for _, job_id in entries(registry)] == [reg_id, "registry-idle"], "registry sentinel")

    with dev(hf, project, env, "schedule,worker") as listener:
        def tasks_done():
            rows = entries(tasks)
            if len(rows) < 2 or not ack(tasks, "jobs", rows[-1][0]):
                return False
            ids = [job_id for _, job_id in rows]
            check(ids.count("task") == 1 and len(set(ids)) == len(ids), "duplicate task ID")
            for job_id in ids:
                check(job_id == "task" or re.fullmatch(r"tick:\d+", job_id), "unexpected task ID")
                value = "task-value" if job_id == "task" else "scheduled"
                check(http_call(listener, "/jobs/" + job_id) == {"id": job_id, "value": value},
                      "wrong task result")
            return rows

        rows = wait(tasks_done, "HTTP task and scheduled tick")
        print(f"schedule,worker tasks (stream ID, job ID)={rows} pending=0")
    queued("durable", "durable-idle")
    check(ack(registry, "registry", reg_key) and not result("registry-idle").exists()
          and not result("durable-idle").exists(), "unselected consumer wrote a result")
    check(checksum == (project / "dist/SHA256SUMS").read_text()
          == hashlib.sha256(binary.read_bytes()).hexdigest() + "  app\n", "changed dist")
    print("all dev sessions stopped, ports released, temporary directories empty, dist unchanged")


def main():
    def terminate(signum, frame):
        raise SystemExit(128 + signum)

    signal.signal(signal.SIGTERM, terminate)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("hf", type=Path)
    parser.add_argument("--redis-port", type=int)
    args = parser.parse_args()
    check(Path("/proc/self/stat").exists(), "requires Linux /proc")
    if args.redis_port is not None:
        check(0 < args.redis_port <= 65535, "invalid Redis port")
    hf = args.hf.resolve(strict=True)
    with tempfile.TemporaryDirectory() as tmp:
        work = Path(tmp).resolve()
        with isolated_redis(work, args.redis_port) as (port, prefix):
            exercise(hf, work, port, prefix)


if __name__ == "__main__":
    main()
