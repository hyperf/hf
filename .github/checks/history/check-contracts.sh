#!/usr/bin/env bash
# Compare the pinned workload source with the reviewed runtime and the checkout.
set -euo pipefail
cd -P "$(dirname "$0")/../../.."
export GOWORK=off GOTOOLCHAIN=local GORACE=atexit_sleep_ms=0
candidate=2b3e2cd19e3fcaab91660e4b943ebb491d72ea48
runtime=df357ce818b7b8d5dd9e5b176302b0c1b2c936b8
git merge-base --is-ancestor "$candidate" HEAD
git diff --exit-code "$runtime" "$candidate" -- go.mod go.sum src ':!src/fixtures'
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
git archive "$candidate" | tar -x -C "$work"
go version
go run -mod=readonly ./internal/apicheck -historical-renames -base-root "$work" -check internal/apicheck/testdata/api.txt
tests=(TestM15ScopeCancellation TestM15ScopeHTTP TestBindAuthorizationAndCancellation
       TestCancellationAtEntryAndAfterReceived TestPartitionProgress TestPartitionRelease TestCacheRefusedDialRetention)
pattern=$(IFS='|'; echo "${tests[*]}")
go test -race -mod=readonly -count=1 -v -run "^($pattern)$" ./{di,kernel,web,cache,queue} | tee "$work/cases"
for test in "${tests[@]}"; do
  [[ $(grep -c "^--- PASS: $test (" "$work/cases") == 1 ]]
done
if grep -q -- '--- SKIP:' "$work/cases"; then exit 1; fi
echo "M43 contracts: $candidate compared with checkout, seven race cases passed"
