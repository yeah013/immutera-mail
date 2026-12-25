# 架构说明

## 1. 组件与职责边界

| 组件 | 语言 | 进程 | 职责 | 不做什么 |
|---|---|---|---|---|
| engine | Rust（独立进程，见 NOTICE.md） | `immutera-mail-engine` | SMTP/IMAP/POP3/JMAP/CalDAV/CardDAV/Sieve、DKIM/DMARC/ARC、ACME、反垃圾、投递队列、Blob 存储 | 不做品牌、不做业务逻辑、不面向终端用户暴露 UI |
| gateway | Go（本仓库） | `immutera-mail-gateway` | 白标前端托管、会话与 RBAC、域名/账号管理、配额与审计、JMAP 反代、业务集成（ERP/工单） | 不实现邮件协议，不直接读写邮件表 |
| web | 原生 ESM（本仓库） | 静态资源 | 登录、邮件三栏、通讯录、设置 | 不直连引擎，不做协议解析 |
| 数据库 | PostgreSQL 16+ | 服务 | 引擎元数据 + 网关侧业务表（分库或分 schema） | — |

**边界原则**：网关与引擎之间只有三种通道——JMAP（HTTP）、LMTP（投递注入）、管理 API（JMAP 对象）。禁止 Go 侧链接或改写引擎源码。这样既保持与 Stalwart 的许可与进程边界清晰，也让引擎可以独立升级。

## 2. 端口

| 端口 | 归属 | 暴露面 | 说明 |
|---|---|---|---|
| 25 | engine | 公网 | MX 收信 |
| 587 | engine | 公网（建议限源） | Submission，要求 STARTTLS + 认证 |
| 465 / 993 / 995 | engine | 公网 | 隐式 TLS |
| 143 / 110 | engine | 内网或关闭 | 明文协议，默认不对外 |
| 8080 | engine | 127.0.0.1 | JMAP / 管理 API |
| 18444 | gateway | 仅本机（由 nginx 反代对外） | 前端 + `/api/v1/*` + `/jmap/*` 反代 |

## 3. 请求路径

```
浏览器
  ├─ GET  /                → gateway 静态前端（web/）
  ├─ POST /api/v1/session  → gateway 用 Basic 凭据向引擎 /.well-known/jmap 求证
  │                          成功 → 签发 HMAC 会话 Cookie（12h），口令暂存进程内存 vault
  ├─ /api/v1/mail/*        → gateway 以会话所属用户的口令调引擎 JMAP
  │                          （Mailbox/get、Email/query、Email/get、Email/set、EmailSubmission/set）
  │                          含 /mail/batch（批量改标记/移入已删除，一次 Email/set 调用）
  ├─ GET  /api/v1/mail/attachments/{blobId} → 网关取回附件并重写下载响应头
  ├─ POST /api/v1/mail/attachments → multipart 上传（字段 file，≤10 MB）→ 网关转存引擎 Blob（JMAP uploadUrl）
  ├─ POST /api/v1/mail/drafts、PUT|DELETE /api/v1/mail/drafts/{id}
  │                          → 新建 / 覆盖 / 删除草稿（Email/set，草稿箱 + $draft 关键字）
  ├─ POST /api/v1/mail/send  → 先落草稿（带 draft_id 则覆盖）→ EmailSubmission/set 投递
  │                          并 onSuccessUpdateEmail 移入已发送；带附件时用 multipart/mixed bodyStructure
  ├─ GET  /jmap/*          → gateway 反代到 engine:8080（携带浏览器 Cookie 换取的令牌）
  └─ GET  /healthz         → 引擎可达性 + 版本
```

会话设计取舍：

- **Cookie 不落库、无状态**。Cookie = `base64(address|exp|nonce).hmac(sha256, IM_SECRET)`，每次登录序号随机；退出登录的票据记入内存注销名单（按票据摘要，过期即清），在过期前复用会被拒。
- **口令只驻留内存**。登录成功后把口令放进 `internal/vault`（地址 → 口令，TTL 12h），用于以该用户身份调用 JMAP；退出登录即删，进程重启即清空，不写日志、不落盘。重启后旧 Cookie 仍能校验签名，但取不到口令，接口返回 `SESSION_STALE` 引导重登。
- **每次登录都向引擎求证**，网关不成为第二认证源，避免"网关密码"与"邮箱密码"两套真相。
- 失败统一返回 `INVALID_CREDENTIALS`，不区分账号不存在与密码错误。
- **登录限速**在网关内存完成：账号与来源地址各计连续失败，5 次起锁定 30 秒并逐次翻倍（上限 15 分钟），不依赖存储。
- **写请求同源校验**：非 GET 请求若携带 `Origin`，主机必须与 `Host` 一致，否则 403。
- **引擎连接复用**：`internal/jmap` 的所有客户端共用同一 `http.Transport` 连接池。

## 4. 数据归属

| 数据 | 存放 | 备份方式 |
|---|---|---|
| 邮件正文与附件 | 引擎 Blob（本地目录或 S3） | 引擎自带备份 + 对象存储版本化 |
| 待发草稿（含尚未发送的附件） | 引擎草稿箱邮件 + 已上传 Blob | 随引擎数据备份；发送成功即移入已发送 |
| 邮件索引/元数据 | 引擎 PG（独立 schema） | pg_dump |
| 网关业务表（租户、配额、审计、品牌包） | 网关 PG schema | pg_dump（与引擎分开，便于单独迁移） |
| 品牌包（logo/色板/文案） | `brands/<id>/` + DB 引用 | 随仓库与备份包 |

## 5. 故障域

| 故障 | 表现 | 处置 |
|---|---|---|
| engine 挂 | 前端可打开，登录提示"引擎暂不可用"；收信由对端 MX 重试 | systemd 自动重启；`/healthz` 为 degraded，接入探活告警 |
| gateway 挂 | 邮件客户端（IMAP/SMTP）不受影响，仅 Web 不可用 | 重启 gateway；会话无状态，无需恢复 |
| PG 挂 | 双进程均不可用 | 主从或定时快照恢复 |
| IM_SECRET 丢失 | 所有 Web 会话失效，用户重登即可 | 密钥入库/配置管理，不随容器重建而丢失 |

## 6. 升级策略

- 引擎：跟随上游小版本，先在预发跑 `imapsync` 回归 + JMAP 冒烟，再滚动。
- 网关：单二进制替换 + `systemctl restart`，无迁移脚本（业务表变更走 `migrations/`）。
- 前端：静态资源带版本查询串，`immutable` 缓存；HTML 走 `no-cache`，发版即生效。
