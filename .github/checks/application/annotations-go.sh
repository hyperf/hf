#!/usr/bin/env bash
# Start with a warm module cache. The optional redis suite requires
# a dedicated disposable Redis on 127.0.0.1:16379. No PHP process is started.
set -euo pipefail
cd -P "$(dirname "$0")/../../.."
export GOWORK=off GOTOOLCHAIN=local GOFLAGS= GOPROXY=off GONOPROXY=none GOVCS='*:off' GORACE=atexit_sleep_ms=0
unset M19_PHP M20_PHP M21_PHP
for name in ${!HF_@}; do unset "$name"; done
suite=${1:-core}
case "$suite" in
    core) ;;
    redis) export M8_LIVE=1 M12_REDIS=1 HF_M12_REDIS_ADDR=127.0.0.1:16379 ;;
    *) echo "usage: bash $0 [core|redis]" >&2; exit 2 ;;
esac

# A green 'go test' can include skipped tests or an empty selection.
go version
python3 -B - "$suite" <<'PY'
import json, subprocess, sys
from collections import Counter

core = {
    "di": ["TestM19DIAspectParity"],
    "internal/compiler": ["TestM20Injection", "TestAOPDirectiveCoexistence"],
    "web": ["TestGroupedRoutes", "TestRateLimitRefillCapacityAndSharing", "TestM21HTTPValidation"],
    "event": ["TestNamedStopAndReentrantRegistration"],
    "kernel": ["TestM15ScopeCommand"],
    "schedule": ["TestLoopSkipsOverlapAndDuplicateInstants"],
    "cache/lru": ["TestLocalLRUFixedTTL"],
    "queue/redisjob": ["TestReliableAttempt"],
    "governance": ["TestBreaker", "TestDeadlineOpensCircuit", "TestRetrySchedule"],
    "validation": ["TestM19DependentRules"],
    "rpc": ["TestTypedContract", "TestTypedInvoke"],
    "weaving": ["TestM20RuleCalls", "TestM20RuleValidation"],
    "aspect": ["TestShortCircuit", "TestM15InvokeOnce", "TestM15ConcurrentNext"],
    "aop": ["TestRequireWithoutWeaving", "TestFuncProcess", "TestPointAccessors"],
    "aop/internal/runtime": ["TestFrameLifetime", "TestContextRetry", "TestNestedAttempts", "TestUnhandledError", "TestLazyAnnotation"],
    "internal/aopcompiler": ["TestAnnotationRules"],
}
redis = {
    "cache": ["TestLiveCacheLeaseAndFill"],
    "queue/redisjob": ["TestLiveReliableRace"],
    "schedule": ["TestLiveSlotCompetition"],
}
tests = core if sys.argv[1] == "core" else redis
want = Counter(("github.com/hyperf/hf/" + pkg, t) for pkg in tests for t in tests[pkg])
pattern = "^(" + "|".join(t for _, t in want) + ")$"
cmd = ["go", "test", "-mod=readonly", "-count=1", "-race", "-json", "-run", pattern]
result = subprocess.run(cmd + ["./" + pkg for pkg in tests], stdout=subprocess.PIPE)
seen = Counter()
for line in result.stdout.splitlines():
    row = json.loads(line)
    name = row.get("Test", "")
    if row["Action"] == "output" and (name or result.returncode):
        print(row["Output"], end="")
    if row["Action"] == "skip":
        raise SystemExit(f"unexpected skip in {row['Package']} {name}")
    if row["Action"] == "pass" and name and "/" not in name:
        seen[row["Package"], name] += 1
result.check_returncode()
if seen != want:
    raise SystemExit(f"missing {want-seen}, unexpected {seen-want}")
print(f"HF {sys.argv[1]}: {len(want)} named tests passed")
PY
if [[ $suite == redis ]]; then exit 0; fi

guide=$PWD/internal/acceptance/testdata/guide
src=$PWD/internal/acceptance/testdata/annotations/go
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
hf=$work/hf
go build -mod=readonly -o "$hf" ./cmd/hf
cd "$work"
"$hf" new --preset minimal demo example.org/demo
cd demo
mkdir modules/catalog modules/demo
cp "$src"/entry.go modules/demo/
cp "$src"/entry_test.go .
cp "$guide"/reader{,_test}.go modules/catalog/
wrapper=modules/catalog/zz_hyperf_weave.gen.go

# Each negative control must fail for its own reason.
reject() {
    local reason=$1
    shift
    if "$@" >"$work/error" 2>&1 || ! grep -Fq "$reason" "$work/error"; then
        cat "$work/error" >&2
        echo "expected failure containing $reason" >&2
        exit 1
    fi
    echo "Detected: $reason"
}

