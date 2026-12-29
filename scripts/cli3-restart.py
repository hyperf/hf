#!/usr/bin/env python3
"""Linux black-box check of hf dev on a generated, offline minimal project."""
import hashlib
from http.client import HTTPConnection, HTTPException
import json
import os
from pathlib import Path
import signal
import socket
import subprocess
import sys
from tempfile import TemporaryDirectory
import time


PROBE = '''package app

import (
    "context"
    "fmt"
    "net/http"
    "os"

    "github.com/hyperf/hf/src/web"
)

//hyperf:route GET /pid
func DevPID(_ *http.Request, app *Application) (web.Response, error) {
    return web.Text(200, fmt.Sprintf("%d %s REVISION", os.Getpid(), app.Name)), nil
}

//hyperf:command jobs run
func UnexpectedWorker(context.Context, []string) (string, error) {
    return "", os.WriteFile(os.Getenv("CLI3_WORKER_MARKER"), []byte("started"), 0600)
}
'''
REPAIRED = '''
//hyperf:route GET /repaired
func Repaired(_ *http.Request) (web.Response, error) {
    return web.Text(200, "repaired"), nil
}
'''
BUILD = "hf dev: building"
FAILED = "hf dev: build failed; previous application still running"


def check(ok, reason):
    if not ok:
        raise RuntimeError(reason)


def session(sid):
    # Includes descendants that have their own process group, even after
    # reparenting. Only examine the private session created by this test.
    children = set()
    for path in Path("/proc").iterdir():
        if path.name.isdecimal():
            pid = int(path.name)
            try:
                if os.getsid(pid) == sid:
                    children.add(pid)
            except (ProcessLookupError, PermissionError):
                pass
    return children


def get(port, path):
    conn = HTTPConnection("127.0.0.1", port, timeout=3)
    try:
        conn.request("GET", path)
        resp = conn.getresponse()
        body = resp.read().decode()
        return body if resp.status == 200 else None
    except (OSError, HTTPException):
        return None
    finally:
        conn.close()


