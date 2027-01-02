#!/usr/bin/env bash
# Both SQLite and the race detector require cgo.
set -euo pipefail
root=$(cd -- "$(dirname -- "$0")/../../.." && pwd -P)
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
export GOWORK=off GOTOOLCHAIN=local

go build -C "$root" -mod=readonly -o "$tmp/hf" ./cmd/hf
cp -R "$root/aop/testdata/clients" "$tmp/clients"
cd "$tmp/clients"
mv clients.mod go.mod
mv clients.sum go.sum
go mod edit -replace="github.com/hyperf/hf=$root"

run_clients() {
  local mode=$1 tool=$2 test
  "$tool" test -mod=readonly -race -count=1 -v . -args "-mode=$mode" | tee "$tmp/$mode.log"
  for test in TestRedis TestGORM TestGRPC TestFranzGo TestNATS TestAMQP TestWebSocket TestCron TestZap TestZerolog TestGin TestEcho TestResty TestSQLX TestGORMGen; do
    grep -q "^--- PASS: $test (" "$tmp/$mode.log" || {
      echo "$mode: missing or skipped $test" >&2
      exit 1
    }
  done
}

expect_failure() {
  local diagnostic=$1
  shift
  if "$@" >"$tmp/rejected.log" 2>&1 || ! grep -Fq -- "$diagnostic" "$tmp/rejected.log"; then
    cat "$tmp/rejected.log" >&2
    echo "expected failure containing $diagnostic" >&2
    exit 1
  fi
  echo "Rejected as expected: $diagnostic"
}

go mod download
go mod verify
run_clients native go
run_clients woven "$tmp/hf"

expect_failure 'panic: aop: required weaving was not applied' go test -mod=readonly -race -count=1 ./guard
"$tmp/hf" test -mod=readonly -race -count=1 -v ./guard | tee "$tmp/guard.log"
grep -q '^--- PASS: TestRequire (' "$tmp/guard.log"
"$tmp/hf" aop explain -from ./guard github.com/nats-io/nats.go Header.Get | tee "$tmp/explain.log"
grep -Fq 'probe.ReadHeader' "$tmp/explain.log"
grep -Fq 'guard/bind.go:' "$tmp/explain.log"
expect_failure 'promoted method Get: select its declaring receiver via aop.Match("cmdable.Get").In("github.com/redis/go-redis/v9")' "$tmp/hf" test -mod=readonly -race -tags=promoted -run '^$' .
expect_failure 'promoted method GET: select its declaring receiver (*gin.RouterGroup).GET' "$tmp/hf" test -mod=readonly -race -tags=promoted_gin -run '^$' .
expect_failure 'promoted method Apply: select its declaring receiver (*gorm.Config).Apply' "$tmp/hf" test -mod=readonly -race -tags=promoted_gorm -run '^$' .
expect_failure 'promoted method ExecContext: (*sql.DB).ExecContext belongs to the Go standard library and cannot be woven' "$tmp/hf" test -mod=readonly -race -tags=promoted_sqlx -run '^$' .
expect_failure 'promoted method WithContext: select its declaring receiver (*genquery.Query).WithContext' "$tmp/hf" test -mod=readonly -race -tags=promoted_gormgen -run '^$' .
go mod verify
