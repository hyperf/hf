"""Validate a clean candidate checkout and save evidence outside the source tree."""
import argparse
import csv
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[3]
BASE = "69ce35bc3a96dcc13091e70d55a6eb10bc637702"
M24 = "e2ba5cc30caf9436ee5c855b5087d266edef239b"
MODULE = "github.com/hyperf/hf"
ENV = {k: v for k, v in os.environ.items() if not re.match(r"^(M\d+[A-Z]?_|HF_|HYPERF_|OTEL_)", k)}
ENV.update(GOWORK="off", GOTOOLCHAIN="local", GORACE="atexit_sleep_ms=0", PYTHONDONTWRITEBYTECODE="1")


def require(ok, message):
    if not ok:
        raise SystemExit(message)


def check():
    selected = {}
    with (ROOT / "internal/acceptance/testdata/support.psv").open() as stream:
        for name, source, test, *_ in csv.reader(stream, delimiter="|"):
            file = Path(source)
            require(re.fullmatch(r"Test\w+", test), name)
            require(re.search(r"^func " + test + r"\(", (ROOT / file).read_text(), re.M), test)
            selected["hyperf/" + name] = (str(file.parent), test)
    require(len(selected) == len(set(selected.values())) == 15, "need 15 distinct P0 witnesses")
    print("Candidate: 15 P0 test mappings checked", flush=True)
    return selected


def command(*args, **extra):
    return subprocess.check_output(args, cwd=ROOT, text=True, env=dict(ENV, **extra)).strip()


def run(log, args, **extra):
    print("+", *args, flush=True)
    with log.open("w") as output:
        proc = subprocess.run(args, cwd=ROOT, env=dict(ENV, **extra), stdout=output, stderr=subprocess.STDOUT)
    text = log.read_text()
    if proc.returncode or log.suffix != ".jsonl":
        print(text, end="", flush=True)
    proc.check_returncode()
    return text


def witnesses(out, selected):
    targets = dict(selected)
    require(targets.pop("hyperf/db-connection") == ("database", "TestLiveReplica"), "unexpected replica test")
    tests = {f"{MODULE}/{p}": set() for p, _ in targets.values()}
    for path, test in targets.values():
        tests[f"{MODULE}/{path}"].add(test)
    expr = "^(" + "|".join(sorted(t for _, t in targets.values())) + ")$"
    packages = sorted({"./" + p for p, _ in targets.values()})
    raw = run(out / "p0.jsonl", ["go", "test", "-mod=readonly", "-race", "-count=1", "-json",
                                  "-p", "2", "-run", expr, *packages],
              M8_LIVE="1", M4B_LIVE="1", M12_REDIS="1")
    passed = []
    for line in raw.splitlines():
        item = json.loads(line)
        package, name, action = item.get("Package"), item.get("Test"), item["Action"]
        require(action not in ("fail", "skip"), f"{action} {package} {name}")
        if action == "pass" and name in tests.get(package, ()):
            passed.append((package.removeprefix(MODULE + "/"), name))
    require(sorted(passed) == sorted(targets.values()), "missing or repeated P0 test")
    log = run(out / "replica.log", ["bash", ".github/checks/data/migrations-check.sh", "replica"])
    require("--- PASS: TestLiveReplica " in log and "--- SKIP:" not in log, "missing replica evidence")
    for package, (_, test) in selected.items():
        print("M24 PASS", package, test, flush=True)
    return {package: test for package, (_, test) in selected.items()}


