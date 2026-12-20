# 历史邮件与账号迁移指南

立言邮提供两条迁移路径：

1. **账号开通**：管理员在「账号」页（或 `POST /api/v1/accounts`）为目标邮箱创建账号；
2. **历史邮件迁移**：使用仓库自带的 `scripts/migrate_imap.py`，把旧邮箱的 IMAP 邮件逐封复制到立言邮。

脚本只依赖 Python 3 标准库，无需安装 imapsync；对源邮箱只读（`EXAMINE`），不会修改或删除旧邮件。

## 1. 迁移前准备

- 目标账号已在立言邮开通并确认可以登录（Webmail 或 IMAP `mail.ysdv.cn:993`）。
- 源邮箱的 IMAP 地址、端口与凭据：
  - QQ 邮箱 / 163 / 126 等需要使用「授权码」，不是网页登录密码；
  - 自建服务器若使用自签证书，可加 `--source-tls-insecure`（仅限可信内网）。
- 建议先在目标账号上用 `--dry-run` 与 `--limit` 做小批量验证。

## 2. 基本用法

```bash
export SOURCE_IMAP_PASS='旧邮箱授权码'
export TARGET_IMAP_PASS='立言邮邮箱密码'

# 2.1 查看源与目标文件夹（只读，不写入）
python3 scripts/migrate_imap.py \
  --source-host imap.old-mail.example --source-port 993 \
  --source-user alice@old.example \
  --target-host mail.ysdv.cn --target-port 993 \
  --target-user alice@ysdv.cn \
  --list-folders

# 2.2 预演：只统计每个文件夹待迁移封数
python3 scripts/migrate_imap.py \
  --source-host imap.old-mail.example --source-port 993 \
  --source-user alice@old.example \
  --target-host mail.ysdv.cn --target-port 993 \
  --target-user alice@ysdv.cn \
  --state migrate-state.json --dry-run

# 2.3 正式迁移（默认全量文件夹）
python3 scripts/migrate_imap.py \
  --source-host imap.old-mail.example --source-port 993 \
  --source-user alice@old.example \
  --target-host mail.ysdv.cn --target-port 993 \
  --target-user alice@ysdv.cn \
  --state migrate-state.json
```

也可以把密码放在 `--source-pass` / `--target-pass`，但不建议写入 shell 历史；推荐使用环境变量或执行时交互输入。

## 3. 文件夹映射规则

- `INBOX` 始终映射到目标的 `INBOX`。
- 源文件夹带有 SPECIAL-USE 标记（`\Sent`、`\Drafts`、`\Trash`、`\Junk`、`\Archive`）时，自动映射到目标对应角色的文件夹（立言邮默认是 `Sent Items`、`Drafts`、`Deleted Items`、`Junk Mail`）。
- 其余文件夹保留原名；目标不存在时自动创建。可用 `--prefix` 给这些文件夹统一加前缀。
- 需要精确控制时使用 `--map SRC=DST`（可重复）：

```bash
python3 scripts/migrate_imap.py ... \
  --folders '项目资料,客户往来' \
  --map '项目资料=客户项目' \
  --map '客户往来=客户往来'
```

`--folders` 支持填源邮箱里的原始文件夹名或解码后的中文名。

## 4. 保真与断点续传

- 保留原邮件的 `FLAGS`（已读、星标、回复等）与 `INTERNALDATE`；自动忽略 `\Recent`。
- 状态文件 `--state migrate-state.json` 按「源文件夹 + 目标文件夹」记录 `UIDVALIDITY` 与已迁移的最大 UID：
  - 中途网络中断、手动停止后，用相同命令重跑即可从断点继续，不会重复复制已完成的 UID；
  - 源邮箱 `UIDVALIDITY` 变化时会自动从头重新评估该文件夹。
- `--limit N` 可限制每个文件夹本次最多复制 N 封，适合先灰度试迁。

## 5. 迁移后校验

```bash
python3 scripts/migrate_imap.py ... --dry-run
```

状态文件已记录最大 UID 时输出「待迁移 0 封」即表示该文件夹已同步完成。随后在立言邮 Webmail 中抽查收件箱、已发送与附件下载，并检查搜索（全文索引会在后台自动建立，稍等片刻即可搜到迁移邮件）。

## 6. 通讯录与日历迁移

立言邮的通讯录与日历直接使用引擎内置的 CardDAV / CalDAV，与 Webmail 中的「通讯录」「日历」是同一份数据：

- **从旧客户端导出的 `.vcf` / `.ics`**：在手机、Outlook、Thunderbird 或苹果通讯录中把账号指向
  `https://mail.ysdv.cn/dav/card/`（CardDAV）或 `https://mail.ysdv.cn/dav/cal/`（CalDAV），
  账号为完整邮箱地址与邮箱密码，同步即可完成迁移。
- 迁移后也可以在 Webmail 的「通讯录」「日历」页直接增删改，改动会实时反映到 DAV 客户端。

## 7. 注意事项

- 脚本按 UID 追加迁移，不删除源邮件，也不迁移旧邮箱的密码、自动转发、过滤规则、签名等账号设置；这些请在立言邮中重新配置。
- 大批量迁移建议在业务低峰执行，并保留源邮箱一段时间用于对照。
- 若源服务器只开放 993（SSL）或 143（STARTTLS），通过 `--source-tls ssl`（默认）或 `--source-tls starttls` 指定；端口 143 对应 `--source-port 143`。
