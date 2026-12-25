# Immutera Mail · 立言邮

> 白标邮件系统：独立邮件引擎 + Go 控制面 + 自研 Webmail，品牌、界面、权限与审计全部自有。
> 交付形态为单一租户可私有化部署，面向政企内网与自有品牌邮件服务。

**一句话定位**：把工业级邮件协议栈交给引擎，把品牌、权限、审计与业务集成握在自己手里。

---

## 1. 为什么是这套架构

| 决策 | 结论 | 理由 |
|---|---|---|
| 协议引擎 | **独立进程的邮件引擎**（Rust，单二进制，见 `NOTICE.md`） | SMTP/IMAP/POP3/JMAP/CalDAV/CardDAV/Sieve/ACME/MTA-STS 全内置，经过第三方渗透测试，schema 已冻结 |
| 控制面 | **Go**（本仓库 `cmd/gateway`） | 与 Immutera CMS 同栈，部署为单二进制；负责认证、会话、品牌、审计、配额、业务集成 |
| Webmail | **自研前端**（本仓库 `web/`） | 白标所需：品牌可换、界面可改、不携带上游 UI 资产 |
| 边界 | 进程隔离，协议调用 | 控制面**不链接**引擎代码，只通过 JMAP / LMTP / HTTP 调用，隔离双方许可与升级节奏 |
| 部署 | systemd 双进程，不用 Docker | 政企机房常见：单机、无容器运行时、需可审计的进程清单 |

数据流：

```
浏览器 ──HTTPS──> gateway(Go, 127.0.0.1:18444) ──/jmap 反代──> engine(独立进程, :8080)
                      │                                  │
                      ├── 静态前端 web/                   ├── SMTP 25 / submission 587
                      ├── 会话与 RBAC                     ├── IMAP 143/993  POP3 110/995
                      └── 审计与配额                       └── PostgreSQL(元数据) + 本地/S3(Blob)
```

## 2. 当前状态

| 里程碑 | 内容 | 状态 |
|---|---|---|
| M0 | 仓库、品牌、白标前端壳、网关骨架、健康检查与 JMAP 反代 | ✅ 完成 |
| M1 | 会话与登录走 JMAP（Basic → 会话票据）、域名/账号管理 API | ✅ 完成 |
| M2 | Webmail 三栏接 JMAP（Email/query + Email/get + Email/set + EmailSubmission/set） | ✅ 完成 |
| M3 | 数据迁移（旧 IMAP → scripts/migrate_imap.py；地址簿/日历 → CardDAV/CalDAV） | ✅ 完成 |
| M4 | 审计、配额、品牌包（logo/色板/域名）、安装器与升级通道 | ⏳ 待做 |

M2 的 Webmail 能力：

- 文件夹栏：按角色列出收件箱、草稿箱、已发送、归档、垃圾邮件、已删除，带未读角标
- 邮件列表：时间倒序、未读/星标/附件标记、全文关键词搜索、分页上限 50 封
- 阅读面板：发件人、收件人、时间、正文（纯文本原样，HTML 经白名单清洗）、附件清单
- 操作：回复、转发、加星标、标记未读、移入已删除（无回收站时彻底删除）
- 附件：阅读面板列出附件名称、类型与大小，点击经网关代理下载（网关以当前用户凭据取回，重写下载响应头，只放行常见文档与图片类型）
- 批量与分页：列表可切换「选择」模式勾选或全选，批量标为已读、删除（一次请求一次引擎调用）；超过一页时底部提供「加载更多」按位续取
- 写信与附件：收件人/抄送/主题/正文，可添加最多 10 个附件（单个不超过 10 MB），附件清单以胶囊标签展示、可逐个移除，Ctrl/⌘+Enter 发送；浏览器选中的文件先以表单上传到网关（`POST /api/v1/mail/attachments`），网关转存为引擎 Blob（JMAP `uploadUrl`）并在发信时以 `multipart/mixed` 的 `bodyStructure` 引用
- 草稿自动保存：停止输入约 1.2 秒后自动新建或覆盖草稿，抽屉底部实时显示「未保存 / 保存中… / 草稿已保存 HH:MM:SS」，保存请求串行排队避免并发产生重复草稿；点取消、点关闭、按 Esc 或点遮罩都会先把最新内容落盘并提示「已保存到草稿箱」；草稿箱中打开草稿可点「继续编辑」回填收件人、抄送、主题、正文与附件；发送时先落最新草稿再带同一条草稿投递，成功后该草稿自动移入已发送、不重复留存

