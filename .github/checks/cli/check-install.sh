#!/usr/bin/env bash
# Rehearse installation from a local module proxy. Nothing is published.
set -euo pipefail
cd "$(dirname "$0")/../../.."
guide="$PWD/internal/acceptance/testdata/guide"
work=$(mktemp -d)
cleanup() {
    chmod -R u+w "$work"
    rm -rf -- "$work"
}
trap cleanup EXIT
export GOWORK=off GOTOOLCHAIN=local GORACE=atexit_sleep_ms=0
unset HF_HTTP_ADDR HF_HTTP_MAX_JSON_BYTES HF_SHUTDOWN_GRACE HF_ORDER_DIR
module=github.com/hyperf/hf
version=$(cat VERSION)
go version
# Seed the file proxy with the CLI and optional consumer dependencies,
# including the transitive Redis client dependencies of counter.
go list -mod=readonly -deps ./cmd/hf ./graphql ./counter >/dev/null
go run ./internal/modproxy . "$work/proxy" "$version"
echo "module zip passed x/mod validation"
python3 -B .github/checks/cli/check-module.py --zip "$work/proxy/$module/@v/$version.zip"
# Only the local, synthetic version is exempt from public checksum lookup.
# The second file URL contains dependencies already verified by the Go tool.
export GOPROXY="file://$work/proxy,file://$(go env GOMODCACHE)/cache/download"
export GONOPROXY=none GONOSUMDB="$module" GOMODCACHE="$work/cache" GOBIN="$work/bin"
cd "$work"
go install -trimpath "$module/cmd/hf@$version"
hf=$GOBIN/hf
"$hf" version | grep -F "hf $version "
"$hf" new --require "$version" pinned example.org/pinned
cd pinned
[[ ! -e framework && -s go.sum ]]
! grep -q '^replace' go.mod || exit 1
"$hf" doctor . | grep -Fx "framework $module $version"
"$hf" make module catalog
"$hf" make command "report daily"
"$hf" make command --pkg dailyreport report_daily
"$hf" check .
"$hf" build .
HF_HTTP_ADDR=invalid ./dist/app catalog --help | grep -Fx 'Usage: app catalog'
HF_HTTP_ADDR=invalid ./dist/app serve -h | grep -Fx 'Usage: app serve [address]'
[[ "$(go run -mod=readonly . catalog)" == catalog ]]
[[ "$(./dist/app report daily check)" == "report daily: check" ]]
[[ "$(./dist/app report_daily check)" == "report_daily: check" ]]
cp wired/manifest.json "$work/original"
if "$hf" make module notify >"$work/collision.log" 2>&1; then
    echo "duplicate command accepted" >&2
    exit 1
fi
grep -q "duplicate command" "$work/collision.log"
cmp "$work/original" wired/manifest.json
[[ ! -e modules/notify ]]
echo "module catalog dispatched; duplicate command rolled back"
cat > extension_test.go <<'GO'
package main

import (
    "context"
    "encoding/json"
    "net/http/httptest"
    "strconv"
    "strings"
    "testing"
    "example.org/pinned/wired"
    "github.com/hyperf/hf/application"
    hfjson "github.com/hyperf/hf/codec/json"
    "github.com/hyperf/hf/counter"
    "github.com/hyperf/hf/graphql"
    "github.com/hyperf/hf/httpserver"
    "github.com/hyperf/hf/macro"
    "github.com/hyperf/hf/macroable"
    "github.com/hyperf/hf/queue/redisjob"
    "github.com/hyperf/hf/queue/reliable"
    "github.com/hyperf/hf/memory"
    "github.com/hyperf/hf/openapi"
    "github.com/hyperf/hf/poolguard/mysqlsession"
    "github.com/hyperf/hf/protocol"
    "github.com/hyperf/hf/rpc/wire"
    "github.com/hyperf/hf/view/blade"
    "github.com/hyperf/hf/viewengine"
    "github.com/hyperf/hf/serializer"
    "github.com/hyperf/hf/swagger"
    "github.com/hyperf/hf/hftest"
    "github.com/hyperf/hf/hftest/factory"
    "github.com/hyperf/hf/hftest/fake"
    "github.com/hyperf/hf/queue"
    "github.com/hyperf/hf/validation"
    "github.com/hyperf/hf/web"
)