run_reader() {
    if ! "$@" test -mod=readonly -race -count=1 -v . ./modules/catalog >"$work/tests" 2>&1; then
        cat "$work/tests" >&2
        exit 1
    fi
    if grep -q -- '--- SKIP:' "$work/tests"; then exit 1; fi
    for test in TestRegistration TestReadThrough TestApp; do
        [[ $(grep -c "^--- PASS: $test " "$work/tests") == 1 ]]
    done
    python3 -B - "$work/tests" <<'PY'
import re, sys
text = open(sys.argv[1], encoding="utf-8").read().split("=== RUN   TestReadThrough\n", 1)[1]
audit = re.findall(r"(begin|end) method=(ReadOne|ReadThrough)\b", text.split("--- PASS: TestReadThrough ")[0])
one = [("begin", "ReadThrough"), ("begin", "ReadOne"), ("end", "ReadOne"), ("end", "ReadThrough")]
if audit != one * 2:
    raise SystemExit(f"unexpected self-call traces: {audit}")
PY
}

"$hf" generate .
sha256sum "$wrapper" wired/manifest.json wired/zz_hyperf.gen.go >"$work/generated"
"$hf" generate .
sha256sum -c "$work/generated"
"$hf" check .
"$hf" describe aspects --json | python3 -c '
import json,sys
items = [row["declaration"] for row in json.load(sys.stdin)]
if sorted(items) != sorted(["rule 100 Read* ReadOne","rule 10 ReadOne","ReadOne rules","ReadThrough rules"]):
    raise SystemExit(f"unexpected weave declarations: {items}")
print("weave declarations:", items)'
run_reader go
echo "weave: GET /demo/42 -> demo:42, inner/outer, demo ping -> 1, 42 -> item:42, private -> denied"

sed -i '/^\/\/hyperf:listen$/d' modules/demo/entry.go
"$hf" generate .
reject 'listener calls="0", err=<nil>' go test -mod=readonly -count=1 -run '^TestRegistration$' .
cp "$src"/entry.go modules/demo/
"$hf" generate .
sha256sum -c "$work/generated"

# Replacing the last weave declaration does not remove its wrapper.
cp "$guide"/after.go modules/catalog/reader.go
reject 'wrapper_orphan' "$hf" aop check --json ./modules/catalog
reject 'no //hyperf:weave targets' "$hf" check .
reject 'no //hyperf:weave targets' "$hf" generate .
sha256sum -c "$work/generated"
mv "$wrapper" "$work/"
cp "$src"/policy{,_test}.go modules/catalog/
"$hf" generate .
"$hf" check .
[[ $("$hf" describe aspects --json) == '[]' ]]
"$hf" aop check --json ./modules/catalog | python3 -c '
import json,sys
r = json.load(sys.stdin)
hooks = [(b["priority"],b["source"],b["required"]) for b in r["compile"] if b["target"] == "Reader.ReadOne"]
if not r["ok"] or r["weave"] or hooks != [(100,"weave",False),(50,"annotation",False),(10,"weave",True)]:
    raise SystemExit(f"unexpected binding provenance: {r}")
print("compile: Reader.ReadOne", hooks)'
reject 'optional_binding' "$hf" aop check --strict --json ./modules/catalog
"$hf" aop usages ./modules/catalog Label | grep -F 'example.org/demo/modules/catalog.Reader.ReadOne'
"$hf" aop explain ./modules/catalog Reader.ReadOne | tee "$work/explain"
[[ $(awk '$1 ~ /^[0-9]+$/ {print $1,$2,$3}' "$work/explain") == $'100 with-priority audit\n50 with-priority normalize\n10 with-priority guard' ]]
"$hf" aop preview ./modules/catalog Reader.ReadOne >"$work/preview"
for marker in 'Start(' 'normalize(' 'guard(' 'audit('; do grep -Fq "$marker" "$work/preview"; done
# Require is a runtime guard. Compilation alone cannot prove the binding was woven.
go build -mod=readonly -o "$work/plain" .
reject 'required weaving was not applied' "$work/plain" catalog read private
reject 'required weaving was not applied' go test -mod=readonly -count=1 ./modules/catalog
python3 -c '
from pathlib import Path
p = Path("modules/catalog/reader.go")
s = p.read_text(encoding="utf-8")
s = s.replace("var _ = aop.Require(aop.Weave(", "var _ = aop.Weave(", 1).replace("\t),\n)\n\nfunc (r *Reader) ReadOne", "\t)\n)\n\nfunc (r *Reader) ReadOne", 1)
s = s.replace("aop.WithRequireError(),\n))", "aop.WithRequireError(),\n)")
p.write_text(s, encoding="utf-8")
'
reject 'guard: "item:private", <nil>' go test -mod=readonly -count=1 -run '^TestReadThrough$' ./modules/catalog
cp "$guide"/after.go modules/catalog/reader.go
mv modules/catalog/policy.go "$work/"
reject 'guard missed padded key: "item: private " <nil>' "$hf" go test -mod=readonly -count=1 -run '^TestTypedRead$' ./modules/catalog
mv "$work/policy.go" modules/catalog/
run_reader "$hf" go
[[ $(grep -c '^--- PASS: TestTypedRead ' "$work/tests") == 1 ]]
"$hf" build .
[[ $(./dist/app catalog read ' 42 ') == 'checked:item:42' ]]
echo "aop: typed label, input/result changes, denied padded key, cancellation, 16 concurrent calls, built command -> checked:item:42"
