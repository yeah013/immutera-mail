#!/usr/bin/env python3
"""立言邮历史邮件迁移工具：把旧邮箱的 IMAP 邮件逐封复制到目标 IMAP（默认立言邮）。

特点：
  - 仅依赖 Python 3 标准库（imaplib/ssl/json），无需安装 imapsync 或额外依赖；
  - 按文件夹映射：INBOX 与特殊文件夹（Sent/Drafts/Trash/Junk/Archive）按 SPECIAL-USE 角色对应，
    其余文件夹保留原名，可用 --map 覆盖；
  - 保留原邮件的 FLAGS 与 INTERNALDATE；跳过 \\Recent；
  - 断点续传：按文件夹记录 UIDVALIDITY 与已迁移的最大 UID，中断后重跑不会重复复制已完成的 UID；
  - 支持 --dry-run 预演、--limit 限制每个文件夹迁移封数、--list-folders 查看源/目标文件夹。

用法示例：
  export SOURCE_IMAP_PASS='旧邮箱密码'
  export TARGET_IMAP_PASS='立言邮密码'
  python3 scripts/migrate_imap.py \
    --source-host imap.old-mail.example --source-port 993 \
    --source-user alice@old.example \
    --target-host imap.ysdv.cn --target-port 993 \
    --target-user alice@ysdv.cn \
    --state migrate-state.json --dry-run
"""

import argparse
import base64
import getpass
import imaplib
import json
import os
import re
import ssl
import sys
import tempfile
import time

SPECIAL_ROLES = {
    "\\sent": "sent",
    "\\drafts": "drafts",
    "\\trash": "trash",
    "\\junk": "junk",
    "\\archive": "archive",
    "\\all": "all",
}
SAFE_FLAGS = {
    "\\seen", "\\answered", "\\flagged", "\\deleted", "\\draft",
    "$forwarded", "$important", "$todo", "$junk", "$notjunk",
}


def decode_mutf7(s: str) -> str:
    """把 IMAP 的 modified UTF-7 文件夹名解码为 Unicode，用于展示。"""
    out = []
    i = 0
    while i < len(s):
        ch = s[i]
        if ch != "&":
            out.append(ch)
            i += 1
            continue
        j = s.find("-", i + 1)
        if j == -1:
            out.append(s[i:])
            break
        if j == i + 1:
            out.append("&")
            i += 2
            continue
        b64 = s[i + 1:j].replace(",", "/")
        pad = "=" * ((4 - len(b64) % 4) % 4)
        try:
            out.append(base64.b64decode(b64 + pad).decode("utf-16-be"))
        except Exception:
            out.append(s[i:j + 1])
        i = j + 1
    return "".join(out)


def quote_mb(name: str) -> str:
    """给 IMAP 邮箱名加双引号并转义，确保带空格/特殊字符的文件夹可用。"""
    if name.upper() == "INBOX":
        return "INBOX"
    return '"' + name.replace("\\", "\\\\").replace('"', '\\"') + '"'


def parse_list_line(line: bytes):
    m = re.match(rb'^\((?P<flags>[^)]*)\)\s+(?P<delim>NIL|"[^"]*")\s+(?P<name>.*)$', line.strip())
    if not m:
        return None
    flags = m.group("flags").decode("ascii", "ignore").split()
    raw = m.group("name").strip()
    if raw.startswith(b'"') and raw.endswith(b'"') and len(raw) >= 2:
        raw = raw[1:-1].replace(b'\\"', b'"').replace(b"\\\\", b"\\")
    name = raw.decode("ascii")
    return name, flags


def list_folders(conn):
    typ, data = conn.list()
    if typ != "OK":
        raise RuntimeError(f"LIST failed: {data!r}")
    out = []
    for line in data:
        if not line:
            continue
        parsed = parse_list_line(line)
        if parsed:
            out.append(parsed)
    return out


def connect(host, port, tls_mode, user, password, insecure=False):
    if tls_mode == "ssl":
        ctx = ssl.create_default_context()
        if insecure:
            ctx.check_hostname = False
            ctx.verify_mode = ssl.CERT_NONE
        conn = imaplib.IMAP4_SSL(host, port, ssl_context=ctx, timeout=30)
    else:
        conn = imaplib.IMAP4(host, port, timeout=30)
        if tls_mode == "starttls":
            ctx = ssl.create_default_context()
            if insecure:
                ctx.check_hostname = False
                ctx.verify_mode = ssl.CERT_NONE
            conn.starttls(ssl_context=ctx)
    typ, data = conn.login(user, password)
    if typ != "OK":
        raise RuntimeError(f"login failed for {user}: {data!r}")
    conn._encoding = "utf-8"
    return conn


def flags_string(flags_from_meta: str) -> str:
    if not flags_from_meta.strip():
        return ""
    kept = []
    for f in flags_from_meta.split():
        if f.lower() in ("\\recent",):
            continue
        kept.append(f)
    return "(" + " ".join(kept) + ")" if kept else ""


