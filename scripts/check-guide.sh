#!/usr/bin/env bash
# Compile the actual snippets a reader copies, with only the bundled runtime.
set -euo pipefail
cd "$(dirname "$0")/.."
root=$PWD
export GOWORK=off GOTOOLCHAIN=local GORACE=atexit_sleep_ms=0
unset HF_ENV HF_CONFIG_DIR HF_SECRETS_DIR HF_HTTP_ADDR HF_HTTP_MAX_JSON_BYTES HF_SHUTDOWN_GRACE
for name in ${!HF_CFG__@}; do unset "$name"; done
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
go build -mod=readonly -o "$work/hf" ./src/cmd/hf
export GOPROXY=off GONOPROXY=none GOMODCACHE="$work/empty"
cd "$work"
./hf new --preset minimal hello example.org/hello
cd hello
../hf make service greeting
python3 - "$root/docs" <<'PY'
import re
import sys
from pathlib import Path
for page, destination in [
    ("quick-start/overview", "modules/status/entry.go"),
    ("quick-start/testing", "greeting_test.go"),
    ("core/events", "modules/notice/entry.go"),
]:
    article = (Path(sys.argv[1]) / (page + ".md")).read_text()
    snippet, = re.findall(r"^~~~go\n(.*?)^~~~$", article, re.M | re.S)
    path = Path(destination)
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(snippet)
PY
../hf generate .
../hf check .
../hf explain 'GET /status/{name}'
../hf help --app service greeting --dir . | grep -Fx 'Usage: app service greeting TEXT'
(cd modules/service_greeting && ../../../hf help --app service greeting) | grep -Fx 'Usage: app service greeting TEXT'
go test -mod=readonly -race -count=1 ./...
[[ $(go run . service greeting 你好) == command:greeting:你好 ]]
[[ $(HF_CFG__SERVICES__GREETING__PREFIX=welcome go run . service greeting 你好) == command:welcome:你好 ]]
[[ $(go run . notice send) == audit,notify ]]
echo 'Guide: greeting, status route, application test and event listeners passed'
