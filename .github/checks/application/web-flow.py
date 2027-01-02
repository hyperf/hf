"""Run only the generated executable, with per-run credentials on loopback."""
import contextlib
import http.client
import json
import os
from pathlib import Path
import secrets
import select
import subprocess
from urllib.parse import urlencode

# Go's http.StatusText still uses the older phrases for these two codes.
STATUS_TEXT = {**http.client.responses, 413: "Request Entity Too Large", 422: "Unprocessable Entity"}

reader, writer = secrets.token_hex(32), secrets.token_hex(32)
temp = Path("uploads").resolve()
temp.mkdir()
base = dict(os.environ, HF_HTTP_ADDR="127.0.0.1:0", HF_ORDER_DIR=str(Path("data").resolve()),
            HF_HTTP_MAX_JSON_BYTES="2048", HF_SHUTDOWN_GRACE="5s", TMPDIR=str(temp))
enabled = dict(base, HF_API_READER=reader, HF_API_WRITER=writer)


def check(ok, message):
    if not ok:
        raise AssertionError(message)


@contextlib.contextmanager
def serve(env):
    proc = subprocess.Popen(["./notebook", "serve"], env=env, text=True,
                            stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    try:
        check(select.select([proc.stdout], [], [], 10)[0], "missing listener")
        line = proc.stdout.readline().strip()
        check(line.startswith("LISTEN 127.0.0.1:"), "expected loopback")
        yield line.split()[-1]
    finally:
        if proc.poll() is None:
            proc.terminate()
        try:
            out, err = proc.communicate(timeout=10)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.communicate()
            raise
        check(reader not in out + err and writer not in out + err, "credential in log")
        check(proc.returncode == 0, "server or race detector failed")


def call(method, path, status, token=None, body=None, kind="application/json"):
    client = http.client.HTTPConnection(host, timeout=8)
    headers = {"Content-Type": kind}
    if token:
        headers["Authorization"] = "Bearer " + token
    if isinstance(body, dict):
        body = json.dumps(body, ensure_ascii=False).encode()
    try:
        client.request(method, path, body, headers)
        res = client.getresponse()
        data = res.read()
        check(res.status == status, f"{method} {path} expected {status}, got {res.status}")
        check(reader.encode() not in data and writer.encode() not in data, "credential in response")
        if method == "HEAD":
            check(not data, "HEAD body")
            return res.headers, None
        if path == "/healthz":
            check(data == b"ok", "public route unavailable")
            return res.headers, None
        check(res.getheader("Content-Type") == "application/json", "non-JSON response")
        value = json.loads(data)
        if status >= 400:
            check(value["status"] == status and value["message"] == STATUS_TEXT[status],
                  f"unexpected error envelope for {status}")
        return res.headers, value
    finally:
        client.close()


def upload(content, status, token=writer, name="file"):
    boundary = "hf-" + secrets.token_hex(12)
    body = (f'--{boundary}\r\nContent-Disposition: form-data; name="{name}"; '
            'filename="untrusted.txt"\r\nContent-Type: text/plain\r\n\r\n').encode()
    body += content + f"\r\n--{boundary}--\r\n".encode()
    _, result = call("POST", "/desk/v1/inspect", status, token, body,
                     "multipart/form-data; boundary=" + boundary)
    check(not list(temp.iterdir()), "temporary upload leaked")
    return result


note = "/desk/v1/notes/7"
with serve(base) as host:
    call("GET", "/healthz", 200)
    call("GET", note, 401, reader)
invalid = subprocess.run(["./notebook", "serve"], env=dict(enabled, HF_API_READER=writer),
                         capture_output=True, timeout=10)
check(invalid.returncode != 0 and writer.encode() not in invalid.stdout + invalid.stderr,
      "identical credentials accepted or logged")
print("offline binary: default deny, invalid configuration rejected, original health route available")

with serve(enabled) as host:
    headers, _ = call("GET", note, 401)
    check(headers["WWW-Authenticate"] == "Bearer", "challenge missing")
    headers, _ = call("GET", note, 401, secrets.token_hex(32))
    check("invalid_token" in headers["WWW-Authenticate"], "token error")
    headers, _ = call("PUT", note, 403, reader, {"title": "no"})
    check("insufficient_scope" in headers["WWW-Authenticate"], "scope error")
    call("GET", "/missing", 404)
    headers, _ = call("DELETE", note, 405, writer)
    check(headers["Allow"] == "GET, PUT, PATCH", "Allow mismatch")
    print("401 challenge, 403 scope, JSON 404 and 405 Allow verified")
    call("PUT", note + "?title=x", 400, writer, {"title": "shadow"})
    call("PUT", note, 400, writer, b'{"title":"a","title":"b"}')
    call("PUT", note[:-1] + "256", 400, writer, {"title": "overflow"})
    _, problem = call("PUT", note, 422, writer, {"title": ""})
    check("title" in problem["errors"], "validation errors lost")
    call("PUT", note, 413, writer, {"title": "x" * 1500})
    call("PUT", note, 415, writer, b"title=no", "application/x-www-form-urlencoded")
    headers, value = call("PUT", note, 201, writer, {"title": "深圳"})
    check(headers["Location"] == note and value == {"title": "深圳", "id": 7}, "location or JSON")
    call("PATCH", note, 200, writer, urlencode({"title": "高州 + 深圳"}), "application/x-www-form-urlencoded")
    _, value = call("GET", note + "?compact=true", 200, reader)
    check(value == {"title": "高州 + 深圳"}, "form or query binding")
    print("path, query, JSON and form binding; 400/413/415/422; Unicode write, Location and read back")
    call("HEAD", note, 200, reader)
    headers, _ = call("GET", note, 429, reader)
    check(int(headers["Retry-After"]) > 0, "retry delay")
    _, value = call("GET", note, 200, writer)
    check(value["viewer"] == "writer" and value["id"] == 7, "budget shared across users")
    print("HEAD charged to reader; 429 Retry-After; writer quota independent")
    upload(b"\0", 403, reader)
    upload(b"a" * 4097, 413)
    upload(b"\x89PNG\r\n\x1a\n" + bytes(48), 415)
    upload(b"text", 422, name="unknown")
    result = upload("深圳\nGo\n".encode(), 200)
    check(result == {"type": "text/plain", "bytes": 10, "newlines": 2}, "file inspection")
    print("multipart scope before body, size and media rejection, exact contents and zero temporary residue")
