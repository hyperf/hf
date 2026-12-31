#!/usr/bin/env bash
# Only for a fresh disposable loopback MySQL and Redis pair (see .github/checks/core/live.sh).
set -euo pipefail
cd "$(dirname "$0")/../../.."
unset HF_MYSQL_DSN HF_M12_REDIS_ADDR HF_M12_CRASH_CHILD M12_SLOT_CHILD M4B_REDIS_TEST_PORT
unset HF_TEST_COUNTER M10_EXIT_FIXTURE M3_INJECT
export GOWORK=off GOTOOLCHAIN=local GORACE=atexit_sleep_ms=0 M3_DB_PORT=13306
export M4B_LIVE=1 M8_LIVE=1 M9_LIVE=1 M10_LIVE=1 M12_REDIS=1 M19_LIVE=1
go version
log=$(mktemp)
trap 'rm -f -- "$log"' EXIT
go test -race -count=1 -mod=readonly -v -p 1 \
  -run '^Test(Live(M19TrackedCommit|MySQL|DialectQuery|Invalidations|CacheLeaseAndFill|SessionLifecycle|ExclusiveAck|JobCrash|SlotCompetition)|Shared)$' \
  ./{orm,database,modelcache,cache,session,queue/redisstream,queue/redisjob,schedule,counter} | tee "$log"
[[ $(grep -c '^--- PASS: Test' "$log") == 10 ]]
if grep -q -- '--- SKIP:' "$log"; then exit 1; fi
echo 'M19 live: 10 targeted MySQL / Redis tests passed'

bash .github/checks/data/data-boundaries.sh live

bash .github/checks/messaging/redis-boundaries.sh live
