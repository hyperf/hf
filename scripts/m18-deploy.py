"""Run a generated service through dependency loss, recovery and SIGTERM."""
from contextlib import contextmanager
from pathlib import Path
import http.client
import os
import secrets
import select
import shutil
import socket
import subprocess
import sys
import time

if not __debug__:
    raise RuntimeError("assertions required")

root = Path(sys.argv[1]).resolve()
source, deploy, mount = root / "shop", root / "deployed", root / "private"
mount.mkdir(mode=0o700)
app = deploy / "app"
dsn = "m3:m3test@tcp(127.0.0.1:13306)/m3test?parseTime=true&loc=UTC"
password = secrets.token_hex(24)
marker = "private-marker"
hidden = [password, "m3test", marker, str(mount)]
assert all(x.encode() not in app.read_bytes() for x in hidden)
with socket.socket() as s:
    s.bind(("127.0.0.1", 0))
    redis_port = s.getsockname()[1]
env = dict(os.environ, HF_ENV="production", HF_CONFIG_DIR=str(source / "config"),
           HF_SECRETS_DIR=str(mount), HF_CFG__APP__NAME="checkout",
           HF_HTTP_ADDR="127.0.0.1:0",
           HF_CFG__REDIS__ADDR=f"127.0.0.1:{redis_port}",
           HF_CFG__REDIS__PREFIX="checkout_" + secrets.token_hex(6))


def check(command, *args, failure=None, **extra):
    p = subprocess.run([command, *args], cwd=deploy, env=dict(env, **extra),
                       timeout=60, capture_output=True, text=True)
    assert not any(x in p.stdout + p.stderr for x in hidden), "sensitive diagnostic"
    if failure:
        assert p.returncode != 0 and failure in p.stderr and "LISTEN" not in p.stdout, failure
    else:
        assert p.returncode == 0, (args[0], p.returncode)
    return p.stdout.strip()


@contextmanager
def redis():
    conf = root / "redis.conf"
    conf.write_text(f'bind 127.0.0.1\nport {redis_port}\nsave ""\nappendonly no\nrequirepass {password}\n')
    conf.chmod(0o644)  # only accessible inside the private work dir and fixture
    process = cid = None
    try:
        if shutil.which("redis-server"):
            process = subprocess.Popen(["redis-server", str(conf)], cwd=root,
                                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        else:
            cid = subprocess.check_output([
                "docker", "run", "--rm", "-d", "--network=host", "-v",
                f"{conf}:/fixture.conf:ro", "redis:8.0", "redis-server", "/fixture.conf"
            ], text=True, timeout=60).strip()
        deadline = time.monotonic() + 12
        while True:
            if process is not None:
                assert process.poll() is None, "Redis fixture failed"
            try:
                with socket.create_connection(("127.0.0.1", redis_port), timeout=1) as sock:
                    sock.sendall(b"PING\r\n")
                    assert sock.recv(128).startswith(b"-NOAUTH")
                break
            except OSError:
                assert time.monotonic() < deadline, "Redis fixture timed out"
                time.sleep(.1)
        yield
    finally:
        if process is not None:
            process.terminate()
            try:
                process.wait(timeout=5)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()
        if cid:
            subprocess.run(["docker", "stop", "--time=5", cid], stdout=subprocess.DEVNULL,
                           check=True, timeout=15)


def request(path):
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
    try:
        conn.request("GET", path)
        response = conn.getresponse()
        body = response.read().decode()
        assert not any(x in body for x in hidden)
        return response.status
    finally:
        conn.close()


def wait_status(path, code, timeout=8):
    end = time.monotonic() + timeout
    while request(path) != code:
        assert time.monotonic() < end, (path, code)
        time.sleep(.02)


check(app, "serve", failure="mounted secret")
(mount / "database.dsn").write_text(dsn + "\n")
(mount / "redis.password").write_text(password + "\n")
check(app, "serve", failure="environment override", HF_CFG__REDIS__PASSWORD=marker)
check(app, "serve", failure="termination_grace", HF_SHUTDOWN_GRACE="19s")
check(app, "serve", failure="app.name", HF_CFG__APP__NAME="")
check(root / "hf", "doctor", str(source), failure="environment override", HF_CFG__DATABASE__DSN=marker)
assert "assembly OK" in check(root / "hf", "doctor", str(source))
print("mounted secrets and doctor OK; missing file, duplicate source, empty app name and insufficient shutdown budget refused before LISTEN")
check(app, "catalog", "migrate")
check(app, "app", "preflight", failure="dependencies not ready")
server = None
errors = root / "stderr"
try:
    with redis(), errors.open("wb") as err:
        assert check(app, "app", "preflight") == "production preflight OK"
        server = subprocess.Popen([app, "serve"], cwd=deploy, env=env, stdout=subprocess.PIPE, stderr=err)
        assert select.select([server.stdout], [], [], 10)[0], "listener timed out"
        address = server.stdout.readline().decode().strip()
        assert address.startswith("LISTEN 127.0.0.1:")
        port = int(address.rsplit(":", 1)[1])
        assert request("/healthz") == request("/readyz") == 200
    wait_status("/readyz", 503)
    assert request("/healthz") == 200
    with redis():
        wait_status("/readyz", 200)
        assert server.poll() is None
        print("MySQL schema and authenticated Redis verified; Redis stop/restart: readiness 200 -> 503 -> 200, liveness 200, same PID")
        server.terminate()
        wait_status("/readyz", 503, timeout=1.5)
        assert request("/healthz") == 200 and request("/items/1") == 503
        assert server.wait(timeout=10) == 0
        print("SIGTERM: draining readiness 503, business 503, liveness 200, clean exit 0")
finally:
    if server and server.poll() is None:
        server.kill()
        server.wait()
    if errors.exists():
        assert all(x not in errors.read_text() for x in hidden), "sensitive server log"
