#!/usr/bin/env bash
# Install one fixed CLI, then swap skill versions through an isolated Go proxy.
set -euo pipefail
cd -P "$(dirname "$0")/.."
export GOTOOLCHAIN=local GOWORK=off PYTHONDONTWRITEBYTECODE=1
unset HF_SKILLS_INDEX HF_SKILLS_PUBLIC_KEY HF_SKILLS_TOKEN
unset HF_ENV HF_CONFIG_DIR HF_HTTP_ADDR HF_HTTP_MAX_JSON_BYTES HF_SHUTDOWN_GRACE HF_API_READER HF_API_WRITER
for name in ${!HF_CFG__@}; do unset "$name"; done
work=$(mktemp -d)
cleanup() {
  chmod -R u+w "$work"
  rm -rf -- "$work"
}
trap cleanup EXIT
v1=v0.1.0-m52.0
v2=v0.1.0-m52.1
module=github.com/hyperf/hf
python3 scripts/m52-catalog.py
go mod download
go build -o "$work/proxy-tool" ./src/internal/modproxy
"$work/proxy-tool" . "$work/proxy" "$v1"
proxy="$work/proxy/$module/@v"
# Simulate a second HF revision by modifying only a private copy of the skill catalog.
python3 - "$proxy/$v1.zip" "$work/next" <<'PY'
from pathlib import Path
import sys, zipfile
with zipfile.ZipFile(sys.argv[1]) as z:
    z.extractall(sys.argv[2])
root = next(Path(sys.argv[2]).glob("github.com/hyperf/hf@*/src/internal/skills"))
assert (root/"catalog.version").read_text().strip() == "1.0.1"
(root/"catalog.version").write_text("1.1.0\n")
with (root/"catalog/hf-http/SKILL.md").open("a") as f:
    f.write("\nSecond test catalog.\n")
PY
"$work/proxy-tool" "$work/next/$module@$v1" "$work/proxy" "$v2"
cp "$proxy/$v2.info" "$proxy/main.info"
export GOPROXY="file://$work/proxy,file://$(go env GOMODCACHE)/cache/download"
export GONOPROXY=none GONOSUMDB="$module" GOMODCACHE="$work/modules" GOBIN="$work/bin"
export GOCACHE="$(go env GOCACHE)"
mkdir -p "$work/home" "$GOBIN"
export HOME="$work/home" XDG_CACHE_HOME="$work/cache"
cd "$work"
go install -trimpath "$module/src/cmd/hf@$v1"
hf="$GOBIN/hf"
"$hf" version
sha256sum "$hf" > cli.sha256
"$hf" skills install -g --offline
"$hf" skills install --global --agent claude --offline
for adapter in .agents .claude; do
  test "$(find "$HOME/$adapter/skills" -name SKILL.md | wc -l)" -eq 48
done
"$hf" new --preset minimal local example.org/local
"$hf" new --require "$v1" --preset minimal pinned example.org/pinned
for app in local pinned; do
  (
    cd "$app"
    snapshot() {
      sha256sum go.mod
      if [[ -e go.sum ]]; then sha256sum go.sum; fi
    }
    snapshot >"$work/$app.sha256"
    "$hf" skills install --agent claude
    cmp .claude/skills/hf-http/SKILL.md "$HOME/.claude/skills/hf-http/SKILL.md"
    "$hf" skills uninstall --agent claude
    test -e "$HOME/.claude/skills/hf-http/SKILL.md"
    "$hf" skills install --dry-run --json >"$work/preview"
    test ! -e .agents
    (cd modules && "$hf" skills install)
    "$hf" skills update --check --json >"$work/check"
    "$hf" skills update --json >"$work/update"
    python3 - "$work" <<'PY'
from pathlib import Path
import json, sys
preview, check, update = [json.loads((Path(sys.argv[1])/name).read_text()) for name in ("preview","check","update")]
assert len(preview["changes"]) == 96 and preview["status"] == "preview"
assert check["update_available"] and check["installed_version"] == "1.0.1" and check["target_version"] == "1.1.0"
assert update["installed_version"] == "1.1.0" and len(update["changes"]) == 1
assert update["changes"][0] == {"path":"hf-http/SKILL.md", "action":"modify"}
PY
    grep -Fxq 'Second test catalog.' .agents/skills/hf-http/SKILL.md
    GOPROXY=off "$hf" skills update --rollback
    cmp .agents/skills/hf-http/SKILL.md "$HOME/.agents/skills/hf-http/SKILL.md"
    "$hf" skills uninstall
    test ! -e .agents/skills/hf-http/SKILL.md
    snapshot | cmp - "$work/$app.sha256"
    "$hf" make command ping
    "$hf" make module notes
    "$hf" check .
    "$hf" describe routes --json >"$work/routes"
    grep -q notes "$work/routes"
    "$hf" run ping hello | grep -Fx 'ping: hello'
    "$hf" build .
    ./dist/app --help | grep -q ping
    test ! -e framework/src/internal/skills
    test ! -e dist/.agents
  )
done
sha256sum -c cli.sha256
"$hf" skills uninstall -g
"$hf" skills uninstall -g --agent claude
echo "M52: fixed CLI, two catalogs, both scopes, two clients' directories, two independent applications and rollback verified"
