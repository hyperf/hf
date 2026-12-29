#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
root=$PWD
export GOWORK=off GOTOOLCHAIN=local GORACE=atexit_sleep_ms=0
unset HF_ENV HF_CONFIG_DIR HF_SECRETS_DIR HF_HTTP_ADDR HF_HTTP_MAX_JSON_BYTES HF_SHUTDOWN_GRACE M20_FAIL M20_GATE
for name in ${!HF_CFG__@}; do unset "$name"; done
go version
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
go build -mod=readonly -o "$work/hf" ./src/cmd/hf
cd "$work"
export GOPROXY=off GONOPROXY=none GOMODCACHE="$work/empty"
./hf new --preset minimal demo example.org/demo
cd demo
mkdir modules/orders
cp "$root/src/fixtures/m20/orders.go.tmpl" modules/orders/orders.go
cp "$root/src/fixtures/m20/orders_test.go.tmpl" orders_test.go
../hf generate
../hf check
../hf doctor
../hf explain 'orders read'
cp wired/zz_hyperf.gen.go ../original.go
for bad in 'path=m20..orders' 'path=dependencies.store' 'path=m20 path=orders'; do
  sed "s/path=m20.orders 50/$bad 50/" "$root/src/fixtures/m20/orders.go.tmpl" > modules/orders/orders.go
  if ../hf generate >invalid 2>&1; then exit 1; fi
  grep -q 'invalid or duplicate config path' invalid
  cmp wired/zz_hyperf.gen.go ../original.go
done
cp "$root/src/fixtures/m20/orders.go.tmpl" modules/orders/orders.go
../hf check
go test -mod=readonly -race -count=1 -v ./...
../hf build .
(cd dist && sha256sum -c SHA256SUMS)
./dist/app orders read > "$work/go.json"
if [[ ${M20_PHP:-0} == 1 ]]; then
  home=${HYPERF_PHP_HOME:?}
  mkdir "$work/php"
  cp -R "$root/src/fixtures/m20/reference/." "$work/php/"
  cp "$home/root/composer.json" "$home/root/composer.lock" "$work/php/"
  ln -s "$home/root/vendor" "$work/php/vendor"
  (cd "$work/php" && "$home/bin/php" -d swoole.use_shortname=Off probe.php) > "$work/php.json"
  cmp "$home/root/composer.lock" "$work/php/composer.lock"
fi
python3 "$root/scripts/m20-flow.py" "$work"
