#!/usr/bin/env bash
# Run in a clean checkout. Keep output and metadata outside the source tree.
set -euo pipefail
umask 077
cd "$(dirname "$0")"
[[ $# == 1 && $1 == /* ]] || { echo 'supply absolute output path' >&2; exit 2; }
out=$1
mkdir "$out"
export GOTOOLCHAIN=local GOWORK=off
go version > "$out/build.txt"
go env GOOS GOARCH CGO_ENABLED GOWORK GOTOOLCHAIN >> "$out/build.txt"
git rev-parse HEAD >> "$out/build.txt"
git status --short >> "$out/build.txt"
echo 1 > "$out/exclusive"
go list -m all > "$out/modules.txt"
for name in rpc order tasks; do
    go build -trimpath -buildvcs=false -mod=readonly -o "$out/$name" "./$name"
    go version -m "$out/$name" >> "$out/build.txt"
done
(cd "$out"; sha256sum rpc order tasks > SHA256SUMS)
