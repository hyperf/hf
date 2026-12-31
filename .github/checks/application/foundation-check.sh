#!/usr/bin/env bash
# Only "live" accesses the disposable MySQL and Redis instances.
set -euo pipefail
cd "$(dirname "$0")/../../.."
export GOWORK=off GOTOOLCHAIN=local GORACE=atexit_sleep_ms=0
unset HF_HTTP_ADDR HF_HTTP_MAX_JSON_BYTES HF_SHUTDOWN_GRACE HF_ORDER_DIR M8_LIVE M8_PHP
unset HF_RPC_NODES HF_RPC_ETCD HF_RPC_NACOS HF_RPC_CONSUL HF_RPC_DEBUG HF_PORTAL_TENANT HF_AUDIT_JOBS M3_INJECT
go version
case "${1:-core}" in
    core)
        go test -mod=readonly -race -count=1 -v ./{logger,codec/json,serializer,macro,macroable,stringable,resource,web} \
            ./validation ./internal/acceptance \
            -run '^Test(FoundationReference|Channels|TypedJSON|MixedJSON|DecodeRejectsPartialValues|DecodeNull|LocalMacros|MixedRegistry|Unicode|ProjectionAndConditionalFields|Pagination|InvalidPageNeverProjects|RulesAndErrorOrder|PresenceAndJSONTypes|InvalidSchemaAndInput|FormRequestAuthorization|JSONExceptions)$'
        bash .github/checks/cli/cli-demo.sh
        ;;
    php)
        : "${HYPERF_PHP_HOME:?provide the isolated Hyperf runtime}"
        php="$HYPERF_PHP_HOME/bin/php"
        "$php" -r 'printf("PHP %s / Swoole %s\n",PHP_VERSION,SWOOLE_VERSION);'
        "$php" -d display_errors=stderr php/foundation.php | cmp - internal/acceptance/testdata/foundation-php.json
        cat internal/acceptance/testdata/foundation-php.json
        M8_PHP=1 go test -mod=readonly -race -count=1 -v ./validation ./internal/acceptance \
            -run '^Test(HyperfValidationResource|FoundationReference)$'
        ;;
    live)
        M8_LIVE=1 M3_DB_PORT=13306 go test -mod=readonly -timeout=100s -race -count=1 -v \
            ./database ./cache ./session ./modules/products
        ;;
    *) echo "usage: bash .github/checks/application/foundation-check.sh [core|php|live]" >&2; exit 2 ;;
esac
