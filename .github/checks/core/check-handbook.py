"""Compare runnable fixtures and support contracts with an exported hf-docs revision."""
import re
import sys
from pathlib import Path

root = Path(__file__).resolve().parents[3]
fixtures = root / "internal/acceptance/testdata"
manual = Path(sys.argv[1])
snippets = {
    "quick-start/generators#生成 PATCH 请求": ("product_patch_test.go",),
    "quick-start/overview": ("status.go",),
    "quick-start/testing": ("greeting_test.go", "notify_test.go", "patch_test.go"),
    "services/queue#用事务 Outbox 补发通知": ("outbox.go",),
    "services/discovery#Nacos 轮询与自动恢复": ("nacos_test.go",),
    "services/discovery#限制旧地址的使用时间": ("snapshot_test.go",),
    "web/request#用 PATCH 区分省略和零值": ("patch.go",),
    "data/database#按主键分批处理": ("chunk.go",),
    "data/orm#按分类统计商品": ("category_stats.go",),
    "data/database#带条件的局部更新": ("guarded_patch.go",),
    "core/events": ("notice.go",),
    "core/aspect": ("reader.go",),
    "core/aop-migration": ("reader_test.go", "after.go"),
}

for source, names in snippets.items():
    page, _, section = source.partition("#")
    article = (manual / (page + ".md")).read_text(encoding="utf-8")
    if section:
        article = article.partition(f"## {section}\n")[2].partition("\n## ")[0]
    blocks = re.findall(r"^~~~go\n(.*?)^~~~$", article, re.M | re.S)
    if len(blocks) != len(names):
        raise SystemExit(f"{source}: expected {len(names)} Go examples, got {len(blocks)}")
    for name, code in zip(names, blocks):
        if (fixtures / "guide" / name).read_bytes() != code.encode():
            raise SystemExit(f"{source}: review changed example and update guide/{name}")

# The core matrix runs this consumer natively and woven. Keep the
# handbook's standalone probe and binding identical to those tested files.
clients = root / "aop/testdata/clients"
redis_examples = ("probe/probe.go", "redis.go")
aop = (manual / "core/aop.md").read_text(encoding="utf-8")
for name in redis_examples:
    code = (clients / name).read_text(encoding="utf-8")
    if aop.count(f"~~~go\n{code}~~~\n") != 1:
        raise SystemExit(f"core/aop.md: expected one exact copy of {name}")

# The release checks run this example in a separate application with the bundled runtime.
mapping = (root / "configcenter/etcd_mapping_test.go").read_text(encoding="utf-8")
shop = re.search(r"^type shopField struct .*?^func shopSource\(.*?^}\n", mapping, re.M | re.S)
guide = (manual / "core/config.md").read_text(encoding="utf-8")
if not shop or guide.count(f"~~~go\n{shop[0]}~~~\n") != 1:
    raise SystemExit("core/config.md: keep the etcd mapping identical to the tested source")

support = (manual / "core/support.md").read_text(encoding="utf-8")
rows = [[cell.strip() for cell in line.split("|")[1:-1]]
        for line in support.splitlines() if line.startswith("| `")]
components = [line.split("|")[0] for line in (fixtures / "support.psv").read_text().splitlines()]
if (len(rows) != 15 or any(len(row) != 4 or not all(row) for row in rows)
        or [row[0] for row in rows] != [f"`{name}`" for name in components]):
    raise SystemExit("core/support.md: incomplete or reordered support table")
if (root / "VERSION").read_text().strip() not in (manual / "quick-start/install.md").read_text():
    raise SystemExit("quick-start/install.md: missing candidate version")
print(f"Handbook matches {sum(map(len, snippets.values())) + len(redis_examples) + 1} executable examples, 15 support rows and the candidate version")