二期能力（v0.7.0）：

- **会话线程聚合**：邮件列表可切换「会话」模式，按 `threadId` 折叠同一会话并显示会话封数；阅读面板顶部提供会话内邮件切换条
- **通讯录**：Webmail 新「通讯录」视图，支持搜索、新建、编辑、删除联系人，与 CardDAV 共享同一份地址簿；可从联系人直接「写信」预填收件人
- **日历**：Webmail 新「日历」视图，提供月历网格、当日议程、新建/编辑/删除日程，与 CalDAV 共享同一份日历
- **历史邮件迁移工具**：`scripts/migrate_imap.py`（纯 Python 标准库，支持文件夹角色映射、`--map`、`--dry-run`、`--limit` 与按 UID 断点续传），详见 `docs/MIGRATION.md`
- **账号迁移**：管理员在「账号」页开通目标邮箱后，用迁移脚本复制历史邮件；通讯录/日历通过 CardDAV/CalDAV 客户端同步

三期能力（v0.8.0）：

- **发送队列管理**：管理台新增「队列」视图，基于引擎 `x:QueuedMessage` 查看排队邮件、发件人、大小、每个收件人的队列/状态/重试次数/下次重试时间与最近错误；支持单封「立即重试」（永久失败收件人先恢复为 Scheduled 再重排）、「取消投递」、按收件人/发件人/文本筛选，以及「暂停投递 / 恢复投递」（`x:Action` 的 `PauseMtaQueue` / `ResumeMtaQueue`）
- **外发中继配置**：管理台新增「中继」视图，基于 `x:MtaRoute`（Relay 变体）与 `x:MtaOutboundStrategy` 修改中继主机、端口、SSL/TLS 或 STARTTLS、认证账号与密码，保存后立即生效并可切换为默认外发中继；支持真实 SMTP 连接 + AUTH 测试（不发信、不回显已保存密码）；密码只写入引擎，不落入日志与静态文件
- **控制面鉴权修复**：管理侧 JMAP 客户端改为携带引擎管理员 Basic 凭据（`IM_ENGINE_USER` / `IM_ENGINE_PASS`），修复域名/账号/队列/中继等 `x:*` 管理对象在真实引擎上返回 401 的问题
- **新增接口**：`GET /api/v1/queue?q=`、`POST /api/v1/queue/{id}/retry`、`DELETE /api/v1/queue/{id}`、`POST /api/v1/queue/pause`、`POST /api/v1/queue/resume`、`GET|PUT /api/v1/relay`、`POST /api/v1/relay/test`

体验优化（v0.8.1）：

- **域名管理 DNS 记录抽屉重构**：由拥挤的三列表格改为卡片列表，完整展示记录值与说明，长 DKIM/TXT 值不再逐字符换行；每条记录的主机记录、记录值均支持一键复制，并提供「复制全部记录」
- **登记簿持久化**：域名、账号与操作留痕通过 `IM_STATE_FILE` 原子写入磁盘（生产为 `/var/lib/immutera-mail/registry.json`；第 9 期起配置 `IM_DB_URL` 后以 PostgreSQL JSONB 快照为主存储并自动从该文件导入），控制面重启不再丢失域名/账号登记；引擎已存在同名域名时重新登记按幂等处理

第 4 期能力（v0.9.0）：

- **引擎适配底座**：账号/域名管理全面切换到当前 Stalwart 对象 schema（`@type`、`domainId`、`credentials`、`roles`、`permissions`、`quotas.maxDiskQuota`），创建、编辑、停用、删除与待同步重试均按引擎对象编码提交
- **多域与别名**：域名支持说明、全收地址（catch-all）与域名别名；账号支持多别名（`x:Account` 的 `aliases`），可用于收件与发件身份
- **邮件列表**：管理台新增「邮件列表」视图，对接引擎 `x:MailingList`，支持 all@、dev@ 等列表地址的创建、成员维护与删除
- **离职交接**：账号支持「离职交接」一键流程——冻结登录与外发（保留收信与历史邮件）、创建保留副本的自动转发规则给接手人、立即吊销该账号全部网页会话；支持「恢复」解除冻结并清理转发规则
- **外发风控**：账号支持单日外发封数上限（同步引擎 `x:MtaOutboundThrottle` 按发件人限速，超限延迟投递不丢信）与单封收件人上限（网页发信超限直接拒绝）；每日计数按北京时间自然日持久化
- **会话与留痕**：会话票据加入签发时间与按账号全端下线机制；操作留痕覆盖域名修改、账号更新、离职交接、恢复与邮件列表操作
- **新增接口**：`PATCH /api/v1/domains/{name}`、`POST /api/v1/accounts/{address}/offboard`、`POST /api/v1/accounts/{address}/restore`、`GET|POST /api/v1/mailing-lists`、`PUT|DELETE /api/v1/mailing-lists/{id}`；`PATCH /api/v1/accounts/{address}` 新增 `aliases`、`daily_send_limit`、`max_recipients`

