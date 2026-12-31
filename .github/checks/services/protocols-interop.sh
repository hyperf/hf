#!/usr/bin/env bash
# Only the full shop flow requires the database from .github/checks/core/live.sh.
set -euo pipefail
umask 077
cd "$(dirname "$0")/../../.."
if (( $# > 1 )) || [[ $# == 1 && $1 != multiplex ]]; then
    echo 'usage: bash .github/checks/services/protocols-interop.sh [multiplex]' >&2
    exit 2
fi
export GOWORK=off GOTOOLCHAIN=local GORACE=atexit_sleep_ms=0
unset M5_MULTIPLEX_ADDR M3_INJECT HF_AUDIT_JOBS
home=${HYPERF_PHP_HOME:?provide the isolated runtime from archive/m2/verify/php-runtime/setup.sh}
if [[ $home != /* || ! -x "$home/bin/php" || ! -f "$home/root/vendor/autoload.php" ]]; then
    echo 'expected an absolute HYPERF_PHP_HOME with bin/php and root/vendor/autoload.php' >&2
    exit 1
fi
# Verify the Swoole CLI 6.3.2 executable and the extracted Hyperf 3.2.9 sources.
echo "d4674bd3c4b4d5a298daa55bb7c6670f7ec651f168a1d3887aaf502f492f7acc  $home/bin/php" | sha256sum -c -
python3 -B .github/checks/skills/check-components.py --upstream "$home/hyperf"
"$home/bin/php" -r 'printf("PHP %s / Swoole %s\n", PHP_VERSION, SWOOLE_VERSION);'
go version
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
archive=${M5_MULTIPLEX_ZIP:-"$tmp/mux.zip"}
if [[ -z "${M5_MULTIPLEX_ZIP:-}" ]]; then
    curl -fsSL --proto '=https' --max-time 120 --retry 2 \
      https://codeload.github.com/hyperf/multiplex/legacy.zip/1c6a0fd71f1ee3aa01a89e55c1fcd2312f11993f -o "$archive"
fi
echo "95aee6b47c8710aa1de8937ad9e2e5cbd594948f368d73838d508c1349ac5ea0  $archive" | sha256sum -c --quiet -
unzip -q "$archive" -d "$tmp"
export M5_MULTIPLEX_SRC="$tmp/hyperf-multiplex-1c6a0fd/src"
socket=${M5_MULTIPLEX_SOCKET_ZIP:-"$tmp/socket.zip"}
if [[ -z "${M5_MULTIPLEX_SOCKET_ZIP:-}" ]]; then
    curl -fsSL --proto '=https' --max-time 120 --retry 2 \
      https://codeload.github.com/hyperf/multiplex-socket/legacy.zip/81ff3fba705a991fd88dd60c2a89bcd1c80d2ebf -o "$socket"
fi
echo "648de9cfaa051956a594c2bc79b8779865fd55c3fd7a71fbc08d95c91f1629fb  $socket" | sha256sum -c --quiet -
unzip -q "$socket" -d "$tmp"
export M5_MULTIPLEX_SOCKET_SRC="$tmp/hyperf-multiplex-socket-81ff3fb/src"

# An empty -run selection and a skipped test both have a zero exit status.
check_direction() {
    local package=$1 name=$2 log="$tmp/$2.log"
    go test -mod=readonly -race -count=1 -timeout=30s -v -run "^${name}$" "$package" | tee "$log" || return 1
    if ! grep -q "^--- PASS: $name " "$log" || grep -Eq '^[[:space:]]*--- SKIP:' "$log"; then
        echo "expected $package $name to run and pass without skips" >&2
        return 1
    fi
}
status=0
check_direction ./rpc TestHyperfMultiplexClient || status=1
check_direction ./rpc/wire TestHyperfMultiplexServer || status=1
if (( status != 0 )) || [[ ${1:-} == multiplex ]]; then
    exit "$status"
fi

export M3_DB_PORT=13306
go build -mod=readonly -race -o "$tmp/shop" ./cmd/shop
python3 .github/checks/services/registry-flow.py "$tmp/shop" --php