def load_state(path):
    if not path or not os.path.exists(path):
        return {"version": 1, "folders": {}}
    with open(path, "r", encoding="utf-8") as fh:
        data = json.load(fh)
    data.setdefault("version", 1)
    data.setdefault("folders", {})
    return data


def save_state(path, state):
    if not path:
        return
    d = os.path.dirname(os.path.abspath(path)) or "."
    os.makedirs(d, exist_ok=True)
    fd, tmp = tempfile.mkstemp(dir=d, prefix=".migrate-state-", suffix=".json")
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as fh:
            json.dump(state, fh, ensure_ascii=False, indent=2)
        os.replace(tmp, path)
    finally:
        if os.path.exists(tmp):
            os.unlink(tmp)


def build_mapping(source_folders, target_folders, explicit_map, prefix):
    target_by_name = {name for name, _ in target_folders}
    target_by_role = {}
    for name, flags in target_folders:
        for f in flags:
            role = SPECIAL_ROLES.get(f.lower())
            if role and role not in target_by_role:
                target_by_role[role] = name

    plan = []
    for name, flags in source_folders:
        if name.upper() == "INBOX":
            dst = explicit_map.get(name) or explicit_map.get("INBOX") or next(
                (t for t in target_by_name if t.upper() == "INBOX"), "INBOX"
            )
        elif name in explicit_map:
            dst = explicit_map[name]
        else:
            role = next((SPECIAL_ROLES.get(f.lower()) for f in flags if f.lower() in SPECIAL_ROLES), None)
            if role and role in target_by_role:
                dst = target_by_role[role]
            else:
                dst = prefix + name
        plan.append({"source": name, "source_display": decode_mutf7(name), "dest": dst, "flags": flags})
    return plan, target_by_name, target_by_role


def ensure_target_folder(target, plan_item, target_by_name):
    dst = plan_item["dest"]
    if dst in target_by_name or dst.upper() == "INBOX":
        return
    typ, data = target.create(quote_mb(dst))
    if typ != "OK":
        # 有些服务器在并发或已存在时返回 NO，重新 LIST 校验一次
        refreshed = {n for n, _ in list_folders(target)}
        if dst not in refreshed:
            raise RuntimeError(f"cannot create target folder {decode_mutf7(dst)}: {data!r}")
    target_by_name.add(dst)


def copy_folder(source, target, item, state, state_path, args):
    src = item["source"]
    dst = item["dest"]
    label = f"{item['source_display']} -> {decode_mutf7(dst)}"
    typ, data = source.select(quote_mb(src), readonly=True)
    if typ != "OK":
        print(f"[跳过] {label}：无法选择源文件夹 {data!r}")
        return {"copied": 0, "skipped": 0, "failed": 0}
    _, uidv_data = source.response("UIDVALIDITY")
    uidv = uidv_data[0].decode("ascii", "ignore") if uidv_data and uidv_data[0] else "0"
    key = f"{src}\x00{dst}"
    rec = state["folders"].get(key, {})
    if rec.get("uidvalidity") != uidv:
        rec = {"uidvalidity": uidv, "last_uid": 0}
    last_uid = int(rec.get("last_uid", 0))
    typ, data = source.uid("SEARCH", None, "ALL")
    if typ != "OK":
        print(f"[跳过] {label}：UID SEARCH 失败 {data!r}")
        return {"copied": 0, "skipped": 0, "failed": 0}
    uids = []
    for chunk in data or []:
        if chunk:
            uids.extend(int(x) for x in chunk.split() if x.isdigit())
    uids = sorted(u for u in uids if u > last_uid)
    if args.limit and args.limit > 0:
        uids = uids[: args.limit]
    print(f"[文件夹] {label}：待迁移 {len(uids)} 封（源 UIDVALIDITY={uidv}，已迁至 UID {last_uid}）")
    stats = {"copied": 0, "skipped": 0, "failed": 0}
    if args.dry_run:
        stats["skipped"] = len(uids)
        return stats

    ensure_target_folder(target, item, args.__dict__.setdefault("_target_names", set()))
    for uid in uids:
        typ, fetched = source.uid("FETCH", str(uid), "(FLAGS INTERNALDATE BODY.PEEK[])")
        if typ != "OK":
            print(f"  ! UID {uid} 读取失败：{fetched!r}")
            stats["failed"] += 1
            continue
        raw, meta = None, ""
        for part in fetched or []:
            if isinstance(part, tuple) and len(part) >= 2:
                meta = part[0].decode("ascii", "ignore")
                raw = part[1]
                break
        if raw is None:
            print(f"  ! UID {uid} 响应中没有邮件正文，跳过")
            stats["failed"] += 1
            continue
        fm = re.search(r"FLAGS \(([^)]*)\)", meta)
        dm = re.search(r'INTERNALDATE ("[^"]+")', meta)
        flags = flags_string(fm.group(1) if fm else "")
        date_str = dm.group(1) if dm else None
        try:
            typ, resp = target.append(quote_mb(dst), flags or None, date_str, raw)
            if typ != "OK":
                raise RuntimeError(repr(resp))
        except Exception as exc:  # noqa: BLE001
            print(f"  ! UID {uid} 写入失败：{exc}")
            stats["failed"] += 1
            continue
        stats["copied"] += 1
        rec["last_uid"] = uid
        state["folders"][key] = rec
        save_state(state_path, state)
        if stats["copied"] % 25 == 0:
            print(f"  … 已迁移 {stats['copied']}/{len(uids)}")
    print(f"[完成] {label}：成功 {stats['copied']}，失败 {stats['failed']}，预演跳过 {stats['skipped']}")
    return stats


