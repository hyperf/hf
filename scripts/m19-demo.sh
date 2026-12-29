#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off GOTOOLCHAIN=local GORACE=atexit_sleep_ms=0
unset HF_ENV HF_CONFIG_DIR HF_SECRETS_DIR HF_HTTP_ADDR HF_HTTP_MAX_JSON_BYTES HF_SHUTDOWN_GRACE
for name in ${!HF_CFG__@}; do unset "$name"; done
go version
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
go build -mod=readonly -o "$work/hf" ./src/cmd/hf
cp src/fixtures/m19/parcel.go.tmpl "$work/parcel.go"
cd "$work"
export GOPROXY=off GONOPROXY=none GOMODCACHE="$work/empty"
./hf new --preset minimal demo example.org/demo
cd demo
mkdir modules/parcel
mv ../parcel.go modules/parcel/
../hf generate
../hf check
../hf doctor
go test -mod=readonly -race -count=1 ./...
../hf build .
(cd dist && sha256sum -c SHA256SUMS)
[[ $(./dist/app parcel ship warehouse one two) == shipped:ONE,TWO ]]
if ./dist/app parcel ship >invalid 2>&1; then exit 1; fi
grep -q 'validation failed' invalid
echo 'M19 offline parcel: generated command, advice, collection, node ID and validation passed'
