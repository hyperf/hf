#!/usr/bin/env bash
# Live mode owns its entire Redis topology. Never reconfigure a caller's server.
set -euo pipefail
cd "$(dirname "$0")/../../.."
export GOWORK=off GOTOOLCHAIN=local GORACE=atexit_sleep_ms=0
unset M23_PASSWORD M23_LIVE M23_SWITCH HF_MYSQL_DSN
log=$(mktemp)
container=""
cleanup() {
  if [[ -n "$container" ]]; then docker rm -f "$container" >/dev/null; fi
  rm -f -- "$log"
}
trap cleanup EXIT
run() {
  local count=$1 package=$2 test=$3
  go test -race -count="$count" -mod=readonly -timeout=100s -v -run "^$test$" "./$package" | tee "$log"
  [[ $(grep -c "^--- PASS: $test " "$log") == "$count" ]]
  if grep -q -- '--- SKIP:' "$log"; then exit 1; fi
}
go version
case "${1:-core}" in
  core)
    gofmt -d cache/{cache,refresh,refresh_test}.go queue/redisstream/{redis,redis_test,sentinel_test}.go queue/redisjob/receipt_test.go | tee "$log"
    test ! -s "$log"
    run 3 cache TestM23RefreshInputs
    ;;
  live)
    export M3_DB_PORT=13306 M23_LIVE=1
    M23_PASSWORD=$(python3 -c 'import secrets; print(secrets.token_hex(24))')
    export M23_PASSWORD
    container=$(docker run --rm -d --network host --user redis -e M23_PASSWORD --entrypoint sh redis:8.0 -ec '
      cd /tmp
      mkdir primary replica
      start() {
        redis-server --bind 127.0.0.1 --requirepass "$M23_PASSWORD" --masterauth "$M23_PASSWORD" \
          --appendonly no --save "" --repl-diskless-sync-delay 0 "$@" &
      }
      start --port 17379 --dir /tmp/primary
      start --port 17380 --dir /tmp/replica --replicaof 127.0.0.1 17379
      cat > /tmp/sentinel.conf <<EOF
bind 127.0.0.1
port 27379
dir /tmp
requirepass $M23_PASSWORD
sentinel monitor m23 127.0.0.1 17379 1
sentinel auth-pass m23 $M23_PASSWORD
sentinel down-after-milliseconds m23 5000
sentinel failover-timeout m23 15000
EOF
      exec redis-server /tmp/sentinel.conf --sentinel
    ')
    for port in 17379 17380 27379; do
      for i in {1..60}; do
        if docker exec "$container" sh -c 'REDISCLI_AUTH=$M23_PASSWORD redis-cli -p "$1" ping' sh "$port" | grep -qx PONG; then break; fi
        if [[ $i == 60 ]]; then echo "private Redis startup failed on $port" >&2; exit 1; fi
        sleep 0.25
      done
    done
    run 3 cache TestM23RefreshRedis
    run 3 queue/redisjob TestM23LostReceipts
    export M23_SWITCH=1
    run 1 queue/redisstream TestM23Sentinel
    ;;
  *) echo "usage: bash .github/checks/messaging/redis-boundaries.sh [core|live]" >&2; exit 2 ;;
esac
echo "M23 ${1:-core} passed"
