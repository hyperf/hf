#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
root=$PWD
export GOWORK=off GOTOOLCHAIN=local GORACE=atexit_sleep_ms=0
unset HF_ENV HF_CONFIG_DIR HF_SECRETS_DIR HF_HTTP_ADDR HF_HTTP_MAX_JSON_BYTES HF_SHUTDOWN_GRACE HF_TEST_NO_PROVIDER
for name in ${!HF_CFG__@}; do unset "$name"; done
work=$(mktemp -d)
trap 'chmod -R u+w "$work"; rm -rf -- "$work"' EXIT
case "${1:-core}" in
  core)
    python3 scripts/m34-records.py
    tests=(TestComponentOverrides TestComponentMounts TestComponentVersions TestComponentMetadata
           TestComponentPin TestComponentSwap TestComponentPublish TestComponentGraph TestM15Components TestM16ProfileLayers)
    pattern=$(IFS='|'; echo "${tests[*]}")
    go test -mod=readonly -race -count=1 -v -run "^($pattern)$" \
      ./src/cmd/hf ./src/config ./src/internal/compiler | tee "$work/core"
    for test in "${tests[@]}"; do grep -Fq -- "--- PASS: $test (" "$work/core"; done
    make generate
    go run -mod=readonly ./src/cmd/hf check .
    git diff --exit-code -- src
    exit 0
    ;;
  live) ;;
  *) echo 'usage: m34-components.sh core|live' >&2; exit 2 ;;
esac
module=github.com/hyperf/hf
version=v0.1.0-beta.7
go build -mod=readonly -o "$work/hf" ./src/cmd/hf
go build -mod=readonly -o "$work/stage" ./src/internal/modproxy
go list -mod=readonly -deps ./src/components/... ./src/starter/... >/dev/null
"$work/stage" . "$work/proxy" "$version"
cd "$work"
mkdir -p addons/audit addons/future addons/broken
printf 'module example.org/addons\n\ngo 1.26.0\n' > addons/go.mod
cp "$root/src/fixtures/m34/audit.go.tmpl" addons/audit/audit.go
sed -e 's/package audit/package future/' -e 's/v0.1.0-beta.1/v0.1.0/' addons/audit/audit.go > addons/future/future.go
printf 'package broken\nfunc ConfigProvider() map[string]any {return nil}\n//hyperf:provide\nfunc Invalid() int {return 0}\n' > addons/broken/broken.go
"$work/stage" addons "$work/proxy" v1.2.3
cache=$(go env GOMODCACHE)
export GONOPROXY=none GOPROXY="file://$work/proxy,file://$(go env GOMODCACHE)/cache/download"
export GONOSUMDB="$module,example.org" GOMODCACHE="$work/consumer-cache"
./hf new --preset minimal --require "$version" checkout example.org/checkout
cd checkout
snapshot() {
  find go.mod go.sum modules wired -type f -print0 | sort -z | xargs -0 sha256sum
}
snapshot > before
for bad in future broken; do
  if ../hf component install "example.org/addons/$bad@v1.2.3" >failure 2>&1; then exit 1; fi
  cat failure
  if [[ $bad == future ]]; then grep -Fq 'incompatible framework' failure; else grep -Fq 'provide a pointer or named interface' failure; fi
  snapshot | diff -u before -
done
echo "Incompatible and invalid packages left dependency files, registrations and assembly unchanged"
export HF_TEST_NO_PROVIDER=1
../hf component install example.org/addons/audit@v1.2.3
../hf component check | grep -F "example.org/addons/audit@v1.2.3 framework=$version compatible"
../hf component list | grep -Fx 'example.org/addons/audit'
../hf explain 'options components.audit' | grep -F 'config.Repository'
../hf check
go mod verify
[[ $(go list -m -f '{{.Version}}' "$module") == "$version" ]]
[[ $(go list -m -f '{{.Version}}' example.org/addons) == v1.2.3 ]]
HF_TEST_NO_PROVIDER=0 go run -mod=readonly . audit limit | grep -Fx 5
../hf component publish example.org/addons/audit
file=config/components/components.audit.json
grep -Fq '"limit": 10' "$file"
printf '{"limit":27}\n' > "$file"
if ../hf component publish example.org/addons/audit; then exit 1; fi
unset HF_TEST_NO_PROVIDER
go run -mod=readonly . audit limit | grep -Fx 27
HF_CFG__COMPONENTS__AUDIT__LIMIT=31 go run -mod=readonly . audit limit | grep -Fx 31
../hf doctor .
go test -mod=readonly -race -count=1 ./...
../hf component remove example.org/addons/audit
[[ -f "$file" && -z $(../hf component list) ]]
../hf check
echo "Pinned third-party install, static publish, overrides, overwrite refusal and removal passed"
cd "$work"
export GOPROXY=off GOMODCACHE="$cache"
./hf new --with sentry,database,queue,metrics embedded example.org/embedded
cd embedded
../hf component check | grep -F 'checked 4 components'
for pkg in database redis queue sentry; do
  ../hf component publish "$module/src/components/$pkg"
  [[ -f config/components/$pkg.json ]]
done
if grep -E '"(dsn|password|token)"' config/components/*.json; then exit 1; fi
../hf doctor .
go test -mod=readonly -race -count=1 ./...
echo "All four embedded templates loaded, no DSN or password exported"
