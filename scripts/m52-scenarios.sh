#!/usr/bin/env bash
# Eight deterministic task paths, independent of assistant selection. Start with a warm
# module cache. No remote modules, LLM, live database, broker or PHP process. Only
# the Socket.IO protocol tests open a temporary loopback listener.
set -euo pipefail
cd -P "$(dirname "$0")/.."
root=$PWD
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
export GOTOOLCHAIN=local GOWORK=off GOPROXY=off GONOPROXY=none GOVCS='*:off'
export GOFLAGS= PYTHONDONTWRITEBYTECODE=1
unset HF_ENV HF_CONFIG_DIR HF_SECRETS_DIR HF_HTTP_ADDR HF_HTTP_MAX_JSON_BYTES HF_SHUTDOWN_GRACE
for name in ${!HF_CFG__@}; do unset "$name"; done
hf="$work/hf"
go build -mod=readonly -o "$hf" ./src/cmd/hf

# Require an uncached run and pass for each named test. An empty selection, skipped
# child or changed audit order must fail even if go test itself returns success.
run_case() {
  local target=$1 name=$2
  shift 2
  if ! "$@" test -count=1 -timeout=45s -json -run "^$name$" "$target" >"$work/events"; then
    cat "$work/events" >&2
    return 1
  fi
  python3 -B - "$work/events" "$name" <<'PY'
import json, re, sys
path, name = sys.argv[1:]
rows = [json.loads(line) for line in open(path, encoding="utf-8")]
actions = [r["Action"] for r in rows if r.get("Test") == name]
if actions.count("run") != 1 or actions.count("pass") != 1 or any(r["Action"] == "skip" for r in rows):
    raise SystemExit(f"{name}: missing or skipped test: {actions}")
if name == "TestM37CommitOutcomes":
    passed = {r.get("Test") for r in rows if r["Action"] == "pass"}
    for case in ("commit_lost", "rejected", "rollback_lost", "observer_failed"):
        if name+"/"+case not in passed:
            raise SystemExit("missing transaction outcome "+case)
if name == "TestReadThrough":
    log = "".join(r.get("Output","") for r in rows if r.get("Test") == name)
    audit = re.findall(r"\b(begin|end) method=(ReadThrough|ReadOne)\b", log)
    one = [("begin","ReadThrough"), ("begin","ReadOne"), ("end","ReadOne"), ("end","ReadThrough")]
    if audit != one * 2:
        raise SystemExit("unexpected public / denied audit sequence: "+log)
print("PASS", name)
PY
}

scenario() {
  echo "M52 $*"
  for skill in "$@"; do
    for file in SKILL.md references/checks.md; do
      cmp "$work/shop/.agents/skills/hf-$skill/$file" "$root/src/internal/skills/catalog/hf-$skill/$file"
    done
  done
}

# Reuse the manual's runnable examples. Change only the example service and input.
"$hf" new --preset minimal "$work/shop" example.org/hello
(
  cd "$work/shop"
  "$hf" skills install --offline
  scenario project modules http testing
  "$hf" make service order
  python3 -B - "$root/docs" "$work" <<'PY'
from pathlib import Path
import re, sys
docs, work = map(Path,sys.argv[1:])
def blocks(page):
    return re.findall(r"^~~~go\n(.*?)^~~~$", (docs/page).read_text(), re.M | re.S)
test = blocks("quick-start/testing.md")[0]
test = test.replace("Greeting","Order").replace("GREETING","ORDER").replace("greeting","order")
Path("order_test.go").write_text(test.replace("Lin","42"))
before = blocks("core/aop.md")[0]
check, after = blocks("core/aop-migration.md")
for name, content in [("reader.go",before), ("reader_test.go",check), ("after.go",after)]:
    (work/name).write_text(content)
PY
  "$hf" check .
  run_case . TestOrder go

  scenario debug cli deployment
  # Simulate an old entry point with a native build of the current template.
  "$hf" doctor --system --json >"$work/system"
  "$hf" list --app --json >"$work/commands"
  go build -o "$work/native" .
  if "$work/native" --help >"$work/native.log" 2>&1; then exit 1; fi
  grep -F 'unknown command "--help"' "$work/native.log"
  "$hf" build .
  ./dist/app --help --json >"$work/help"
  ./dist/app list --json >"$work/list"
  ./dist/app help service order >"$work/detail"
  ./dist/app service order --help | cmp "$work/detail" -
  python3 -B - "$work" <<'PY'
import json, pathlib, sys
root = pathlib.Path(sys.argv[1])
src, built, listed = (json.loads((root/file).read_bytes())["commands"] for file in ("commands","help","list"))
if src != built or built != listed or "service order" not in {c["name"] for c in src}:
    raise SystemExit("source and packaged commands differ or service missing")
PY

  scenario aop weaving testing
  mkdir modules/catalog
  cp "$work/reader.go" "$work/reader_test.go" modules/catalog/
  "$hf" generate .
  run_case ./modules/catalog TestReadThrough go
  mv modules/catalog/zz_hyperf_weave.gen.go "$work/"
  cp "$work/after.go" modules/catalog/reader.go
  "$hf" generate .
  "$hf" aop explain ./modules/catalog Reader.ReadOne
  run_case ./modules/catalog TestReadThrough "$hf" go
)