第 5 期能力（v1.0.0）：

- **共享邮箱（Shared Mailbox）**：支持 sales@、support@、finance@ 等多人共用邮箱，管理员可在「共享邮箱」视图创建与委派成员，权限分为「只读 / 可回复 / 可代发」；共享邮箱拥有独立加密密码，成员无需共享密码即可登录使用
- **共享邮箱 Webmail 协作**：普通账号登录后可在邮箱切换器中切换到被委派的共享邮箱，按权限查看、回复或代发邮件；发信时以「共享邮箱名义 + 操作人 Sender」发出，操作留痕动作 `shared_mail.send` 记录实际操作人与所属共享邮箱，管理员可查看发送记录
- **部门与动态邮件组**：「部门」视图维护部门及部门组地址（如 all@、dev@），成员按账号部门归属自动同步为引擎动态邮件组（仅活跃且未转发的账号入组）；新员工入职/调岗自动进出组，非空部门禁止删除
- **新增接口**：`GET|POST /api/v1/shared-mailboxes`、`PATCH|DELETE /api/v1/shared-mailboxes/{address}`、`GET /api/v1/shared-mailboxes/mine`、`GET /api/v1/shared-mailboxes/{address}/audit`、`GET|POST /api/v1/departments`、`PATCH|DELETE /api/v1/departments/{name}`、`POST /api/v1/departments/sync`；`GET /api/v1/mailing-lists` 返回动态邮件组（带 `dynamic:true`）

第 6 期能力（v1.1.1）：

- **共享邮箱直连客户端**：管理台共享邮箱新增「客户端」抽屉，展示 IMAP（993 SSL/TLS）、SMTP（587 STARTTLS）、POP3（995 SSL/TLS）连接参数，可查看/复制客户端密码，并支持一键重置密码（旧密码立即失效）；创建/编辑共享邮箱支持容量配额、单日外发上限与单封收件人上限
- **共享邮箱独立外发风控**：共享邮箱发信按独立计数消耗每日额度，超限返回 429 `DAILY_SEND_LIMIT`；单封收件人上限独立生效，越限返回 400；管理员重置普通账号密码后即时吊销该账号网页会话
- **企业目录同步（CSV）**：管理台新增「目录同步」视图，支持按中文/英文表头批量导入账号，自动创建缺失部门并同步动态邮件组；支持预演校验（不落库）、更新已有账号、别名/限额/停用状态设置、未提供密码的新账号生成一次性初始密码（仅展示一次）
- **SCIM 2.0 入站**：提供 `/scim/v2` 标准的 ServiceProviderConfig / ResourceTypes / Schemas / Users / Groups 接口，使用 Bearer Token（SHA-256 存储）鉴权；支持用户创建/查询/过滤/更新/停用（删除为软停用并保留邮件）、组映射部门与动态邮件组（成员增删、改名迁移、组地址通过 `urn:immutera:mail:groupAddress` 扩展提供），管理台可生成/轮换/停用/启用/撤销令牌并查看最近同步结果
- **管理面权限加固**：域名、账号、重置密码、邮件列表、共享邮箱、部门、目录同步、概览、审计、队列与中继等管理接口统一要求管理员权限，普通账号访问返回 403
- **新增接口**：`GET /api/v1/shared-mailboxes/{address}/client-credentials`、`POST /api/v1/shared-mailboxes/{address}/client-password/rotate`、`POST /api/v1/accounts/{address}/password`、`POST /api/v1/directory/import`、`GET|PATCH /api/v1/directory/scim`、`POST|DELETE /api/v1/directory/scim/token`、`/scim/v2/*`


