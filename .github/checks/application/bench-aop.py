"""Check allocation budgets on the runtime and two independent HF consumers."""

import argparse
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
from collections import Counter
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
ENV = dict(os.environ, GOWORK="off", GOTOOLCHAIN="local", GOFLAGS="")
FRAME = {"Frame/" + s for s in "Proceed Retry Results Context Annotation InterfaceReceiver PointerReceiver ValueReceiver".split()}
INDEX = {"Index/Fixed", "Index/Default", "Index/Explicit"}
AOP = {"AOP/" + s for s in (
    "Direct SetArg Aspect Func Match Annotation MultiLayer Arg ResultDefault Result0 Result1 "
    "Context ProceedContext ReceiverInterface DynamicAnnotation Variadic Generic GenericHit GenericMiss Retry "
    "GenericAspectFunc GenericAspectStruct SamePackageHelper"
).split()}
# Maximum allowed woven-over-direct allocation delta (B/op, allocs/op) per paired comparison.
PAIRED_MAX_DELTA = {
    "ReceiverBoxing": (0, 0),
    "Business/Reader": (0, 0),
    "Business/Copy": (0, 0),
    "Business/UserCallback": (0, 0),
    "Business/ResliceLiteral": (16, 1),
}
PAIRED = {f"{prefix}/{mode}" for prefix in PAIRED_MAX_DELTA for mode in ("Direct", "Woven")}
RECEIVER_BOXING = {name for name in PAIRED if name.startswith("ReceiverBoxing/")}
BUSINESS = {name for name in PAIRED if name.startswith("Business/")}
METHODS = {"GenericMethod/BatchAndExact", "GenericMethod/BatchOnly", "GenericMethod/Miss"}


def check_samples(output, expected, count, check_allocs):
    seen = Counter()
    paired = {}
    for line in output.splitlines():
        if not line.startswith("Benchmark"):
            continue
        fields = line.split()
        if len(fields) != 8 or fields[3::2] != ["ns/op", "B/op", "allocs/op"]:
            raise SystemExit(f"invalid benchmark output: {line}")
        name = re.sub(r"-[0-9]+$", "", fields[0][len("Benchmark"):])
        if int(fields[1]) <= 0 or float(fields[2]) <= 0:
            raise SystemExit(f"empty benchmark: {line}")
        alloc_b, alloc_n = int(fields[4]), int(fields[6])
        if name in PAIRED:
            paired.setdefault(name, []).append((alloc_b, alloc_n))
        elif check_allocs and (alloc_b or alloc_n):
            raise SystemExit(f"expected zero allocation: {line}")
        seen[name] += 1
    for name in sorted(expected | set(seen)):
        want = count if name in expected else 0
        if seen[name] != want:
            raise SystemExit(f"{name}: expected {want} samples, got {seen[name]}")
    if not check_allocs:
        return
    for prefix, (max_b, max_a) in PAIRED_MAX_DELTA.items():
        direct_name, woven_name = f"{prefix}/Direct", f"{prefix}/Woven"
        if direct_name not in expected and woven_name not in expected:
            continue
        if direct_name not in paired or woven_name not in paired:
            raise SystemExit(f"{prefix}: paired comparison requires both Direct and Woven samples")
        direct, woven = paired[direct_name], paired[woven_name]
        extra_b = max(b for b, _ in woven) - min(b for b, _ in direct)
        extra_a = max(a for _, a in woven) - min(a for _, a in direct)
        if extra_b > max_b or extra_a > max_a:
            raise SystemExit(
                f"{prefix}: woven exceeded direct allocation delta "
                f"({extra_b:+d} B/op, {extra_a:+d} allocs/op; max +{max_b} B/op, +{max_a} allocs/op)"
            )


def consumer(tmp, source):
    app = tmp / source.name
    shutil.copytree(source, app)
    (app / "go.mod").write_text(
        "module sample\ngo 1.26.0\nrequire github.com/hyperf/hf v0.0.0\n"
        f"replace github.com/hyperf/hf => {json.dumps(str(ROOT))}\n"
    )
    return app


