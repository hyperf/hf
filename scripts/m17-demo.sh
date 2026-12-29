#!/usr/bin/env bash
# Exercise the installed CLI's public workflow in a separate, offline module.
set -euo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off GOTOOLCHAIN=local GORACE=atexit_sleep_ms=0
unset HF_ENV HF_CONFIG_DIR HF_HTTP_ADDR HF_HTTP_MAX_JSON_BYTES HF_SHUTDOWN_GRACE HF_JOB_DIR
for name in ${!HF_CFG__@}; do unset "$name"; done
go version
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
go build -mod=readonly -o "$work/hf" ./src/cmd/hf
cp src/fixtures/m17/entries_test.go.tmpl "$work/entries_test.go"
cd "$work"
export GOPROXY=off GONOPROXY=none GOMODCACHE="$work/empty"
./hf new --preset minimal host example.org/host
cd host
../hf make service greeting
../hf make service billing
../hf make consumer inbox
test -f modules/hfrpc/entry.go
test -f modules/hfjobs/entry.go
../hf check
[[ $(go run -mod=readonly . service greeting world) == command:greeting:world ]]
# Move an existing service out of the host, with no copies of the framework.
mv modules/service_greeting ../greeting
printf 'module example.org/greeting\n\ngo 1.26.0\n\nrequire github.com/hyperf/hf v0.0.0\n' >../greeting/go.mod
../hf generate
go mod edit -require=example.org/greeting@v0.0.0 -replace=example.org/greeting=../greeting
../hf component add example.org/greeting
../hf component list | grep -Fx example.org/greeting
../hf explain 'rpc /greeting/run' | grep -E '^(rpc|scoped|options|shared .* binds )'
../hf explain 'job greeting' | grep -F 'job example.org/greeting.Job'
../hf explain 'command job greeting' | grep -F 'command example.org/greeting.Encode'
../hf explain 'options services.greeting' | grep -F 'config.Repository'
cp ../entries_test.go .
go test -mod=readonly -race -count=1 -v ./...
go vet -mod=readonly ./...
../hf build .
(cd dist && sha256sum -c SHA256SUMS)
export HF_JOB_DIR="$work/jobs"
msg=$(./dist/app job greeting example payload)
[[ $(./dist/app consume inbox "$msg") == handled ]]
[[ $(cat "$HF_JOB_DIR/results/greeting/job-example.txt") == job:greeting:payload ]]
if HF_CFG__SERVICES__GREETING__LIMIT=private-value ./dist/app app info >fail 2>&1;then exit 1;fi
grep -q 'HF_CFG__SERVICES__GREETING__LIMIT' fail
! grep -q 'private-value' fail || exit 1
echo "deployed consumer handled generated message; malformed settings redacted"
rm entries_test.go
../hf component remove example.org/greeting
../hf check .
if go run -mod=readonly . service greeting inactive >fail 2>&1;then exit 1;fi
grep -q 'unknown command' fail
[[ $(go run -mod=readonly . service billing retained) == command:billing:retained ]]
echo "external service removed; other service and shared transports retained"