def main():
    ap = argparse.ArgumentParser(description="IMAP 历史邮件迁移工具（立言邮）")
    ap.add_argument("--source-host", required=True, help="源 IMAP 主机")
    ap.add_argument("--source-port", type=int, default=993)
    ap.add_argument("--source-tls", choices=["ssl", "starttls", "none"], default="ssl")
    ap.add_argument("--source-user", required=True)
    ap.add_argument("--source-pass", default=os.environ.get("SOURCE_IMAP_PASS", ""))
    ap.add_argument("--source-tls-insecure", action="store_true", help="源服务器证书校验失败时仍继续（仅内网旧服务器）")
    ap.add_argument("--target-host", required=True, help="目标 IMAP 主机（例如 imap.ysdv.cn）")
    ap.add_argument("--target-port", type=int, default=993)
    ap.add_argument("--target-tls", choices=["ssl", "starttls", "none"], default="ssl")
    ap.add_argument("--target-user", required=True)
    ap.add_argument("--target-pass", default=os.environ.get("TARGET_IMAP_PASS", ""))
    ap.add_argument("--target-tls-insecure", action="store_true")
    ap.add_argument("--folders", default="", help="只迁移这些源文件夹，用逗号分隔（默认全部）")
    ap.add_argument("--map", action="append", default=[], metavar="SRC=DST", help="显式文件夹映射，可重复")
    ap.add_argument("--prefix", default="", help="未匹配到目标特殊文件夹时，给目标文件夹加前缀")
    ap.add_argument("--state", default=".migrate-imap-state.json", help="断点状态文件路径；传空字符串禁用")
    ap.add_argument("--limit", type=int, default=0, help="每个文件夹最多迁移多少封（0 表示不限制）")
    ap.add_argument("--dry-run", action="store_true", help="只列出计划和数量，不写入目标")
    ap.add_argument("--list-folders", action="store_true", help="列出源与目标文件夹后退出")
    args = ap.parse_args()

    if not args.source_pass:
        args.source_pass = getpass.getpass("源邮箱 IMAP 密码: ")
    if not args.target_pass:
        args.target_pass = getpass.getpass("目标邮箱 IMAP 密码: ")

    explicit_map = {}
    for pair in args.map:
        if "=" not in pair:
            ap.error(f"--map 格式应为 SRC=DST：{pair}")
        k, v = pair.split("=", 1)
        explicit_map[k] = v

    state = load_state(args.state)
    source = connect(args.source_host, args.source_port, args.source_tls,
                     args.source_user, args.source_pass, args.source_tls_insecure)
    target = connect(args.target_host, args.target_port, args.target_tls,
                     args.target_user, args.target_pass, args.target_tls_insecure)
    try:
        src_folders = list_folders(source)
        dst_folders = list_folders(target)
        if args.list_folders:
            print("源文件夹：")
            for name, flags in src_folders:
                print(f"  {name}  [{decode_mutf7(name)}]  {' '.join(flags)}")
            print("目标文件夹：")
            for name, flags in dst_folders:
                print(f"  {name}  [{decode_mutf7(name)}]  {' '.join(flags)}")
            return 0

        selected = [x.strip() for x in args.folders.split(",") if x.strip()]
        if selected:
            wanted = set(selected)
            src_folders = [f for f in src_folders if f[0] in wanted or decode_mutf7(f[0]) in wanted]
            missing = wanted - {f[0] for f in src_folders} - {decode_mutf7(f[0]) for f in src_folders}
            if missing:
                print("警告：以下 --folders 未在源邮箱找到：" + ", ".join(sorted(missing)))

        plan, target_names, _ = build_mapping(src_folders, dst_folders, explicit_map, args.prefix)
        args._target_names = set(target_names)
        def acct(user, host):
            return user if "@" in user else f"{user}@{host}"
        print(f"迁移模式：{'预演（不写入）' if args.dry_run else '正式迁移'}；源 {acct(args.source_user, args.source_host)} -> 目标 {acct(args.target_user, args.target_host)}")
        total = {"copied": 0, "skipped": 0, "failed": 0}
        for item in plan:
            st = copy_folder(source, target, item, state, args.state, args)
            for k in total:
                total[k] += st.get(k, 0)
        print(f"全部完成：成功 {total['copied']}，失败 {total['failed']}，预演跳过 {total['skipped']}")
        return 1 if total["failed"] else 0
    finally:
        try:
            source.logout()
        except Exception:  # noqa: BLE001
            pass
        try:
            target.logout()
        except Exception:  # noqa: BLE001
            pass


if __name__ == "__main__":
    sys.exit(main())