第 7 期能力（v1.2.0）：

- **超大附件中转站（Cloud Attachment）**：超过 10 MB 的文件自动（或手动点击「超大附件」）流式上传到私有云盘（默认本地目录 `IM_CLOUD_DIR`，默认单文件上限 2 GiB，可切换 `IM_CLOUD_BACKEND=s3` + `IM_S3_*` 对接 S3/MinIO），生成带 6 位提取码与有效期（默认 168 小时，`IM_CLOUD_TTL_HOURS`）的公开下载页链接 `/c/{id}`，发信时自动把文件名、下载链接、提取码、有效期追加到正文；提取码只存 HMAC 哈希，错误次数由登录限速器按链接+IP 锁定
- **邮件模板与强制企业签名档**：管理台「模板签名」视图维护全局模板与统一签名档（`templates` / `signature` 登记簿持久化）；Webmail 写信抽屉下拉套用模板；启用签名档后由服务端在发信时强制追加（不重复追加），直连 SMTP 客户端不经过网关不在约束范围
- **Sieve 服务端过滤规则与休假自动回复**：Webmail 侧边栏「过滤规则」提供可视化规则（发件人/收件人/主题/正文/任意位置包含关键词 → 移动文件夹/打标签/星标/标已读/转发，最多 1 条转发），保存时编译为 Sieve 脚本经 JMAP blob 上传并写入 `immutera-rules`；标签以 `label-<hex>` 关键字写入邮件并在列表/阅读区显示；「休假回复」读写引擎 `VacationResponse` singleton（开关/主题/正文/生效起止时间）
- **定时发送与延迟撤回**：写信抽屉支持指定时间定时发送，或默认 15 秒（可选 10/15/30 秒或立即）延迟发送；基于引擎 `FUTURERELEASE`（`envelope.mailFrom.parameters.HOLDFOR`）实现，无需网关定时队列；发送后浮条倒计时内可点击「撤回发送」调用 `POST /api/v1/mail/submissions/{id}/cancel` 将 `undoStatus` 置为 `canceled` 并删除已发送副本、退回当日外发额度；超过窗口无法撤回
- **跨系统联动 Webhook**：管理台「Webhook」视图配置监听邮箱（普通账号需填密码并 AES-GCM 加密保存；共享邮箱复用共享凭据）、接收 URL 与签名密钥；网关每 5 秒轮询启用订阅的收件箱，把新邮件（from/to/cc/subject/preview/text_body/附件摘要）以 JSON POST 推送，附带 `X-Immutera-Event`、`X-Immutera-Delivery`、`X-Immutera-Timestamp`、`X-Immutera-Signature: sha256=HMAC_SHA256(secret, timestamp + "." + rawBody)`；网络错误/5xx 自动重试一次；管理页展示最近 30 条投递记录并支持发送测试通知
- **新增接口**：`POST|GET /api/v1/cloud/attachments`、`DELETE /api/v1/cloud/attachments/{id}`、`GET|POST /c/{id}`（公开提取页）、`GET /api/v1/mail/templates`、`GET|POST /api/v1/templates`、`PUT|DELETE /api/v1/templates/{id}`、`GET /api/v1/mail/signature`、`GET|PUT /api/v1/signature`、`GET|PUT /api/v1/mail/filters`、`GET|PUT /api/v1/mail/vacation`、`GET /api/v1/mail/submissions/{id}`、`POST /api/v1/mail/submissions/{id}/cancel`、`GET|POST /api/v1/webhooks`、`PUT|DELETE /api/v1/webhooks/{id}`、`POST /api/v1/webhooks/{id}/test`；`POST /api/v1/mail/send` 新增 `cloud_attachments`、`undo_seconds`、`scheduled_at` 字段
- **部署注意**：nginx 需提高 `client_max_body_size`（建议 `2g`）、关闭 `proxy_request_buffering` 并延长代理读写超时，以支持超大附件流式上传；网关环境变量新增 `IM_CLOUD_DIR`、`IM_CLOUD_MAX_BYTES`、`IM_CLOUD_TTL_HOURS`、`IM_PUBLIC_URL`，可选 `IM_CLOUD_BACKEND=s3` 与 `IM_S3_ENDPOINT/REGION/BUCKET/ACCESS_KEY/SECRET_KEY/PATH_STYLE`

