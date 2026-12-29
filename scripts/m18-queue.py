"""Exercise a generated binary using a fresh namespace on disposable Redis."""
from contextlib import contextmanager
import json
import os
from pathlib import Path
import secrets
import signal
import subprocess
import sys
import time

if not __debug__:
    raise RuntimeError("run with assertions enabled")

work = Path(sys.argv[1])
deploy = work / "deployed"
jobs = work / "jobs"
env = dict(os.environ, HF_ENV="prod", HF_CONFIG_DIR=str(work / "settings"),
           HF_JOB_DIR=str(jobs), HF_CFG__REDIS__PREFIX="m18_" + secrets.token_hex(10),
           HF_CFG__REDIS__ADDR="127.0.0.1:" + os.environ["M18_REDIS_PORT"])
marker = "private-marker"


def command(*args, raw="", failure=None):
    p = subprocess.run(["./app", *args], cwd=deploy, env=env, input=raw,
                       capture_output=True, text=True, timeout=12)
    assert marker not in p.stdout + p.stderr, "sensitive output from " + args[0]
    if failure:
        assert p.returncode != 0 and failure in p.stderr, args[0]
    else:
        assert p.returncode == 0, (args[0], p.returncode)
        return json.loads(p.stdout)


def dispatch(envelope):
    assert command("jobs", "dispatch", raw=json.dumps(envelope)) == {"status": "accepted"}


def status(job, state, attempts, generation=0, reason=""):
    deadline = time.monotonic() + 16
    while True:
        result = command("jobs", "status", job)
        if result == dict(state=state, attempts=attempts, generation=generation, reason=reason):
            return
        if time.monotonic() >= deadline:
            raise AssertionError((job, state, result))
        time.sleep(.1)


@contextmanager
def worker(block=False):
    with (work / "worker.log").open("wb") as log:
        child = subprocess.Popen(["./app", "jobs", "run"], cwd=deploy, stdout=log, stderr=log,
                                 env=dict(env, M18_BLOCK="1" if block else "0"))
        try:
            yield child
            assert child.poll() is None, child.returncode
        finally:
            if block:
                child.kill()
            else:
                child.terminate()
            try:
                code = child.wait(timeout=10)
            except subprocess.TimeoutExpired:
                child.kill()
                child.wait()
                raise
        assert code == (-signal.SIGKILL if block else 0), code
    assert marker.encode() not in (work / "worker.log").read_bytes()


command("jobs", "status", "absent", failure="no such job")
command("jobs", "dispatch", raw='{"private-marker":0}', failure="invalid message")
command("jobs", "dispatch", raw="x" * 65537, failure="invalid message")
message = command("job", "greeting", "same", "hello")
dispatch(message)
dispatch(message)
command("jobs", "dispatch", raw=json.dumps(dict(message, payload=dict(text=marker))), failure="conflict")
assert command("jobs", "stats") == dict(outstanding=1, due=1, dead=0)
with worker(block=True):
    status("same", "done", 1)
    assert (jobs / "results/greeting/job-same.txt").read_text() == "job:greeting:hello"
    dispatch(message)
    assert command("jobs", "stats") == dict(outstanding=0, due=0, dead=0)
    print("same ID before/after completion: one attempt; conflicting body rejected")
    dispatch(dict(id="crash", name="gate", payload={}))
    deadline = time.monotonic() + 10
    while not (deploy / "entered").exists():
        assert time.monotonic() < deadline, "missing handler barrier"
        time.sleep(.01)

status("crash", "running", 1)
with worker():
    status("crash", "done", 2)
    assert (deploy / "recovered").read_text() == "ok"
    print("SIGKILL inside handler; replacement recovered after lease expiry on attempt 2")
    # A directory in place of the result file causes a real transient error.
    blocker = jobs / "results/greeting/job-down.txt"
    blocker.mkdir()
    dispatch(dict(id="down", name="greeting", payload=dict(text=marker)))
    status("down", "scheduled", 1, reason="retry")

with worker():
    status("down", "dead", 3, reason="retry")
    assert command("jobs", "dead") == ["down"]
    assert command("jobs", "stats") == dict(outstanding=0, due=0, dead=1)
    print("retry preserved across restart; exhausted after 3 attempts; dead=1")
    blocker.rmdir()
    assert command("jobs", "replay", "down", "0") == {"status": "scheduled"}
    command("jobs", "replay", "down", "0", failure="conflict")
    status("down", "done", 1, generation=1)
    assert blocker.read_text() == "job:greeting:" + marker
    assert command("jobs", "stats") == dict(outstanding=0, due=0, dead=0)
    print("generation 0 replayed once; stale replay refused; generation 1 succeeded")
    dispatch(dict(id="missing", name=marker, payload=dict(text=marker)))
    status("missing", "dead", 1, reason="permanent")
    assert command("jobs", "dead") == ["missing"]
    assert command("jobs", "stats") == dict(outstanding=0, due=0, dead=1)

print("unknown handler parked immediately; diagnostics redacted; SIGTERM exit 0")
