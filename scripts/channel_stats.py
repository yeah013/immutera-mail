#!/usr/bin/env python3
"""统计推广渠道参数（?from=xxx）带来的访问与演示登录量。

数据来源：Nginx access log。官网与在线演示共用同一个日志文件，日志格式里的
`$request` 会保留查询串，因此可以从下面两类请求识别来源：

  GET  /?from=v2ex                   页面访问（官网首页或演示登录页）
  POST /api/v1/session?from=v2ex     点击登录（2xx 记为成功，其余记为失败）

用法：
  python3 scripts/channel_stats.py /var/log/nginx/access.log
  python3 scripts/channel_stats.py /var/log/nginx/access.log*          # 含轮转日志
  python3 scripts/channel_stats.py /var/log/nginx/access.log --json

说明：默认日志格式不含 Host，官网首页和演示登录页的 GET / 会合并计入「访问」；
演示登录次数以 POST /api/v1/session 为准，是更可靠的渠道转化指标。
"""
from __future__ import annotations

import argparse
import gzip
import json
import re
import sys
from collections import defaultdict
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

LINE_RE = re.compile(
    r'^\S+ \S+ \S+ \[([^\]]+)\] "(\S+) (\S+) [^"]*" (\d{3}) '
)
SOURCE_RE = re.compile(r'^[a-z0-9_-]{1,24}$')


def iter_lines(paths: list[str]):
    for raw in paths:
        p = Path(raw)
        if not p.exists():
            print(f'[skip] not found: {p}', file=sys.stderr)
            continue
        opener = gzip.open if p.suffix == '.gz' else open
        with opener(p, 'rt', encoding='utf-8', errors='replace') as fh:
            for line in fh:
                yield line.rstrip('\n')


def parse_source(target: str) -> str:
    try:
        qs = parse_qs(urlsplit(target).query, keep_blank_values=False)
    except ValueError:
        return ''
    raw = (qs.get('from') or [''])[0].strip().lower()
    return raw if SOURCE_RE.match(raw) else ''


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description='立言邮推广渠道统计（解析 Nginx access log）')
    ap.add_argument('logs', nargs='*', default=['/var/log/nginx/access.log'],
                    help='Nginx access.log 路径，可传多个或通配符展开后的文件')
    ap.add_argument('--json', action='store_true', help='输出 JSON')
    args = ap.parse_args(argv)

    stats: dict[str, dict[str, int]] = defaultdict(
        lambda: {'visits': 0, 'logins_ok': 0, 'logins_fail': 0}
    )
    for line in iter_lines(args.logs):
        m = LINE_RE.match(line)
        if not m:
            continue
        _time, method, target, status = m.groups()
        src = parse_source(target)
        if not src:
            continue
        path = urlsplit(target).path
        row = stats[src]
        if method == 'GET' and path == '/':
            row['visits'] += 1
        elif method == 'POST' and path == '/api/v1/session':
            if status.startswith('2'):
                row['logins_ok'] += 1
            else:
                row['logins_fail'] += 1

    rows = [
        {'source': k, **v, 'login_rate': (v['logins_ok'] / v['visits'] if v['visits'] else 0.0)}
        for k, v in stats.items()
    ]
    rows.sort(key=lambda r: (-r['logins_ok'], -r['visits'], r['source']))

    if args.json:
        print(json.dumps(rows, ensure_ascii=False, indent=2))
        return 0

    if not rows:
        print('暂无带 ?from= 的访问记录。')
        return 0

    name_w = max(8, max(len(r['source']) for r in rows))
    print(f'{"渠道":<{name_w}}  {"页面访问":>8}  {"登录成功":>8}  {"登录失败":>8}  {"登录/访问":>9}')
    print('-' * (name_w + 44))
    for r in rows:
        print(f'{r["source"]:<{name_w}}  {r["visits"]:>8}  {r["logins_ok"]:>8}  '
              f'{r["logins_fail"]:>8}  {r["login_rate"]:>8.1%}')
    print('\n口径：页面访问 = GET /?from=xxx（官网或演示登录页）；登录成功 = 2xx 的 POST /api/v1/session?from=xxx。')
    return 0


if __name__ == '__main__':
    raise SystemExit(main())