def measure_builds(tmp, hf):
    """Compare identical inputs, separate cold caches and verified executables."""
    if sys.platform not in ("linux", "darwin"):
        raise SystemExit("--builds requires Linux or macOS for wait4 RSS accounting")
    app = consumer(tmp, ROOT / "aop/testdata/bench/testdata/build")
    source = app / "main.go"
    original = source.read_text()
    binary = app / "app"
    for label, command, want in [("native", ["go"], 21), ("woven", [str(hf), "go"], 41)]:
        env = dict(ENV, GOCACHE=str(tmp / label))
        source.write_text(original)
        for phase in ("cold", "warm", "incremental"):
            if phase == "incremental":
                source.write_text(original.replace("n + 1", "n + 2"))
                want += 1
            binary.unlink(missing_ok=True)
            args = [*command, "build", "-C", str(app), "-o", str(binary), "."]
            start = time.monotonic()
            pid = os.posix_spawnp(args[0], args, env)
            _, status, usage = os.wait4(pid, 0)
            elapsed = time.monotonic() - start
            if status:
                raise SystemExit(f"{label} {phase} build failed: {os.waitstatus_to_exitcode(status)}")
            got = subprocess.check_output([binary], text=True).strip()
            if got != str(want):
                raise SystemExit(f"{label} {phase}: expected {want}, got {got!r}")
            # wait4 reports a high-water mark, not the sum of concurrent workers.
            rss = usage.ru_maxrss / (1024**2 if sys.platform == "darwin" else 1024)
            print(f"{label} {phase}: {elapsed:.3f}s, max RSS {rss:.1f} MiB", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--check-allocs", action="store_true", help="reject missing or allocating controls")
    mode.add_argument("--builds", action="store_true", help="measure build costs instead of benchmarks")
    parser.add_argument("--count", type=int, default=3)
    parser.add_argument("--benchtime", default="100ms")
    args = parser.parse_args()
    if args.count < 1:
        parser.error("--count must be positive")
    version = subprocess.check_output(["go", "env", "GOVERSION"], cwd=ROOT, env=ENV, text=True).strip()
    print(version, flush=True)
    woven = {"ImportedListener", "VariadicContext"}
    if not version.startswith("go1.26"):
        woven |= METHODS

    with tempfile.TemporaryDirectory(prefix="hf-bench-") as directory:
        tmp = Path(directory)
        hf = tmp / ("hf.exe" if os.name == "nt" else "hf")
        subprocess.run(["go", "build", "-mod=readonly", "-o", hf, "./cmd/hf"], cwd=ROOT, env=ENV, check=True)
        if args.builds:
            measure_builds(tmp, hf)
            return
        for folder, expected in [
            (ROOT / "aop/internal/runtime", FRAME | INDEX | RECEIVER_BOXING),
            (consumer(tmp, ROOT / "aop/testdata/bench"), AOP | BUSINESS),
            (consumer(tmp, ROOT / "internal/aopcompiler/testdata/woven"), woven),
        ]:
            command = ["go"] if folder.name == "runtime" else [hf, "go"]
            output = subprocess.run(
                [*command, "test", "-run=^$", "-bench=.", "-benchmem", f"-count={args.count}",
                 f"-benchtime={args.benchtime}", "."],
                cwd=folder, env=ENV, text=True, stdout=subprocess.PIPE,
            )
            print(output.stdout, end="", flush=True)
            output.check_returncode()
            check_samples(output.stdout, expected, args.count, args.check_allocs)
    if args.check_allocs:
        print(f"Passed {len(FRAME | INDEX | AOP | woven)} zero-allocation controls × {args.count} samples."
              f" Verified {len(PAIRED_MAX_DELTA)} direct/woven allocation pairs.")


if __name__ == "__main__":
    main()
