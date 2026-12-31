"""Exercise SIGTERM against an isolated race-instrumented child on loopback."""
import http.client
import json
import os
from pathlib import Path
import select
import signal
import socket
import subprocess
import sys
import tempfile
import time

ROOT = Path(__file__).resolve().parents[1]
ENV = dict(os.environ, GORACE="halt_on_error=1 exitcode=66 atexit_sleep_ms=0",
           GOWORK="off", GOTOOLCHAIN="local", GOPROXY="off")


def check(condition, reason):
    if not condition:
        raise RuntimeError(reason)


def exercise(exe, mode, out):
    prefix = out / mode
    raw = prefix.with_suffix(".stdout")
    stderr = prefix.with_suffix(".stderr")
    trace = prefix.with_suffix(".jsonl")
    result = dict(name=mode, signal="SIGTERM", release_order=[], raw=raw.name, trace=trace.name)
    origin = time.monotonic_ns()
    with raw.open("wb") as stdout, stderr.open("wb") as log, trace.open("w") as events:
        p = subprocess.Popen([exe, mode], bufsize=0, stdin=subprocess.PIPE,
                             stdout=subprocess.PIPE, stderr=log, env=ENV, cwd=ROOT)

        def record(action, **details):
            elapsed = (time.monotonic_ns() - origin) // 1000
            print(json.dumps(dict(us=elapsed, action=action, **details)), file=events, flush=True)

        def expect(name, detail=None):
            check(select.select([p.stdout], [], [], 6)[0], f"{mode}: no {name}")
            line = p.stdout.readline()
            stdout.write(line)
            record("child", line=line.decode().strip())
            parts = line.decode().strip().split(" ", 2)
            check(len(parts) >= 2 and parts[1] == name, f"{mode}: expected {name}, got {line!r}")
            value = parts[2] if len(parts) == 3 else ""
            check(detail is None or detail == value, f"{name}: unexpected {value!r}")
            return value

        client = None
        try:
            expect("own", "A")
            expect("own", "B")
            addr, grace = expect("ready").split()
            host, port = addr.split(":")
            check(host == "127.0.0.1", "expected a loopback listener")
            result["grace_ms"] = int(grace)
            client = http.client.HTTPConnection(host, int(port), timeout=6)
            client.request("GET", "/", headers={"Connection": "close"})
            expect("entered")
            record("SIGTERM", pid=p.pid)
            sent = time.monotonic()
            p.send_signal(signal.SIGTERM)
            expect("listener_closed")
            try:
                with socket.create_connection((host, int(port)), timeout=1):
                    raise RuntimeError("admitted a new connection while draining")
            except ConnectionRefusedError:
                record("connection_refused")
                result["new_connection_refused"] = True

            if mode == "graceful":
                record("allow_return")
                p.stdin.write(b"x")
                response = client.getresponse()
                body = response.read().decode()
                record("response", status=response.status, body=body)
                check((response.status, body) == (200, "complete"), "lost in-flight response")
                result["response"] = {"status": response.status, "body": body}
            else:
                expect("canceled", "context canceled")
                delay = (time.monotonic() - sent) * 1000
                check(delay >= int(grace), "request canceled before grace elapsed")
                result["cancel_ms"] = round(delay, 3)
                try:
                    client.getresponse()
                    raise RuntimeError("expected a closed connection after timeout")
                except (http.client.RemoteDisconnected, ConnectionResetError):
                    record("disconnected")
                    result["response"] = "disconnected"
                if mode == "stuck":
                    check(not select.select([p.stdout], [], [], 0.25)[0] and p.poll() is None,
                          "premature release or exit while handler still running")
                    record("SIGKILL", pid=p.pid)
                    p.kill()
                else:
                    record("allow_return")
                    p.stdin.write(b"x")

            if mode != "stuck":
                expect("handler_return")
                for key in ["B", "A"]:
                    result["release_order"].append(expect("release", key))
                if mode == "graceful":
                    expect("stopped")
                else:
                    expect("timeout", "context deadline exceeded")
            code = p.wait(timeout=6)
            record("exit", code=code)
            result["exit_code"] = code
            expected = {"graceful": 0, "timeout": 1, "stuck": -signal.SIGKILL}
            check(code == expected[mode], f"{mode}: unexpected exit code {code}")
            extra = p.stdout.read()
            stdout.write(extra)
            check(not extra and not stderr.stat().st_size, f"{mode}: unexpected child output")
            return dict(result, ok=True)
        finally:
            if client:
                client.close()
            if p.poll() is None:
                p.kill()
            p.wait()
            p.stdin.close()
            p.stdout.close()


def main(out):
    out.mkdir(parents=True, exist_ok=False)
    report = dict(ok=False, race=True, cases=[])
    try:
        report["go_version"] = subprocess.check_output(
            ["go", "version"], text=True, cwd=ROOT, env=ENV).strip()
        with tempfile.TemporaryDirectory(dir=out) as temp, (out / "go.log").open("w") as log:
            exe = Path(temp) / "sigterm"
            for args in (["test", "-race", "-count=3", "-v", "./httpserver"],
                         ["build", "-buildvcs=false", "-race", "-o", exe, "./httpserver/testdata/sigterm"]):
                print("go", *[exe.name if a == exe else a for a in args], file=log, flush=True)
                subprocess.run(["go", *args], env=ENV, cwd=ROOT, check=True,
                               stdout=log, stderr=subprocess.STDOUT, timeout=300)
            for mode in ("graceful", "timeout", "stuck"):
                report["cases"].append(exercise(exe, mode, out))
        report["ok"] = True
    finally:
        (out / "summary.json").write_text(json.dumps(report, indent=2) + "\n")
    print("httpserver: 3 SIGTERM cases passed with -race")


if __name__ == "__main__":
    if len(sys.argv) != 2:
        raise SystemExit("usage: python3 httpserver/verify.py NEW_OUTPUT_DIRECTORY")
    main(Path(sys.argv[1]).resolve())
