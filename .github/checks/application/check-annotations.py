"""Join the reviewed 108-package decisions to the source inventories and executable cases."""
import argparse
from collections import Counter
import csv
from hashlib import sha256
import io
import json
from pathlib import Path
import re

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
DATA = ROOT / 'internal/acceptance/testdata/annotations'
PHP = '111f4122bbd2551726df980a01c040e88bdb4d09'
HF = 'c5bbb39df92036a5c3fb6483b1e4efb7fca9e947'
DECISIONS = ['package', 'classification', 'hf_mode', 'assessment', 'hf_path']
CATEGORIES = ['完整迁移', '部分迁移', 'Go 原生替代', '无需迁移', '尚未实现']
REQUIRED = set('di http-server event command crontab cache async-queue rate-limit circuit-breaker retry validation rpc-server'.split())


def check(condition, reason):
    if not condition:
        raise ValueError(reason)


def read(name, key):
    with (DATA / name).open(newline='', encoding='utf-8') as f:
        rows = list(csv.DictReader(f))
    seen = set()
    for row in rows:
        identity = tuple(row[col] for col in key.split())
        check(None not in row and None not in row.values() and all(identity), f'{name}: malformed {identity}')
        check(identity not in seen, f'{name}: duplicate {identity}')
        seen.add(identity)
    return rows


def csv_data(rows):
    out = io.StringIO()
    writer = csv.DictWriter(out, list(rows[0]), lineterminator='\n')
    writer.writeheader()
    writer.writerows(rows)
    return out.getvalue().encode()


def match(name, data, write):
    path = DATA / name
    if write:
        path.write_bytes(data)
    check(path.read_bytes() == data, f'{name}: review differences and regenerate')


def hf_sites():
    # Textual occurrences in first-party wiring, including templates before expansion.
    # Not a count of the registrations selected by a particular build.
    rows = []
    for directory in ['components', 'modules', 'starter', 'scaffold', 'templates']:
        for path in sorted((ROOT / directory).rglob('*')):
            if not path.name.endswith(('.go', '.go.tmpl')) or path.name.startswith('zz_'):
                continue
            if path.name.endswith(('_test.go', '_test.go.tmpl')) or 'testdata' in path.parts:
                continue
            for line, code in enumerate(path.read_text().splitlines(), 1):
                for item in re.finditer(r'^\s*//(?:hyperf|hf):(\w+)|\baop\.(BindWithContext|Bind|Require|Match|Annotate|Tag)\b|\b(hf|bind):"', code):
                    rows.append(dict(area=directory, site=item.group(0).strip(),
                                     source=f'{path.relative_to(ROOT)}#L{line}'))
    return rows


def join(names):
    return ' | '.join(sorted(set(names))) or '—'


def check_location(source, marker):
    path, number = source.rsplit('#L', 1)
    file = ROOT / path
    check(file.resolve().is_relative_to(ROOT) and file.is_file(), f'invalid location: {source}')
    lines = file.read_text().splitlines()
    check(1 <= int(number) <= len(lines) and marker in lines[int(number) - 1], f'review {marker} at {source}')


