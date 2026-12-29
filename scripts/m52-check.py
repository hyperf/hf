"""Check scope, CLI inventory and catalog identity without starting the installer."""
import argparse
import csv
from hashlib import sha256
import io
import json
from pathlib import Path
import re

ROOT = Path(__file__).resolve().parents[1]
PLAN = ROOT/"plans/m52"
MATRIX = PLAN/"Hyperf_Go_M52_108组件迁移进度.csv"
PRIOR = PLAN.parent/"m50/Hyperf_Go_M50_108组件迁移进度.csv"
CATALOG = ROOT/"src/internal/skills/catalog"


def check(ok, why):
    if not ok:
        raise ValueError("M52: "+why)


def verify(path, expected, create):
    if create and not path.exists():
        with path.open("xb") as out:
            out.write(expected)
    check(path.read_bytes() == expected, path.name)


def matrix(guide, create):
    check(sha256(PRIOR.read_bytes()).hexdigest() ==
          "d2e15d359cba79d033d695aeed54590d7c9257abdc3b3e351c0b982841720423", "M50 matrix")
    with PRIOR.open(encoding="utf-8-sig", newline="") as stream:
        head, *rows = csv.reader(stream)
    routes = [("hyperf/"+p, name) for name, item in guide.items() for p in item["components"]]
    owners = dict(routes)
    check(len(rows) == len(routes) == len(owners) == 108 and owners.keys() == {r[0] for r in rows}, "scope")
    out = io.StringIO()
    writer = csv.writer(out, lineterminator="\n")
    writer.writerow(head+["M52 判定", "M52 复核范围", "M52 直接证据", "M52 后续动作"])
    for row in rows:
        name = owners[row[0]]
        writer.writerow(row+[row[-4], "仅静态核对技能入口和适用边界，未重测组件等价性",
                             "scripts/m52-catalog.json、src/internal/skills/catalog/"+name+"/SKILL.md",
                             "按应用版本核对 API 和可用组件，保留原行为差异"])
    verify(MATRIX, out.getvalue().encode("utf-8-sig"), create)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--write", action="store_true", help="create missing records only")
    args = parser.parse_args()
    guide = json.loads((ROOT/"scripts/m52-catalog.json").read_bytes())
    listed = re.findall(r'^\s*\{"([^"]+)",', (ROOT/"src/cmd/hf/list.go").read_text(), re.M)
    mapped = {cmd for g in guide.values() for cmd in g["commands"]}
    additions = {"skills", "skills install", "skills update", "skills uninstall"}
    check(len(mapped) == 48 and mapped | additions <= set(listed), "CLI inventory")
    matrix(guide, args.write)
    files = {str(p.relative_to(CATALOG)): sha256(p.read_bytes()).hexdigest()
             for p in CATALOG.rglob("*") if p.is_file()}
    check(len(files) == 96 and {p.split("/")[0] for p in files} == guide.keys(), "skill files")
    version = (CATALOG.parent/"catalog.version").read_text().strip()
    index = dict(version=version, files=files)
    index["digest"] = sha256(json.dumps(dict(version=version, files=dict(sorted(files.items()))),
                                       separators=(",", ":")).encode()).hexdigest()
    # Preserve the original M52 catalog and give each update its own manifest.
    check(re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+", version), "version")
    target = "catalog.json" if version == "1.0.0" else f"catalog-{version}.json"
    verify(PLAN/target, (json.dumps(index, sort_keys=True, indent=2)+"\n").encode(), args.write)
    print("M52", version, index["digest"], "48 skills, 96 files, 108 static component mappings verified")


if __name__ == "__main__":
    main()