def exercise(hf, work):
    root, tmp = work/"demo", work/"tmp"
    tmp.mkdir()
    worker = work/"unexpected-worker"
    env = {k: v for k, v in os.environ.items() if not k.startswith("HF_")}
    env.update(HF_ENV="local", CLI3_WORKER_MARKER=str(worker), GOPROXY="off", GONOPROXY="none",
               GOWORK="off", GOTOOLCHAIN="local", TMPDIR=str(tmp), GOTMPDIR=str(tmp))

    def setup(cwd, *args):
        subprocess.run([hf, *args], cwd=cwd, env=env, check=True, timeout=240)

    setup(work, "new", "--preset", "minimal", "demo", "example.org/cli3")
    module = root/"modules/app"
    probe, config = module/"probe.go", root/"config/local.json"

    def save(path, content):
        # One atomic editor-style save. The staging file is outside the tree.
        staging = work/"pending"
        staging.write_text(content, encoding="utf-8")
        staging.replace(path)

    def source(n, repaired=False):
        save(probe, PROBE.replace("REVISION", str(n)) + (REPAIRED if repaired else ""))

    source(0)
    setup(root, "generate", ".")
    setup(root, "build", ".")
    dist = root/"dist"

    def deployment():
        data = (dist/"SHA256SUMS").read_bytes()
        digest = hashlib.sha256((dist/"app").read_bytes()).hexdigest()
        check(data == f"{digest}  app\n".encode(), "invalid deployment checksum")
        return digest, data, {p.name for p in dist.iterdir()}

    original = deployment()
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        port = listener.getsockname()[1]
    addr = f"127.0.0.1:{port}"
    env["HF_HTTP_ADDR"] = addr
    out, err = work/"stdout", work/"stderr"

    def start():
        with out.open("ab") as stdout, err.open("ab") as stderr:
            return subprocess.Popen([hf, "dev"], cwd=module, env=env, stdin=subprocess.DEVNULL,
                                    stdout=stdout, stderr=stderr, start_new_session=True)

    proc = start()
    pids = set()

    def counts():
        logs = err.read_text(errors="replace")
        return logs.count(BUILD), logs.count(FAILED), out.read_text(errors="replace").count(f"LISTEN {addr}\n")

    def wait(reason, condition, timeout=120):
        deadline = time.monotonic()+timeout
        while time.monotonic() < deadline:
            check(proc.poll() is None, f"hf dev exited with {proc.returncode} during {reason}")
            if condition():
                return
            time.sleep(0.05)
        raise RuntimeError(f"timeout during {reason}, counts={counts()}, processes={session(proc.pid)}")

    def ready(name, revision):
        expected = len(pids)+1
        wait(f"listener {expected}", lambda: counts()[2] >= expected)
        wait(f"HTTP {name}/{revision}", lambda: get(port, "/pid") is not None, 10)
        response = get(port, "/pid") or ""
        pid, _, state = response.partition(" ")
        check(pid.isdecimal() and int(pid) not in pids and state == f"{name} {revision}",
              f"unexpected probe response {response!r}")
        pid = int(pid)
        pids.add(pid)
        wait("previous process exit", lambda: session(proc.pid) == {proc.pid, pid}, 10)
        check(not worker.exists() and get(port, "/healthz") == "ok", "expected HTTP only")
        check(counts()[2] == expected, "extra listener")
        return response

    def stable(response):
        start = counts()
        time.sleep(1.2)
        check(counts() == start and get(port, "/pid") == response, "unexpected rebuild or restart")

    def failed(response, path, text):
        previous = counts()
        save(path, text)
        wait("failed build", lambda: counts()[1] > previous[1])
        check(counts()[1:] == (previous[1]+1, previous[2]), "unexpected switch on failed build")
        check(get(port, "/pid") == response, "failed build lost the previous application")
        stable(response)

    def interrupt():
        proc.send_signal(signal.SIGINT)
        check(proc.wait(timeout=25) == 0, "unclean Ctrl+C")
        deadline = time.monotonic()+2
        while session(proc.pid) and time.monotonic() < deadline:
            time.sleep(0.05)
        check(not session(proc.pid), "surviving dev processes")
        with socket.socket() as rebound:
            rebound.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            rebound.bind(("127.0.0.1", port))
            rebound.listen()
        check(original == deployment(), "deployment changed")
        check(not list(tmp.iterdir()) and not list(root.rglob(".hf-*")), "temporary artifacts remain")
        check(not worker.exists(), "started an unrequested worker")

    try:
        running = ready("app-local", 0)
        stable(running)
        ignored = [root/"wired/manifest.json", root/"wired/zz_hyperf.gen.go"]
        old = {path: path.read_text() for path in ignored}
        for path in ignored:
            save(path, old[path]+"\n")
        save(dist/"ignored.go", "invalid Go")
        save(dist/"ignored.json", "{}")
        stable(running)
        for path in ignored:
            save(path, old[path])
        (dist/"ignored.go").unlink()
        (dist/"ignored.json").unlink()
        stable(running)

        previous = counts()
        for i in range(1, 11):
            source(i)
            time.sleep(0.01)
        running = ready("app-local", 10)
        stable(running)
        check(counts() == (previous[0]+1, previous[1], previous[2]+1), "save burst not coalesced")
        print("CLI-3: ignored assembly/dist changes, ten saves produced one build and one restart", flush=True)

        name = "changed"
        save(config, json.dumps({"app": {"name": name}}))
        running = ready(name, 10)
        failed(running, probe, "package app\nfunc invalid(\n")
        source(11, True)
        running = ready(name, 11)
        check(get(port, "/repaired") == "repaired", "new route missing after syntax repair")

        # A main-package type error reaches the final binary build after
        # assembly generation and verification have succeeded.
        broken = root/"broken.go"
        failed(running, broken, "package main\nvar _ = undefinedCLI3Symbol\n")
        broken.unlink()
        source(12, True)
        ready(name, 12)
        print("CLI-3: local.json, syntax and compile failures, PID preservation and recovery verified", flush=True)

        revision = 12
        for i in range(1, 21):
            if i % 2:
                revision += 1
                source(revision, True)
            else:
                name = f"config-{i}"
                save(config, json.dumps({"app": {"name": name}}))
            running = ready(name, revision)
            check(get(port, "/repaired") == "repaired", "lost repaired route")
            print(f"CLI-3: restart {i}/20 on {addr} -> {running}", flush=True)
        stable(running)
        check(counts()[1:] == (2, 25), f"unexpected failures or switches: {counts()}")
        interrupt()
        print(f"CLI-3: {len(pids)} HTTP processes, Ctrl+C released port, clean deployment and scratch")

        # Exercise the cancellation path with both an active HTTP service and
        # a separate compiler group. The marker alone precedes process start.
        proc = start()
        running = ready(name, revision)
        active = {proc.pid, int(running.split()[0])}
        previous = counts()
        source(revision + 1, True)
        wait("compiler startup", lambda: counts()[0] > previous[0] and session(proc.pid) > active, 15)
        interrupt()
        check(counts()[1:] == previous[1:], "switched or failed during cancellation")
        print("CLI-3: Ctrl+C during rebuild reaped both groups and removed temporary files")
    except BaseException:
        print(out.read_text(errors="replace")[-2048:], err.read_text(errors="replace")[-4096:], file=sys.stderr)
        raise
    finally:
        if proc.poll() is None:
            proc.terminate()
            try:
                proc.wait(timeout=15)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)
        for pid in session(proc.pid):
            try:
                os.kill(pid, signal.SIGKILL)
            except ProcessLookupError:
                pass


def terminate(signum, frame):
    raise SystemExit(128+signum)


if __name__ == "__main__":
    signal.signal(signal.SIGTERM, terminate)
    if len(sys.argv) != 2 or not Path(sys.argv[1]).is_absolute() or sys.platform != "linux":
        raise SystemExit("usage on Linux: python3 scripts/cli3-restart.py /absolute/path/to/hf")
    with TemporaryDirectory(prefix="cli3-restart-") as folder:
        exercise(Path(sys.argv[1]).resolve(strict=True), Path(folder).resolve())