第 8 期能力（v1.3.0）：

- **移动端 PWA（可安装）**：新增 `manifest.webmanifest`、`sw.js` 与一套 8 位 PNG 图标（192/512/maskable/apple-touch/badge），支持 Android Chrome / Edge 及 iOS 16.4+ Safari「添加到主屏幕」独立窗口运行；应用快捷方式支持直接打开写信（`/?compose=1`）
- **离线应用外壳**：Service Worker 预缓存应用外壳静态资源（HTML/CSS/JS/图标），断网启动时展示离线提示页；**离线只缓存界面外壳，不缓存 `/api/`、`/jmap/`、`/scim/` 等接口响应，也不缓存任何邮件正文、附件或通讯录数据**
- **新邮件 Web Push 通知**：网关内置 VAPID（ES256，标准库实现）与 RFC 8291 `aes128gcm` 加密推送，无需额外依赖；登录后可在「App 与通知」面板一键开启，支持多设备订阅（每账号最多 10 台）、发送测试通知与关闭；后台每 8 秒轮询已绑定账号的收件箱，只推送发件人与主题（不推送正文/预览），点击通知直达 Webmail；端点返回 404/410 时自动清理失效订阅
- **VAPID 密钥持久化**：优先读取 `IM_VAPID_PUBLIC_KEY` / `IM_VAPID_PRIVATE_KEY`；未配置时自动生成并保存到 `<StateFile>.vapid.json`（权限 0600，也可用 `IM_VAPID_KEY_FILE` 指定），重启与多设备订阅保持一致
- **移动端 Webmail 单栏体验**（≤760px）：底部导航（邮件/通讯录/日历/更多）、「更多」底部面板（全部功能入口、主题切换、App 与通知、退出）、文件夹抽屉、列表 → 阅读 → 返回的单栏切换、写信全屏适配安全区；桌面端布局保持不变
- **新增接口**：`GET /api/v1/push/config`、`POST /api/v1/push/subscribe`、`POST /api/v1/push/unsubscribe`、`POST /api/v1/push/test`（均需登录）
- **部署注意**：网关环境变量可选 `IM_VAPID_PUBLIC_KEY`、`IM_VAPID_PRIVATE_KEY`、`IM_VAPID_SUBJECT`（默认 `mailto:noreply@ysdv.cn`）、`IM_VAPID_KEY_FILE`、`IM_PUSH_POLL_SECONDS`（默认 8）；`IM_PUSH_ALLOW_INSECURE` 仅用于本机 `http://127.0.0.1` 冒烟测试，生产保持关闭。网关运行用户需可写状态目录以生成 VAPID 密钥文件；对外必须使用 HTTPS（Web Push 与 Service Worker 的硬性要求）。`sw.js` 由网关设置 `Cache-Control: no-cache` 与 `Service-Worker-Allowed: /`，`.webmanifest` 返回 `application/manifest+json`

第 9 期能力（v1.4.0）：

