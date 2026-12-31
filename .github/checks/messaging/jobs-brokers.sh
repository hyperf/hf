#!/usr/bin/env bash
# Test reliable delivery with fresh queue, topic, group and Redis key names.
set -euo pipefail
umask 077
cd "$(dirname "$0")/../../.."
target=${1:-all}
case "$target" in
    redis|rabbit|kafka|all) ;;
    *) echo 'usage: bash .github/checks/messaging/jobs-brokers.sh [redis|rabbit|kafka|all]' >&2; exit 2 ;;
esac
export GOWORK=off GOTOOLCHAIN=local PYTHONDONTWRITEBYTECODE=1 GORACE=atexit_sleep_ms=0
go version
if [[ -z "${HF_M12_REDIS_ADDR:-}" ]]; then
    tmp=$(mktemp -d)
    pid=
    cleanup() {
        if [[ -n "${pid:-}" ]]; then
            kill -TERM "$pid" 2>/dev/null || true
            wait "$pid" || true
        fi
        rm -rf -- "$tmp"
    }
    trap cleanup EXIT
    trap 'exit 130' INT TERM
    export HF_M12_REDIS_ADDR=127.0.0.1:16379
    LD_LIBRARY_PATH="${HF_M12_REDIS_LIB:-${LD_LIBRARY_PATH:-}}" \
        "${HF_M12_REDIS_BIN:-redis-server}" --bind 127.0.0.1 --port 16379 --protected-mode yes \
        --daemonize no --dir "$tmp" --save '' --appendonly no --logfile "$tmp/redis.log" &
    pid=$!
    # Only proceed if the Redis replying on this port is our own child.
    python3 - "$pid" <<'PY'
import os, socket, sys, time

pid = sys.argv[1]
for _ in range(100):
    os.kill(int(pid), 0)
    try:
        with socket.create_connection(("127.0.0.1", 16379), timeout=.5) as client:
            client.sendall(b"INFO server\r\n")
            reply = client.makefile("rb")
            header = reply.readline(80)
            if not header.startswith(b"$"):
                raise SystemExit("Unexpected service on loopback port 16379")
            report = reply.read(int(header[1:])).decode().splitlines()
            if "process_id:" + pid not in report:
                raise SystemExit("Redis port 16379 belongs to a different process")
            print(next(line for line in report if line.startswith("redis_version:")))
            break
    except OSError:
        time.sleep(.05)
else:
    raise SystemExit("Redis startup timed out")
PY
fi
go vet -mod=readonly ./queue/redisjob
if [[ "$target" == redis || "$target" == all ]]; then
    M12_DRIVER=redis go test -mod=readonly -race -count=1 -timeout=60s -v -run '^TestLiveTransport$' ./queue/redisjob
fi
if [[ "$target" != redis ]]; then
    bash .github/checks/messaging/rabbit-kafka.sh m12 "$target"
fi
