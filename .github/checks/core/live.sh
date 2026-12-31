#!/usr/bin/env bash
# Run on new, disposable loopback MySQL and Redis services only.
set -euo pipefail
unset M14_COLLECTOR_URL OTEL_EXPORTER_OTLP_TRACES_ENDPOINT HF_POLICY_KIND HF_POLICY_SOURCE HF_POLICY_TOKEN
unset M13_PHP M13_GRPC_SHOP M13_CHECKOUT_PHP
unset M12_DRIVER M12_REDIS M12_PHP HF_M12_CRASH_CHILD M12_SLOT_CHILD HF_JOB_DIR
unset M10_LIVE M10_PHP M10_REPLICA M10_REPLICA_PASSWORD M10_EXIT_FIXTURE HF_MYSQL_DSN
unset M9_LIVE M9_PHP M9_PG M9_MSSQL
unset HF_HTTP_ADDR HF_HTTP_MAX_JSON_BYTES HF_SHUTDOWN_GRACE HF_ORDER_DIR
cd "$(dirname "$0")/../../.."
export GOTOOLCHAIN=local GOWORK=off M3_DB_PORT=13306
export GORACE=atexit_sleep_ms=0
unset HF_RPC_NODES HF_RPC_CONSUL HF_RPC_ETCD HF_RPC_NACOS HF_RPC_DEBUG HF_AUDIT_JOBS HF_AUDIT_FAIL HF_JOB_DRIVER HF_JOB_RULE HF_JOB_ENDPOINT M3_INJECT HF_PORTAL_TENANT M6_ES_URL M6_OBJECT_URLS M6_SHOP
go run ./cmd/bridge init
M4_LIVE=1 M3_LIVE=1 go test -race -count=1 -v ./async ./data
M4B_LIVE=1 go test -race -count=1 -v ./queue/outbox ./queue/redisstream ./counter ./schedule
bin=$(mktemp -d)
trap 'rm -rf -- "$bin"' EXIT
go build -race -o "$bin/shop" ./cmd/shop
python3 .github/checks/application/order-flow.py "$bin/shop"
python3 .github/checks/messaging/broker-flow.py "$bin/shop"
python3 .github/checks/services/registry-flow.py "$bin/shop"
M3_LIVE=1 go test -race -count=1 -v ./scout -run '^TestLiveMySQLAfterCommit$'
M6_SHOP="$bin/shop" go test -race -count=1 -timeout=75s -v ./modules/checkout -run '^TestLivePortal$'
bash .github/checks/application/foundation-check.sh live
bash .github/checks/data/orm-check.sh live
bash .github/checks/data/migrations-check.sh live
bash .github/checks/messaging/jobs-check.sh live
bash .github/checks/services/services-grpc.sh live