def summary(log):
    def values(kind):
        return [json.loads(s.split("M18_" + kind + " ", 1)[1]) for s in log.splitlines() if "M18_" + kind + " " in s]

    require(log.count("--- PASS: TestM18Soak ") == 1 and "--- SKIP:" not in log, "missing soak test")
    before, = values("BEFORE")
    after, = values("AFTER")
    waves = values("WAVE")
    require(len(waves) == 30, "missing load phases")
    cycles = 0
    for i, wave in enumerate(waves):
        require((wave["round"], wave["workers"]) == (1 + i // 3, [1, 16, 64][i % 3]), "unexpected load pattern")
        require(wave["seconds"] >= 10 and wave["cycles"] > 0, "short or empty phase")
        cycles += wave["cycles"]
        require(wave["scopes_opened_total"] == wave["scopes_closed_total"] == 4 + 4 * cycles + i + 1,
                "scope imbalance")
    ok, = [s for s in log.splitlines() if "M18_OK " in s]
    fields = {k: int(v) for k, v in re.findall(r"(\w+)=(\d+)", ok)}
    expected = dict(waves=30, cycles=cycles, measured_calls=4 * cycles, rejected_422=30, injected_500=30,
                    unexpected_errors=0, scopes_opened=4 * cycles + 34, scopes_closed=4 * cycles + 34,
                    workers_joined=1, closed_pipe_fds=2)
    require(fields == expected, "inconsistent workload or release totals")
    require(before["fd"] >= 0 and 0 <= after["fd"] <= before["fd"] and
            after["goroutines"] <= before["goroutines"], "process resources did not return to baseline")
    return dict(fields, seconds=sum(w["seconds"] for w in waves), before=before, after=after)


def soak(out):
    text = run(out / "soak.log", ["bash", ".github/checks/core/soak.sh"], M18_SECONDS="10", M18_WORKERS="1,16,64",
               M18_ROUNDS="10", M18_RACE="0", GOMAXPROCS="4")
    result = summary(text)
    print("M24 load", json.dumps(result), flush=True)
    return result


def upgrade(out, base, stage):
    run(out / "api.log", ["go", "run", "./internal/apicheck", "-historical-renames", "-base-root", str(base),
                          "-check", "internal/apicheck/testdata/api.txt"])
    log = run(out / "install.log", ["bash", ".github/checks/cli/check-install.sh"],
              HF_UPGRADE_SOURCE=str(base), HF_UPGRADE_FROM=stage)
    for proof in ("installed from local proxy", f"{stage} pinned application passed",
                  f"{stage} offline -> current module -> {stage} offline: original manifest and tests restored"):
        require(proof in log, "missing " + proof)


def preview(out, sha):
    folder = out / "cli"
    log = run(out / "preview.log", ["bash", ".github/checks/cli/cli-dist.sh", str(folder)], GITHUB_SHA=sha)
    require(log.count("hf build info matches the CLI dependency list") == 4, "missing dependency check")
    version = (ROOT / "VERSION").read_text().strip()
    names = {f"./hf-{version}-preview-{system}-{arch}.tar.gz"
             for system in ("linux", "darwin") for arch in ("amd64", "arm64")}
    entries = [s.split() for s in (folder / "SHA256SUMS").read_text().splitlines()]
    require(len(entries) == 4 and {n for _, n in entries} == names, "incomplete archive list")
    hashes = {}
    for digest, name in entries:
        path = folder / name
        metadata = command("tar", "-xOzf", str(path), "BUILD.txt")
        require(f"Commit: {sha}" in metadata and f"hf {version} preview" in metadata, "wrong provenance")
        hashes[name] = digest
    print("M24 CLI", json.dumps(hashes), flush=True)
    return hashes


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("mode", choices=["check", "all", "p0", "soak", "upgrade", "preview"])
    parser.add_argument("--out", type=Path)
    parser.add_argument("--from-alpha", action="store_true", help="use the last Alpha candidate for upgrade checks")
    args = parser.parse_args()
    stage, revision = ("M24", M24) if args.from_alpha else ("M23", BASE)
    selected = check()
    if args.mode == "check":
        return
    with tempfile.TemporaryDirectory() as tmp:
        work = Path(tmp)
        out = args.out.resolve() if args.out else work / "report"
        require(not out.is_relative_to(ROOT), "write evidence outside the source tree")
        out.mkdir(parents=True, exist_ok=False)
        sha = command("git", "rev-parse", "HEAD")
        require(os.getenv("GITHUB_SHA", sha) == sha, "candidate SHA mismatch")
        require(not command("git", "status", "--porcelain", "--untracked-files=no"), "tracked changes in checkout")
        go = command("go", "env", "GOVERSION")
        require(go in ("go1.26.12", "go1.27.0") and command("go", "env", "GOHOSTOS", "GOHOSTARCH") == "linux\namd64",
                "expected supported Go on linux/amd64")
        result = dict(commit=sha, baseline=revision, toolchain=go, platform="linux/amd64", mode=args.mode)
        print("M24 candidate", json.dumps(result), flush=True)
        if args.mode in ("all", "upgrade"):
            command("git", "merge-base", "--is-ancestor", revision, sha)
            index = str(work / "index")
            command("git", "read-tree", sha, GIT_INDEX_FILE=index)
            command("git", "diff", "--cached", "--check", revision, GIT_INDEX_FILE=index)
            base = work / stage.lower()
            base.mkdir()
            archive = work / (stage.lower() + ".tar")
            command("git", "archive", "-o", str(archive), revision)
            command("tar", "-xf", str(archive), "-C", str(base))
            command("go", "mod", "download")
            upgrade(out, base, stage)
            result["rollback"] = stage
        if args.mode in ("all", "p0"):
            result["p0"] = witnesses(out, selected)
            log = run(out / "stream.log", ["go", "test", "-race", "-mod=readonly", "-count=10", "-v",
                                            "-run", "^TestM13StreamControls$", "./grpc"])
            require(log.count("--- PASS: TestM13StreamControls ") == 10 and "--- SKIP:" not in log,
                    "stream timeout regression incomplete")
            result["stream_checks"] = 10
        if args.mode in ("all", "soak"):
            result["load"] = soak(out)
        if args.mode in ("all", "preview"):
            result["archives"] = preview(out, sha)
        require(command("git", "rev-parse", "HEAD") == sha, "HEAD moved")
        require(not command("git", "status", "--porcelain", "--untracked-files=no"), "unexpected tracked changes")
        (out / "result.json").write_text(json.dumps(result, indent=2, sort_keys=True) + "\n")
        print("M24 PASS", go, sha, args.mode, flush=True)


if __name__ == "__main__":
    main()
