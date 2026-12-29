#!/usr/bin/env bash
# Compile a generated consumer offline, then deploy only its executable.
set -euo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off GOTOOLCHAIN=local GORACE=atexit_sleep_ms=0 PYTHONDONTWRITEBYTECODE=1
unset HF_HTTP_ADDR HF_HTTP_MAX_JSON_BYTES HF_SHUTDOWN_GRACE HF_ORDER_DIR HF_JOB_DIR
go version
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
go build -mod=readonly -o "$work/hf" ./src/cmd/hf

cd "$work"
export GOPROXY=off GOMODCACHE="$work/empty"
./hf new app example.org/dispatch
./hf make consumer inbox app
./hf make job welcome app
./hf make job receipt app
./hf make consumer archive app
./hf make command greet app
./hf make command reply app
cp app/wired/manifest.json before
for kind in 'job welcome' 'consumer inbox' 'command greet' 'command notify'; do
    read -r type name <<< "$kind"
    if ./hf make "$type" "$name" app >failure.log 2>&1; then
        echo "unexpected overwrite: $kind" >&2
        exit 1
    fi
    cmp before app/wired/manifest.json
done
grep -q 'duplicate command' failure.log
[[ ! -e app/modules/command_notify ]]
./hf check app
echo 'shared registry and duplicate rollback verified'

mv app moved
mkdir deploy
(cd moved && go vet -mod=readonly ./... && go test -race -count=1 -mod=readonly ./... && go build -race -trimpath -mod=readonly -o ../deploy/shop .)
cd deploy
export HF_ORDER_DIR="$PWD/orders" HF_JOB_DIR="$PWD/jobs"
[[ $(./shop greet 深圳) == 'greet: 深圳' && $(./shop reply 42) == 'reply: 42' ]]
[[ $(./shop notify 42) == 'handled notify:42' ]]
m=$(./shop job welcome user7 '深圳 go')
[[ $(./shop consume inbox "$m") == handled ]]
[[ $(./shop consume archive "$m") == handled ]]
[[ $(cat jobs/results/welcome/job-user7.txt) == '深圳 GO' ]]
[[ $(./shop consume inbox "$(./shop job receipt order9 '9 paid')") == handled ]]
[[ $(cat jobs/results/receipt/job-order9.txt) == '9 PAID' ]]
if ./shop job welcome ../bad text >rejected 2>&1; then exit 1; fi
if ./shop consume inbox '{"id":"bad"}' >rejected 2>&1; then exit 1; fi
[[ ! -e jobs/dead ]]
echo 'offline binary: job, consumer and command passed'

unknown='{"id":"x","name":"unregistered","payload":{}}'
invalid='{"id":"x","name":"welcome","payload":{"text":""}}'
[[ $(./shop consume inbox "$unknown") == "dead dead/inbox/"* ]]
[[ $(./shop consume inbox "$invalid") == "dead dead/inbox/"* ]]
# Block the result path while keeping the private dead-letter directory writable.
mv jobs/results jobs/saved
touch jobs/results
[[ $(./shop consume inbox "$m") == "dead dead/inbox/"* ]]
python3 - <<'PY'
import json
from pathlib import Path
records = [json.loads(p.read_text()) for p in Path("jobs/dead/inbox").glob("*.json")]
observed = sorted((r["message"]["name"], r["message"]["id"], r["attempts"]) for r in records)
if observed != [("unregistered", "x", 0), ("welcome", "user7", 3), ("welcome", "x", 1)]:
    raise SystemExit(f"unexpected dead letters: {observed}")
PY
echo 'dead letters: unknown=0 permanent=1 exhausted=3'
if HF_JOB_DIR="$PWD/jobs/results" ./shop consume inbox "$invalid" >rejected 2>&1; then exit 1; fi
grep -q 'dead letter:' rejected
echo 'failed parking returned error'