def build(write, current=False):
    source = DATA.parent / 'components/inventory.csv'
    check(sha256(source.read_bytes()).hexdigest() == 'd46077deabfdddd24dd06a241215a0d7daf476742b03135067deeb7a04a57ee0',
          'review the parent package inventory first')
    inventory = read('../components/inventory.csv', 'name')
    matrix = read('matrix.csv', 'package')
    names = [row['package'] for row in matrix]
    check(names == [r['name'] for r in inventory] and len(names) == 108, 'order or coverage drift')
    attr = read('declarations.csv', 'name')
    aspects = read('aspects.csv', 'name')
    refs = read('references.csv', 'package kind symbol source')
    swagger = read('swagger-defaults.csv', 'version name')
    cases = read('cases.csv', 'scenario')
    actions = read('actions.csv', 'priority package')
    owners = {a['name']: a['package'] for a in attr}
    for row in attr + aspects + refs:
        check(row['package'] in names and row['source'].startswith(f"src/{row['package']}/src/")
              and re.search(r'\.php#L[1-9]\d*$', row['source']), f"invalid source {row['source']}")
        if 'version' in row:
            check(row['version'] == 'both' and row['change'] == 'same', 'revisit the two-revision join')
    for row in refs:
        check(row['kind'] in {'reference', 'attribute', 'provider', 'collector'}, 'unknown site kind')
        check(row['owner'] == owners.get(row['symbol'], '-')
              and (row['owner'] == '-') == (row['kind'] in ('provider', 'collector')), 'unresolved site')
    external = {r['name']: r['parent'] for r in attr if r['parameters'] == 'unknown'}
    check({(r['version'], r['name'], r['parent']) for r in swagger}
          == {(v, n, parent) for v in ('4.11.1', '6.20.5') for n, parent in external.items()}, 'external defaults')
    for r in attr:
        check(r['targets'] and r['repeatable'] in ('yes', 'no') and r['collector'] in ('other', 'AnnotationInterface'),
              f"attribute metadata {r['name']}")
    for r in aspects:
        check(bool(r['classes']) != bool(r['annotations']) and r['registration'] and r['priority'] == '0',
              f"review matching or priority for {r['name']}")
    check(REQUIRED == {r['package'] for r in cases}, 'missing behavior checks')
    check(len(cases) == 20 and len(actions) == 7, 'revisit scenario or action coverage')
    php = json.loads((DATA / 'php/expected.json').read_text())
    go = (HERE / 'annotations-go.sh').read_text()
    for row in cases:
        key = row['php_key']
        live = row['go_test'].startswith('TestLive')
        check(row['replay'] == ('make annotations && make annotations-redis' if live else 'make annotations'),
              'incorrect replay command')
        check(key in php['enabled'] and key in php['removed'] and php['enabled'][key] != php['removed'][key],
              f"missing PHP control: {key}")
        check(re.search(r'\b' + re.escape(row['go_test']) + r'\b', go), f"missing Go test: {row['go_test']}")
        if current:
            check_location(row['go_source'], f"func {row['go_test']}(")
            check_location(row['php_probe'], f"$result['{key}']")
    check({a['priority'] for a in actions} == {'P0', 'P1', 'P2'}, 'review action priorities')
    for row in actions + cases:
        check(row['package'] in names and all(v.strip() for v in row.values()), f'incomplete {row}')
    joined = []
    for review, src in zip(matrix, inventory, strict=True):
        row = {k: review[k] for k in DECISIONS}
        pkg = row['package']
        check(row['classification'] in CATEGORIES and row['assessment'] and row['hf_mode'], f'unreviewed {pkg}')
        path = row['hf_path']
        check(path == '—' and src['implementation'] == '-' or
              not Path(path).is_absolute() and path.endswith('.go') and (ROOT / path).resolve() == ROOT / path and (ROOT / path).is_file(), f'Go path {path}')
        own = [r for r in attr if r['package'] == pkg]
        hooks = [r for r in aspects if r['package'] == pkg]
        sites = [r for r in refs if r['package'] == pkg]
        evidence = [r['scenario'] for r in cases if r['package'] == pkg]
        first = next((r['source'] for r in own + hooks + sites), src['entry'])
        row.update(hf_build={'装配': 'hf generate / hf check', '装配+显式': 'hf generate / hf check 加显式注册',
                             '装配+织入': 'hf generate / hf check 或 hf go test / hf build，视绑定方式而定',
                             '标签+显式': 'go test，显式调用绑定器', '显式': 'Go API 或配置，无自动织入',
                             '标签': 'Go 编译，使用结构体标签', '无': '无'}[row['hf_mode']],
                   evidence='双端用例，范围见 cases.csv' if evidence else '静态核对',
                   cases=join(evidence), attributes=len(own),
                   external_attributes=join(r['symbol'] for r in sites if r['owner'] not in ('-', pkg)),
                   provider_keys=join(r['symbol'] for r in sites if r['kind'] == 'provider'),
                   collector_sites=sum(r['kind'] == 'collector' for r in sites),
                   aspects=len(hooks), registered=sum(r['registration'] != 'unregistered' for r in hooks),
                   php_source=f'https://github.com/hyperf/hyperf/blob/{PHP}/{first}',
                   hf_source=f'https://github.com/hyperf/hf/blob/{HF}/{path}' if path != '—' else '—')
        joined.append(row)
    usages = read('hf-sites.csv', 'area site source') if not write else hf_sites()
    match('hf-sites.csv', csv_data(usages), write)
    match('matrix.csv', csv_data(joined), write)
    active = [r for r in aspects if r['registration'] != 'unregistered']
    totals = Counter(r['classification'] for r in joined)
    report = dict(packages=len(matrix), annotation_scope={k: totals[k] for k in CATEGORIES},
                  attribute_packages=sum(bool(r['attributes']) for r in joined), attributes=len(attr),
                  repeatable=sum(r['repeatable'] == 'yes' for r in attr),
                  collector_interface=sum(r['collector'] == 'AnnotationInterface' for r in attr),
                  swagger_inherited=len(external), swagger_signature_deltas=len({r['name'] for r in swagger if r['change'] == 'changed'}),
                  sites=Counter(r['kind'] for r in refs), aspect_packages=sum(bool(r['aspects']) for r in joined),
                  aspects=len(aspects), configured=len(active), annotation_rules=sum(bool(r['annotations']) for r in active),
                  class_rules=sum(bool(r['classes']) for r in active), unregistered=[r['name'] for r in aspects if r not in active],
                  hf_occurrences=Counter(r['site'] for r in usages), scenarios=len(cases), actions=len(actions))
    report['sha256'] = {p.name: sha256(p.read_bytes()).hexdigest()
                        for p in [*sorted(DATA.glob('*.csv')), DATA / 'php/expected.json']}
    match('summary.json', (json.dumps(report, ensure_ascii=False, sort_keys=True, indent=2) + '\n').encode(), write)
    print('Annotation scope only:', dict(totals))
    print(f'{len(names)} packages, {len(attr)} attributes, {len(active)}/{len(aspects)} configured aspects, '
          f'{len(refs)} sites, {len(cases)} scenarios and {len(actions)} proposals checked')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--write', action='store_true', help='rebuild derived columns, HF snapshot and summary after review')
    parser.add_argument('--current', action='store_true', help='also compare the first-party wiring with the pinned HF snapshot')
    args = parser.parse_args()
    build(args.write, args.current)
    if args.current:
        match('hf-sites.csv', csv_data(hf_sites()), False)