# In-memory Redis replies simulate invalidation during refresh. The worker really
# retries a lost response. The receiving ledger is local, not a broker guarantee.
cat >"$work/recovery_test.go" <<'GO'
package recovery

import (
    "context"
    "errors"
    "testing"
    "time"

    "github.com/hyperf/hf/src/cache"
    "github.com/hyperf/hf/src/queue"
    "github.com/redis/go-redis/v9"
)

type replies struct {
    redis.Cmdable
    token string
    current string
}
func (r *replies) Eval(_ context.Context, _ string, keys []string, args ...any) *redis.Cmd {
    switch {
    case len(keys) == 1: // release after lost lease
        return redis.NewCmdResult(int64(0), nil)
    case len(args) == 2: // reserve
        r.token = args[1].(string)
        return redis.NewCmdResult([]any{"refresh"}, nil)
    case args[2] == "" || args[2] == r.token: // unconditional write or valid token
        r.current, r.token = string(args[0].([]byte)), ""
        return redis.NewCmdResult(int64(1), nil)
    }
    return redis.NewCmdResult(int64(0), nil)
}

func TestLateFill(t *testing.T) {
    backend := &replies{current:"old"}
    store, err := cache.New(backend, "shop")
    if err != nil { t.Fatal(err) }
    got, err := store.RememberAhead(t.Context(), "order", time.Minute, time.Second,
        func(ctx context.Context) ([]byte,error) {
            return []byte("stale"), store.Set(ctx, "order", []byte("new"), time.Minute)
        })
    if !errors.Is(err, cache.ErrLost) || got != nil || backend.current != "new" {
        t.Fatal(got, err, backend.current)
    }
}

func TestCouponRetry(t *testing.T) {
    var jobs queue.Registry
    ledger := map[string]int{}
    calls, effects := 0, 0
    err := queue.Register(&jobs, "coupon", func(_ context.Context, id string, amount int) error {
        calls++
        if prior, ok := ledger[id]; ok {
            if prior != amount { return queue.Permanent(errors.New("amount mismatch")) }
            return nil
        }
        ledger[id] = amount
        effects++
        return errors.New("reply lost after issue")
    })
    if err != nil { t.Fatal(err) }
    worker, err := queue.NewWorker(&jobs, queue.Policy{Attempts:2})
    if err != nil { t.Fatal(err) }
    deliver := func(amount int) error {
        m, err := queue.NewMessage("order-42", "coupon", amount)
        if err != nil { return err }
        return worker.Handle(t.Context(), m)
    }
    if err := deliver(7); err != nil || calls != 2 { t.Fatal(err, calls) }
    if err := deliver(7); err != nil || calls != 3 { t.Fatal(err, calls) }
    if err := deliver(8); !errors.Is(err, queue.ErrPermanent) || calls != 4 || effects != 1 || ledger["order-42"] != 7 {
        t.Fatal(err, calls, effects, ledger)
    }
}
GO
scenario data-recovery database queue-recovery
run_case ./src/data TestM37CommitOutcomes go
scenario cache redis observability
run_case ./src/modelcache TestM37InvalidationGuards go
run_case "$work/recovery_test.go" TestLateFill go
scenario queue queue-recovery brokers
run_case "$work/recovery_test.go" TestCouponRetry go
run_case ./src/queue/kafka TestDeliveryFence go

scenario performance observability redis
# Synthetic windows in ms, no live timings or causal claims.
PYTHONPATH="$root/scripts" python3 -B - <<'PY'
from m50_study import quantiles
for label, samples, expected in (("steady",[1]*99+[900],1), ("recovery",[900,80]+[1]*98,80)):
    observed = quantiles(samples)["p99"]
    if observed != expected:
        raise SystemExit("wrong p99 in "+label)
    print("synthetic", label, "n", len(samples), "p99_ms", observed)
PY
scenario php-migration realtime lifecycle
run_case ./src/socketio TestNamespaceRoomAndACK go
run_case ./src/socketio TestRejectProtocolMismatch go
echo 'M52: eight offline task paths checked. Model routing, live failover and PHP interoperability untested.'