- **登记簿迁移 PostgreSQL**：新增 `IM_DB_URL`（PostgreSQL 连接串）。配置后网关把域名、账号、共享邮箱、模板、Webhook、租户、签名档与操作留痕整体以 JSONB 单行快照存入 `immutera_mail_registry` 表（`id=1`，含 revision 与 updated_at），每次变更 UPSERT 持久化；首次启用且数据库无快照时自动从 `IM_STATE_FILE` 导入现有 `registry.json`，数据库不可用时回退文件存储。未配置 `IM_DB_URL` 时保持原有 JSON 文件模式兼容
- **多租户模型**：新增租户实体（ID/slug/名称/状态/套餐/负责人/配额），历史数据自动归入默认租户 `default`（企业版、不限额）；域名归属租户，账号新增 `role`（`admin` 为租户管理员）；共享邮箱、模板、Webhook、审计均带租户归属，签名档由全局改为按租户独立配置（旧签名自动迁移到 `default`）
- **租户隔离与权限边界**：平台管理员（`IM_ENGINE_USER`）管理全部租户；租户管理员只能管理本租户域名、账号、共享邮箱、模板签名、Webhook、概览与审计，跨租户资源操作返回 403 `TENANT_FORBIDDEN`；部门动态组、目录同步/SCIM、邮件列表、投递队列与外发中继为平台级能力，仅平台管理员可用；共享邮箱成员与离职接手人必须属于同一租户
- **套餐配额与租户生命周期**：`starter` 1 域名 / 5 账号 / 10 GiB、`business` 5 / 50 / 100 GiB、`enterprise` 不限（0 表示不限）；创建域名、账号和共享邮箱时校验租户状态与数量/存储配额，超限返回 409 `TENANT_QUOTA`；停用租户（`suspended`）立即撤销该租户全部账号会话并阻止登录与新建资源（403 `TENANT_SUSPENDED`），历史邮件不丢失；仍有资源时禁止删除租户（409 `TENANT_IN_USE`）
- **租户管理台**：管理台新增「租户」视图（仅平台管理员可见），支持租户列表与用量展示、开通向导（可同时登记主域名并创建租户管理员账号，支持跳过引擎推送）、编辑名称/套餐/配额/负责人、停用/启用与删除；账号编辑弹窗新增「租户角色」选择并可设/取消租户管理员（至少保留一名管理员）；登录与会话接口返回 `is_super_admin`、`is_tenant_admin`、`tenant_id`、`tenant_name`，界面显示所属租户与身份
- **新增接口**：`GET|POST /api/v1/tenants`、`GET|PATCH|DELETE /api/v1/tenants/{id}`（均需平台管理员）；`PATCH /api/v1/accounts/{address}` 与 `POST /api/v1/accounts` 支持 `role`；`GET /api/v1/overview` 增加 `tenant_id`/`is_super` 字段
- **部署注意**：新增环境变量 `IM_DB_URL`（可选，如 `postgres://immutera_mail:***@127.0.0.1:5432/immutera_mail?sslmode=disable`，建议放在权限 0640 的网关环境文件中）；升级前备份 `/var/lib/immutera-mail/registry.json` 与 PostgreSQL；首次启动自动建表并导入现有登记簿

## 3. 快速开始

```bash
# 1) 起引擎（示例：单机 systemd 或直接运行二进制）
# 按引擎自身文档启动邮件引擎（进程名 immutera-mail-engine，配置 /etc/immutera-mail/）

# 2) 起控制面
export IM_ENGINE_URL=http://127.0.0.1:8080
export IM_ENGINE_ACCOUNT=b
export IM_ENGINE_USER=admin@example.com      # 引擎管理员账号（管理侧 JMAP 对象鉴权）
export IM_ENGINE_PASS='替换为引擎管理员密码'  # 只通过环境变量注入，禁止写入仓库
export IM_LISTEN=127.0.0.1:18444
export IM_BRAND=immutera
go run ./cmd/gateway

# 3) 打开 http://127.0.0.1:18444
```

健康检查：`GET /healthz` 返回引擎可达性与版本。JMAP 反代：`/jmap/*` 与 `/api/*`（引擎管理 API 走 JMAP 对象）。

邮件接口（均要求已登录）：`GET /api/v1/mail/mailboxes`、`GET /api/v1/mail/messages?mailbox=&q=`、
`GET|PATCH|DELETE /api/v1/mail/messages/{id}`、`POST /api/v1/mail/send`（可带 `draft_id` 复用草稿并附 `attachments`）、
`GET /api/v1/mail/attachments/{blobId}?name=&type=`（附件下载）、`POST /api/v1/mail/attachments`（multipart 字段 `file`，单个上限 10 MB，返回 201 与 `blob_id/name/type/size`）、
`POST /api/v1/mail/drafts`、`PUT|DELETE /api/v1/mail/drafts/{id}`（草稿新建/覆盖/删除，返回 `id` 与 `saved_at`）、`POST /api/v1/mail/batch`（批量已读/删除，单次上限 200 封）；
`GET /api/v1/mail/messages?collapse=1`（会话折叠，摘要带 `thread_id`/`thread_count`）、`GET /api/v1/mail/threads/{threadId}`（会话内全部邮件摘要）；
`GET|POST /api/v1/contacts`、`PUT|DELETE /api/v1/contacts/{id}`（通讯录，JMAP Contacts）；
`GET|POST /api/v1/calendar/events`、`PUT|DELETE /api/v1/calendar/events/{id}`（日历事件，JMAP Calendars）。

> 草稿与发信校验：主题不超过 400 字、正文不超过 512 KB、地址不超过 254 字符且不得含换行、地址总数不超过 100、附件最多 10 个；超限返回 400 `INVALID_FIELD`，附件超限返回 413 `FILE_TOO_LARGE`。

