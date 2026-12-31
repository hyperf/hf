#!/usr/bin/env bash
# bash run.sh <fresh evidence directory> [score|rehearse|contract]
set -euo pipefail
umask 077
here=$(cd "$(dirname "$0")"; pwd -P)
profile=${2:-score}
mkdir -m 700 -- "$1"
out=$(cd "$1"; pwd -P)
case "$profile" in contract|rehearse|score) ;; *) exit 2 ;; esac
unset HTTP_PROXY HTTPS_PROXY ALL_PROXY http_proxy https_proxy all_proxy M5_DISCOVERY_CONSUL
export LC_ALL=C PYTHONDONTWRITEBYTECODE=1 GOFLAGS= GOPROXY=off GOWORK=off GOENV=off GOTOOLCHAIN=local GOTELEMETRY=off GOMAXPROCS=1
cd "$here/../../../.."
[[ "$(go version)" == 'go version go1.27.0 linux/amd64' ]]
{
  go version
  if git rev-parse --verify HEAD 2>/dev/null; then
    git diff --quiet HEAD -- . || echo "modified source"
  fi
  uname -smr
  sha256sum go.mod go.sum .github/checks/services/registry-discovery-consul.sh
  find web rpc rpc/wire governance discovery telemetry sentry event queue/redisjob internal/errutil -maxdepth 1 -type f \( -name "*.go" -o -name "*.lua" \) ! -name "*_test.go" -print0 | sort -z | xargs -0 sha256sum
  cat /sys/fs/cgroup/cpu.max /sys/fs/cgroup/memory.max || true
  (cd "$here"; sha256sum *.go *.py *.sh)
} >"$out/build.txt"
# Only public framework APIs are exercised by the load fixture.
trap 'rm -f -- "$out/recovery"' EXIT
if ! go build -mod=readonly -trimpath -buildvcs=false -o "$out/recovery" ./.github/checks/services/recovery >"$out/compile.log" 2>&1; then
    echo 'BUILD FAILED' >&2
    cat "$out/compile.log" >&2
    exit 2
fi
(cd "$out"; sha256sum recovery; go version -m recovery) >>"$out/build.txt"
timeout -k 2s 10s "$out/recovery" contract 2>&1 | tee "$out/contracts.log"
[[ "$profile" != contract ]] || exit 0
: "${M5_CONSUL_ZIP:?provide the repository-pinned Consul 1.20.6 archive}"
: "${REC_REDIS_SERVER:?provide an isolated Redis 8.0.2 binary}"
[[ -r "$M5_CONSUL_ZIP" && -x "$REC_REDIS_SERVER" ]]
"$REC_REDIS_SERVER" --version | tee "$out/redis-version.txt" | grep -F 'v=8.0.2 '
{
  sha256sum <"$M5_CONSUL_ZIP" | sed 's/  -$/  consul.zip/'
  sha256sum <"$REC_REDIS_SERVER" | sed 's/  -$/  redis-server/'
} >>"$out/build.txt"
export REC_PROFILE="$profile" REC_BASE="$out"
# The repository launcher verifies SHA-256 before running its private agent.
home=$(mktemp -d)
watchdog=""
cleanup() {
  if [[ -n "$watchdog" ]]; then
    kill -TERM "$watchdog" 2>/dev/null || true
    wait "$watchdog" || true
  fi
  rm -rf -- "$home"
  rm -f -- "$out/recovery"
}
trap cleanup EXIT
trap 'exit 130' INT TERM
echo "Live progress in $out/runner.log"
timeout -k 8s 420s env -i HOME="$home" TMPDIR="$home" PATH="$PATH" LD_LIBRARY_PATH="${LD_LIBRARY_PATH:-}" GOMAXPROCS=1 \
  M5_CONSUL_ZIP="$M5_CONSUL_ZIP" REC_REDIS_SERVER="$REC_REDIS_SERVER" REC_PROFILE="$profile" REC_BASE="$out" \
  bash .github/checks/services/registry-discovery-consul.sh bash "$here/arms.sh" >"$out/runner.log" 2>&1 &
watchdog=$!
status=0
wait "$watchdog" || status=$?
watchdog=""
cat "$out/runner.log"
if (( status != 0 )); then
  echo "INCOMPLETE setup or process failure ($status), no score" | tee "$out/report.txt" >&2
  exit "$status"
fi
rc=0
python3 -B "$here/verify.py" "$out" "$profile" | tee "$out/report.txt" || rc=$?
if (( rc < 2 )); then
  python3 -B "$here/trace.py" "$out" | tee "$out/timing.txt"
  python3 -B "$here/mutations.py" "$out" "$profile" | tee "$out/controls.txt"
fi
exit "$rc"
