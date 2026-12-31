#!/usr/bin/env bash
# Live tests own disposable loopback services. A busy port must fail setup.
set -euo pipefail
cd "$(dirname "$0")/../../.."
export GOWORK=off GOTOOLCHAIN=local GORACE=atexit_sleep_ms=0
unset M29_LIVE M23_LIVE M23_PASSWORD M12_REDIS HF_M12_REDIS_ADDR HF_M12_CRASH_CHILD
unset M4B_BROKER M4_RABBIT_PASSWORD HF_MYSQL_DSN
log=$(mktemp)
containers=()
cleanup() {
  rm -f -- "$log"
  for id in "${containers[@]}"; do docker rm -f "$id" >/dev/null || true; done
}
trap cleanup EXIT
start() {
  local id
  id=$(docker run --rm -d "$@")
  containers=("$id" "${containers[@]}")
}
ready() {
  local id=$1
  shift
  for _ in {1..45}; do
    if docker exec "$id" "$@" >/dev/null 2>&1; then return; fi
    sleep 2
  done
  echo "Queue test container not ready" >&2
  exit 1
}
case "${1:-core}" in
  core)
    python3 .github/checks/core/check-tests.py
    tests=(TestInboxInputs TestDeadQueueInputs TestRetryHint TestReliableConfig
           TestReliableAttempt TestM17InvocationReliable)
    ;;
  live)
    export M29_LIVE=1 M23_LIVE=1 M12_REDIS=1 M3_DB_PORT=13306 M4B_BROKER=rabbit
    M4_RABBIT_PASSWORD=$(python3 -c 'import secrets; print(secrets.token_hex(18))')
    export M4_RABBIT_PASSWORD
    export RABBITMQ_DEFAULT_PASS="$M4_RABBIT_PASSWORD"
    start -p 127.0.0.1:15672:5672 -e RABBITMQ_DEFAULT_USER=hf4 -e RABBITMQ_DEFAULT_PASS rabbitmq:4.1
    unset RABBITMQ_DEFAULT_PASS
    start -p 127.0.0.1:13306:3306 -e MYSQL_RANDOM_ROOT_PASSWORD=yes -e MYSQL_DATABASE=m3test \
      -e MYSQL_USER=m3 -e MYSQL_PASSWORD=m3test mysql:8.4
    start -p 127.0.0.1:16379:6379 -p 127.0.0.1:17379:6379 redis:8.0
    ready "${containers[0]}" redis-cli ping
    ready "${containers[1]}" mysql -h127.0.0.1 -um3 -pm3test m3test -e 'SELECT 1'
    ready "${containers[2]}" rabbitmq-diagnostics -q check_running
    tests=(TestLiveInboxCommit TestLiveNativeDeadLetter TestLiveDisconnectAfterCommit
           TestLiveMandatoryAndRecovery TestLivePublisher TestLivePublisherOptions TestLiveDeferredReplay TestLiveReliableRace
           TestLiveReliableRestart TestLiveJobCrash TestM23LostReceipts TestLiveGenerationAndStats)
    ;;
  *) echo 'usage: reliable-queue.sh core|live' >&2; exit 2 ;;
esac
pattern=$(IFS='|'; echo "${tests[*]}")
go test -mod=readonly -race -count=1 -timeout=120s -v -run "^($pattern)$" \
  ./queue/outbox ./queue/rabbit ./queue/redisjob | tee "$log"
for name in "${tests[@]}"; do
  grep -qF -- "--- PASS: $name (" "$log" || { echo "missing pass: $name" >&2; exit 1; }
done
