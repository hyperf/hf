#!/usr/bin/env bash
# Isolated loopback Redis only. No database, message broker or shell client needed.
set -euo pipefail
cd "$(dirname "$0")/../../.."
export GOWORK=off GOTOOLCHAIN=local GORACE=atexit_sleep_ms=0
unset HF_ENV HF_CONFIG_DIR HF_HTTP_ADDR HF_HTTP_MAX_JSON_BYTES HF_SHUTDOWN_GRACE HF_JOB_DIR
for name in ${!HF_CFG__@}; do unset "$name"; done
export M18_REDIS_PORT="${M18_REDIS_PORT:-16379}"
[[ "$M18_REDIS_PORT" =~ ^[1-9][0-9]{0,4}$ && "$M18_REDIS_PORT" -le 65535 ]]
go version
M4B_LIVE=1 M4B_REDIS_TEST_PORT="$M18_REDIS_PORT" M12_REDIS=1 HF_M12_REDIS_ADDR="127.0.0.1:$M18_REDIS_PORT" \
  go test -race -mod=readonly -count=1 -v -run '^Test(M18|BlockedRenewalCancelsHandler|LiveExclusiveAck|LiveGenerationAndStats)' ./queue/redisstream ./queue/redisjob
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
go build -mod=readonly -o "$work/hf" ./cmd/hf
"$work/hf" new --with queue "$work/demo" example.org/demo
"$work/hf" make service greeting "$work/demo"
# This test-only handler signals that the lease is held, then blocks in the
# first process. A replacement performs the same job without the barrier.
cat > "$work/demo/modules/app/gate.go" <<'GO'
package app

import (
    "context"
    "os"
)

type Gate struct{}

//hyperf:job gate
func Hold(ctx context.Context, id string, in Gate) error {
    if os.Getenv("M18_BLOCK") == "1" {
        if err := os.WriteFile("entered", []byte("held"), 0600); err != nil {
            return err
        }
        <-ctx.Done()
        return ctx.Err()
    }
    return os.WriteFile("recovered", []byte("ok"), 0600)
}
GO
cp -R .github/checks/application/testdata/explicit/modules/dispatch "$work/demo/modules/"
cp -R .github/checks/core/testdata/job-outcomes/. "$work/demo/"
"$work/hf" generate "$work/demo"
(cd "$work/demo" && go test -race -mod=readonly -count=1 -timeout=90s -v -run '^Test(JobOutcomes|TraceDelivery)$' .) | tee "$work/results"
if grep -q -- '--- SKIP:' "$work/results"; then exit 1; fi
for path in direct worker; do
    for mode in temporary cleanup-timeout success permanent timeout panic exhaust; do
        grep -qF -- "--- PASS: TestJobOutcomes/$path/$mode (" "$work/results"
    done
done
for producer in plain trace legacy; do
    for consumer in plain trace; do
        grep -qF -- "--- PASS: TestTraceDelivery/$producer-$consumer (" "$work/results"
    done
done
"$work/hf" build "$work/demo"
mv "$work/demo/dist" "$work/deployed"
mv "$work/demo/config" "$work/settings"
(cd "$work/deployed" && sha256sum -c SHA256SUMS)
python3 -B .github/checks/core/stability-queue.py "$work"