// The published module must let existing consumers adopt one package at a time.
var (
    _ *application.HTTPTimeouts = (*httpserver.HTTPTimeouts)(nil)
    _ *memory.Local = (*counter.Local)(nil)
    _ *swagger.Operation = (*openapi.Operation)(nil)
    _ = mysqlsession.WithTenant
    _ *macroable.Registry[int, int, int] = (*macro.Registry[int, int, int])(nil)
    _ *reliable.Queue = (*redisjob.Queue)(nil)
    _ *protocol.Mux = (*wire.Mux)(nil)
    _ = blade.New
    _ = viewengine.Blade
)

func TestJSONImports(t *testing.T) {
    raw, err := serializer.Encode(json.Number("9007199254740993"))
    if err != nil { t.Fatal(err) }
    n, err := hfjson.Decode[any](raw)
    if err != nil || n != json.Number("9007199254740993") { t.Fatal(n, err) }
}

func TestPinnedApp(t *testing.T) {
    t.Setenv("HF_ORDER_DIR", t.TempDir())
    c := hftest.New(t, wired.Build)
    ids, err := factory.New(func(id uint64) string { return strconv.FormatUint(id, 10) }).MakeMany(42, 2)
    if err != nil || len(ids) != 2 || ids[0] != "42" || ids[1] != "43" { t.Fatal("order sequence", err) }
    for _, id := range ids {
        r := c.Do(httptest.NewRequestWithContext(t.Context(), "GET", "/orders/"+id, nil))
        hftest.AssertStatus(t, r, 200)
        got, err := c.Call(t.Context(), "order", id)
        if err != nil || got != r.Body.String() { t.Fatal("order result mismatch", err) }
    }
}

func TestPinnedPublisher(t *testing.T) {
    jobs := fake.NewPublisher(nil)
    msg, err := queue.NewMessage("42", "notify", "paid")
    if err != nil { t.Fatal(err) }
    if err := jobs.Publish(t.Context(), msg); err != nil { t.Fatal(err) }
    if got := jobs.Published(); len(got) != 1 || got[0].ID != "42" { t.Fatal("missing notification") }
}

func TestPinnedPatch(t *testing.T) {
    type patch struct {
        Enabled web.Optional[bool] `bind:"json,enabled,optional"`
    }
    req := httptest.NewRequestWithContext(t.Context(), "PATCH", "/", strings.NewReader(`{"enabled":false}`))
    req.Header.Set("Content-Type", "application/json")
    input, err := web.Bind(req, 128, validation.FormRequest[patch]{Authorize: validation.Allow})
    if v, ok := input.Enabled.Get(); err != nil || !ok || v { t.Fatal("lost explicit false", err) }
}

func TestOptionalExtension(t *testing.T) {
    l := graphql.NewLoader(t.Context(), 1, func(_ context.Context, ids []int) (map[int]string, error) {
        return map[int]string{ids[0]: "loaded"}, nil
    })
    if v, err := l.Load(1)(); err != nil || v != "loaded" { t.Fatal(v, err) }
}
GO
go list -mod=mod -deps -test ./... >/dev/null
go list -mod=readonly -deps . > "$work/production-deps"
if grep -Fq "$module/hftest" "$work/production-deps"; then
    echo "production entry point depends on hftest" >&2
    exit 1
fi
go mod verify
go test -mod=readonly -race -count=1 ./...
go build -mod=readonly -trimpath -o "$work/consumer" .
[[ "$("$work/consumer" notify 42)" == "handled notify:42" ]]
echo "installed from local proxy; version pin, hftest, factory, fake, PATCH, optional GraphQL and clean consumer passed"
# Resolve the pinned consumer's own dependency, with no bundled framework.
mkdir policy
cp "$guide/after.go" policy/reader.go
cp "$guide/reader_test.go" policy/
"$hf" aop check --json ./policy > "$work/optional.json"
if "$hf" aop check --strict --json ./policy > "$work/strict.json"; then
    echo "optional binding accepted by strict mode" >&2
    exit 1