安全与稳健性：

- **登录限速**：按账号与来源地址两个维度计连续失败，满 5 次起 30 秒锁定并逐次翻倍（上限 15 分钟），返回 429 与 `Retry-After`。
- **退出即失效**：会话票据带随机序号，退出登录后进入内存注销名单直至自然过期，旧 Cookie 不能复用。
- **同源写入校验**：写请求若带 `Origin` 头且与当前主机不一致，直接 403 `CROSS_ORIGIN`。
- **连接复用**：全部 JMAP 客户端共用一条 HTTP 连接池（空闲 90 秒、单主机 16 条），不再逐请求建连。

> 登录成功后，网关把该会话的邮箱口令暂存在进程内存（`internal/vault`），供后续以用户身份调用 engine 的 JMAP；不落盘、不写日志，退出登录或进程重启即失效。

## 4. 目录

```
cmd/gateway/          Go 入口（HTTP 服务、静态前端、JMAP 反代）
internal/config/      环境变量配置
internal/httpapi/     路由与处理器
internal/jmap/        引擎会话探测、管理侧与用户侧 JMAP 客户端
internal/vault/       会话凭据内存保管箱（不落盘、不写日志）
internal/cloudstore/  第 7 期：超大附件私有存储（本地云盘 / S3-MinIO SigV4）
internal/httpapi/push.go  第 8 期：VAPID / Web Push 加密推送与新邮件轮询
internal/store/pg.go  第 9 期：PostgreSQL JSONB 快照持久化（pgx/v5）
internal/store/tenants.go 第 9 期：多租户存储、用量统计与分租户签名档
internal/httpapi/tenants.go 第 9 期：租户作用域、套餐配额与租户 CRUD API
web/                  白标前端（无构建步骤，原生 ESM；含 PWA manifest / Service Worker / 图标与租户管理台）
docs/BRAND.md         品牌规范：命名、色板、字体、文案语气
docs/ARCHITECTURE.md  组件、端口、数据流、故障域
docs/MIGRATION.md     历史邮件与账号迁移指南
scripts/              运维工具（migrate_imap.py 历史邮件迁移）
deploy/               systemd unit、nginx 反代示例
```

## 5. 许可与合规

- 本仓库自有代码：**AGPL-3.0-only** 开源（许可全文见 `LICENSE`，版权与第三方组件说明见 `NOTICE.md`）。
- 商业授权：如不希望遵守 AGPL-3.0 条款（如闭源私有化、OEM、白标交付），可另行取得商业授权，说明见 `COMMERCIAL-LICENSE.md`。
- 运行时依赖的邮件引擎 Stalwart：**AGPL-3.0 / 商业双许可**（见 `NOTICE.md`）。控制面与其保持独立进程与协议边界，本仓库不包含其源码或二进制；如需集群、SCIM、法务留存等企业能力，须购买 Stalwart Enterprise 许可。
- 本仓库全部代码为自有实现，未引入任何历史项目或上游 UI 资产（署名见 `NOTICE.md`）；品牌与名称使用规则见 `TRADEMARKS.md`，贡献规则见 `CONTRIBUTING.md`。
- 通过公网向用户提供服务时，请按 AGPL-3.0 第 13 条在页面显著位置提供对应源代码获取链接。

## 6. 命名

- 产品名：**Immutera Mail**
- 中文名：**立言邮**（取「立言」——写在纸上的话要能立得住）
- 命名空间：进程 `immutera-mail-gateway` / `immutera-mail-engine`；配置 `/etc/immutera-mail/`；数据 `/var/lib/immutera-mail/`
- 代码与仓库标识统一 `immutera-mail`，代码内不出现上游产品名


## 7. 源码仓库与安全

- 源码仓库：<https://gitee.com/l-zhiyuan/immutera-mail>
- 镜像仓库：<https://gitcode.com/yeah013/immutera-mail>、<https://atomgit.com/yeah013/immutera-mail>
- 安全问题请勿直接公开提交 Issue，先通过私有渠道联系维护者，详见 `SECURITY.md`。
- 仓库不包含生产密钥、令牌、客户数据或测试环境之外的配置文件；部署密钥请使用 CI 密钥变量或服务器本地密钥文件。
