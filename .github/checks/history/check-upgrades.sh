#!/usr/bin/env bash
# Full-history job only. Use each release's original module path and immutable API digest.
set -euo pipefail
cd "$(dirname "$0")/../../.."
export GOWORK=off GOTOOLCHAIN=local
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
go mod download
go build -mod=readonly -o "$work/api" ./internal/apicheck
count=0
while read -r version commit digest; do
  git merge-base --is-ancestor "$commit" HEAD
  echo "Checking $version ($commit)"
  source="$work/$version"
  mkdir "$source"
  git archive "$commit" go.mod go.sum src | tar -x -C "$source"
  "$work/api" -root "$source" > "$source.api"
  echo "$digest  $source.api" | sha256sum -c -
  case "$version" in
    M16|M17|M18|M19) "$work/api" -historical-renames -base-root "$source" ;;
  esac
  HF_UPGRADE_SOURCE="$source" HF_UPGRADE_FROM="$version" bash .github/checks/cli/check-install.sh </dev/null
  ((count+=1))
done < internal/apicheck/testdata/upgrades.tsv
[[ $count == 14 ]]