fi
python3 - "$work" <<'PY'
import json, sys
from pathlib import Path
for mode, ok in (("optional", True), ("strict", False)):
    r = json.loads((Path(sys.argv[1]) / (mode + ".json")).read_bytes())
    hooks = [(b["target"], b["advice"], b["required"]) for b in r["compile"]]
    if r["ok"] != ok or hooks != [("Reader.ReadOne", "audit", False), ("Reader.ReadOne", "guard", True),
                                  ("Reader.ReadThrough", "audit", False)]:
        raise SystemExit(f"unexpected pinned bindings: {r}")
    if [d["code"] for d in r["diagnostics"]] != ["optional_binding"]:
        raise SystemExit(f"unexpected pinned diagnostics: {r}")
PY
sed -i 's/^var _ = aop.Bind(\(.*\))$/var _ = aop.Require(aop.Bind(\1))/' policy/reader.go
"$hf" aop check --strict ./policy
"$hf" go test -mod=readonly -count=1 -v ./policy | grep -F -- '--- PASS: TestReadThrough '
echo "pinned AOP check rejected optional advice and accepted required bindings"
previous=${HF_UPGRADE_SOURCE:-${HF_M6_SOURCE:-}}
if [[ -n $previous ]]; then
    # The archived releases still have their CLI and templates under src/.
    [[ "$previous" = /* && -f "$previous/src/templates/go.mod.tmpl" ]]
    (cd "$previous"; go build -mod=readonly -o "$work/old-hf" ./src/cmd/hf)
    cd "$work"
    "$work/old-hf" new old example.org/old
    cd old
    # Keep runtime ledger files outside the source snapshot being compared.
    export HF_ORDER_DIR="$work/old-order-data"
    "$work/old-hf" check .
    cp -R . "$work/original-app"
    legacy=$(cd framework && go list -m -f '{{.Path}}')
    # Migrate the generated application's imports and embedded runtime together.
    # A checkout using the current module name may still have the old layout.
    python3 - "$legacy" "$module" <<'PYTHON'
from pathlib import Path
import sys
old, new = (value.encode() for value in sys.argv[1:])
runtime = Path("framework/src")
for package in runtime.iterdir():
    package.rename(runtime.parent / package.name)
runtime.rmdir()
for path in [*Path(".").rglob("*.go"), *Path(".").rglob("go.mod")]:
    path.write_bytes(path.read_bytes().replace(old + b"/src/", new + b"/").replace(old, new))
PYTHON
    "$hf" generate .
    "$hf" check .
    go mod edit -dropreplace="$module" -require="$module@$version"
    go mod download "$module"
    "$hf" generate .
    go test -mod=readonly -race -count=1 ./...
    if [[ ${HF_UPGRADE_FROM:-} == M23 || ${HF_UPGRADE_FROM:-} == M24 ]]; then
        [[ "$(go list -mod=readonly -m -f '{{.Version}}' "$module")" == "$version" ]]
        [[ -z "$(go list -mod=readonly -m -f '{{if .Replace}}replaced{{end}}' "$module")" ]]
        [[ "$(go run -mod=readonly . notify 42)" == "handled notify:42" ]]
        "$hf" check .
        echo "$HF_UPGRADE_FROM pinned application passed"
    fi
    cp "$work/original-app/go.mod" .
    cp -R "$work/original-app/modules/." modules/
    mv framework "$work/migrated-framework"
    cp -R "$work/original-app/framework" .
    cp "$work/original-app/"*.go .
    if [[ -f "$work/original-app/go.sum" ]]; then
        cp "$work/original-app/go.sum" .
    else
        rm -f go.sum
    fi
    "$work/old-hf" generate .
    cmp wired/manifest.json "$work/original-app/wired/manifest.json"
    go test -mod=readonly -race -count=1 ./...
    if [[ ${HF_UPGRADE_FROM:-} == M23 || ${HF_UPGRADE_FROM:-} == M24 ]]; then
        "$work/old-hf" check .
        [[ "$(go run -mod=readonly . notify 42)" == "handled notify:42" ]]
        diff -qr "$work/original-app" .
    fi
    echo "${HF_UPGRADE_FROM:-M6} offline -> current module -> ${HF_UPGRADE_FROM:-M6} offline: original manifest and tests restored"
fi
