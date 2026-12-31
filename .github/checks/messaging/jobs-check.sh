#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../../.."
unset M12_DRIVER M12_PHP M12_REDIS HF_M12_CRASH_CHILD M12_SLOT_CHILD HF_HTTP_ADDR HF_HTTP_MAX_JSON_BYTES HF_SHUTDOWN_GRACE
unset M3_INJECT HF_AUDIT_JOBS HF_AUDIT_FAIL HF_JOB_DRIVER HF_JOB_ENDPOINT HF_JOB_RULE HF_ORDER_DIR HF_JOB_DIR
export GOWORK=off GOTOOLCHAIN=local GORACE=atexit_sleep_ms=0 PYTHONDONTWRITEBYTECODE=1
go version
case "${1:-core}" in
    core)
        go test -race -mod=readonly -count=1 -v ./queue/reliable ./schedule ./cmd/hf \
            -run '^Test(Reliable|Slot|JobScaffold|InvalidScaffold)'
        ;;
    php)
        : "${HYPERF_PHP_HOME:?provide the isolated Hyperf runtime}"
        "$HYPERF_PHP_HOME/bin/php" -r 'printf("PHP %s / Swoole %s\n",PHP_VERSION,SWOOLE_VERSION);'
        M12_PHP=1 go test -race -mod=readonly -count=1 -v ./queue/reliable ./schedule \
            -run '^TestHyperf(Retry|Slot)$'
        ;;
    live)
        # Run only with a disposable loopback SQL database and Redis instance.
        export M3_DB_PORT=13306 HF_M12_REDIS_ADDR=127.0.0.1:16379
        M12_REDIS=1 go test -race -mod=readonly -count=1 -timeout=90s -v ./queue/reliable ./queue/redisjob ./schedule \
            -run '^TestLive(Reliable|Slot|JobCrash)'
        work=$(mktemp -d)
        trap 'rm -rf -- "$work"' EXIT
        go run -mod=readonly ./cmd/bridge init
        go build -race -mod=readonly -o "$work/shop" ./cmd/shop
        python3 .github/checks/messaging/jobs-flow.py "$work/shop"
        ;;
    *) echo 'usage: bash .github/checks/messaging/jobs-check.sh [core|php|live]' >&2; exit 2 ;;
esac
