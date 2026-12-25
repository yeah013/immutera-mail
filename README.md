# Immutera Mail · 立言邮

> **自托管、白标、可私有化的企业邮件系统**：独立邮件引擎 + Go 控制面 + 自研 Webmail，把协议栈交给工业级引擎，把品牌、权限、审计与业务集成握在自己手里。

![立言邮登录页](docs/screenshot-login.png)

**在线演示**：[https://mail.ysdv.cn/](https://mail.ysdv.cn/)（演示账号 `admin@mail.ysdv.cn`，密码 `admin`，登录页已自动预填；演示模式只读，所有修改仅模拟、不会保存）

**演示视频**：[https://yx.ysdv.cn/assets/demo.mp4](https://yx.ysdv.cn/assets/demo.mp4)（2 分 55 秒，无旁白、内置中文字幕，完整走一遍登录 → 收件箱 → 写信 → 后台 → 部署方式）

**产品官网**：[https://yx.ysdv.cn/](https://yx.ysdv.cn/) · **当前版本：v1.10.0** · **开源许可：AGPL-3.0-only** · **运行时：Go 1.23+ / PostgreSQL（可选）/ Stalwart 邮件引擎（独立进程）**

---

## 目录

- [1. 项目定位](#1-项目定位)
- [2. 界面预览](#2-界面预览)
- [3. 架构设计](#3-架构设计)
- [4. 核心能力](#4-核心能力)
- [5. 版本演进](#5-版本演进)
- [6. 快速开始](#6-快速开始)
- [7. 配置参考](#7-配置参考)
- [8. API 与集成](#8-api-与集成)
- [9. 目录结构](#9-目录结构)
- [10. 部署与运维](#10-部署与运维)
- [11. 数据迁移](#11-数据迁移)
- [12. 贡献与安全](#12-贡献与安全)
- [13. 许可与合规](#13-许可与合规)
- [14. 源码仓库](#14-源码仓库)

---

## 1. 项目定位

立言邮（Immutera Mail）面向**政企内网、行业客户、自有品牌邮件服务商**与**希望掌握数据主权的团队**。它不是一套从零重写的 SMTP 服务，而是把成熟的邮件协议栈与自研控制面、Webmail、管理后台清晰分层：

| 层次 | 选型 | 职责 |
|---|---|---|
| 邮件协议引擎 | 独立进程的 Stalwart（Rust） | SMTP / IMAP / POP3 / JMAP / CalDAV / CardDAV / Sieve / ACME / MTA-STS 等协议能力；邮件存储、投递队列、DKIM 签名 |
| 控制面 | Go 单二进制（`cmd/gateway`） | 登录会话、RBAC、多租户、域名/账号/共享邮箱、审计、配额、归档、DLP、加密、Webhook、PWA 推送 |
| Webmail 与管理台 | 原生 ESM + CSS，无前端构建步骤 | 白标登录页、三栏邮件、写信抽屉、通讯录、日历、管理台、移动端单栏与 PWA |
| 部署形态 | systemd 双进程，无容器依赖 | 单机可审计、可离线机房部署；Nginx 终止 TLS，网关仅监听 `127.0.0.1` |

**设计原则**

- **边界清晰**：控制面不链接、不修改引擎源码，只通过 JMAP / HTTP 管理 API 调用引擎；双方许可与升级节奏相互隔离。
- **品牌自有**：登录页、邮件界面、管理台、邮件模板与统一签名档均可白标；不携带上游 UI 资产。
- **数据可控**：邮件、归档、登记簿、云附件与推送密钥均可落在自有服务器与自有 PostgreSQL。
- **交付克制**：核心功能不依赖 Docker、不依赖外部 SaaS；Webmail 无 Node 构建链，升级只需替换二进制与静态资源。

---

## 2. 界面预览

> 以下截图取自 v1.10.0 界面：部分来自本地 mock 引擎（示例账号 `admin@immutera.example`），部分来自在线演示环境（`admin@mail.ysdv.cn`）；域名、账号、邮件与登录记录均为功能演示数据，不包含真实客户邮件正文或生产密钥。在线演示为只读模拟，修改不会保存。

### 2.1 登录页

左侧品牌叙事区与右侧登录卡片；支持多套配色主题、记住账号、企业 SSO 入口与 MFA 二次验证；底部实时显示邮件引擎连通状态。

![登录页](docs/screenshot-login.png)

### 2.2 邮件三栏视图

收件箱、邮件列表与阅读区同屏呈现：未读/星标/附件/标签标记、会话聚合、全文搜索、批量选择、HTML 正文白名单清洗与附件下载。

![邮件三栏视图](docs/screenshot-mail.png)

### 2.3 写信与投递控制

写信抽屉支持模板、S/MIME 与 OpenPGP 签名/加密模式、普通附件、超大附件中转站、定时发送与 15 秒延迟撤回窗口；停止输入后自动保存草稿。

![写信抽屉](docs/screenshot-compose.png)

### 2.4 移动端与 PWA

宽度 ≤ 760 px 时自动切换为单栏阅读；支持添加到主屏幕、离线应用外壳与新邮件 Web Push 通知，不缓存邮件正文与附件。

<p>
  <img src="docs/screenshot-mail-mobile.png" alt="移动端阅读视图" width="360">
</p>

### 2.5 管理概览

集中查看域名数、账号数、待同步项与引擎状态；登记簿与引擎不一致时可按提示重试同步。

![管理概览](docs/screenshot-overview.png)

### 2.6 域名管理与 DNS 记录

登记域名后自动生成 MX、SPF、DKIM、DMARC、MTA-STS 与 TLS-RPT 记录指引；DKIM 公钥自动从引擎读取，MX 优先级与邮件服务器拆分为独立字段，逐项可复制，兼容 Cloudflare 等域名服务商表单。

![域名管理](docs/screenshot-domains.png)

![DNS 记录抽屉](docs/screenshot-domains-dns.png)

### 2.7 账号管理

账号列表展示别名、部门、容量、外发风控、同步状态与风险标记；支持重置密码、远程擦除、重置 MFA、离职交接与恢复、停用与删除。

![账号管理](docs/screenshot-accounts.png)

### 2.8 安全中心

集中管理 TOTP 二次验证、客户端专用密码、已绑定通知设备、登录记录与异常告警，以及企业 HTTPS / HSTS / MTA-STS / OIDC 合规核查。

![安全中心](docs/screenshot-security.png)

### 2.9 归档与 eDiscovery

旁路归档把邮件原文按只追加方式写入归档目录，支持按发件人、收件人、时间范围、关键词与保留策略检索；管理台提供归档检索、命中统计、原文导出与审计留痕，并与在线权限、租户范围保持一致。

![归档与 eDiscovery](docs/screenshot-archive.png)

---

## 3. 架构设计

### 3.1 进程与数据流

![立言邮架构总览](docs/architecture.png)

上图展示协议入口、控制面、引擎、数据存储与许可边界；下面的文字图给出同一套部署的请求与数据流向。

```
浏览器 / PWA / 客户端
        │  HTTPS (443)
        ▼
   Nginx 反向代理（TLS 终止、HSTS、请求体上限）
        │
        ▼
┌─────────────────────────────────────────────────────────────┐
│ immutera-mail-gateway（Go 控制面，127.0.0.1:18444）          │
│  · 静态 Webmail 与白标资源        · 会话 / MFA / OIDC / RBAC │
│  · 域名 / 账号 / 共享邮箱 / 租户  · 归档 / DLP / 加密 / 审计 │
│  · Webhook / Web Push / 超大附件  · PostgreSQL 登记簿快照    │
└───────────────┬─────────────────────────────┬───────────────┘
                │ JMAP / 管理 API (HTTP)       │ PostgreSQL（可选）
                ▼                             ▼
┌───────────────────────────────┐   ┌───────────────────────────────┐
│ immutera-mail-engine（Stalwart）│   │ immutera_mail_registry（JSONB）│
│ SMTP / IMAP / POP3 / JMAP      │   │ 域名、账号、租户、模板、审计等   │
│ CalDAV / CardDAV / Sieve       │   └───────────────────────────────┘
│ 邮件存储 · 投递队列 · DKIM      │
└───────────────────────────────┘
```

### 3.2 关键设计决策

| 决策 | 结论 | 理由 |
|---|---|---|
| 协议引擎 | 独立进程的 Stalwart（Rust，单二进制） | 协议覆盖完整、成熟度高；引擎侧 schema 稳定，升级不影响控制面接口 |
| 控制面 | Go 单二进制 | 与 Immutera CMS 同栈；静态编译、部署简单；并发处理会话、归档、DLP 与推送轮询 |
| Webmail | 自研原生 ESM / CSS | 可完全白标、不引入前端构建链；静态资源由网关直接托管 |
| 进程边界 | 只通过 JMAP / HTTP 调用 | 控制面不包含引擎源码或二进制；隔离 AGPL 与商业许可边界 |
| 持久化 | JSON 文件 + PostgreSQL JSONB 快照 | 小规模可零依赖运行；配置 `IM_DB_URL` 后自动迁移到 PostgreSQL 并异步合并落盘 |
| 前端安全 | 同源写入校验、会话票据、HTML 白名单清洗 | 降低 CSRF、XSS 与凭据泄漏风险 |

### 3.3 端口与网络

| 组件 | 端口 | 说明 |
|---|---|---|
| Nginx / 入口 | `443`（HTTPS） | 对外唯一入口；TLS 1.2+，建议开启 HSTS |
| Go 网关 | `127.0.0.1:18444` | 只监听回环，由 Nginx 反向代理；健康检查 `GET /healthz` |
| Stalwart JMAP / 管理 API | 通常 `127.0.0.1:8080` | 仅本机访问，由 `IM_ENGINE_URL` 指定 |
| 邮件协议端口 | `25 / 465 / 587 / 143 / 993 / 110 / 995 / 4190` | 按引擎实际配置开放；`4190` 为 ManageSieve |
| PostgreSQL | `5432` | 可选；生产建议只允许本机或内网访问 |

> 公网只需暴露 `443` 与邮件协议端口；管理 API、JMAP 与数据库端口不要直接暴露到公网。

---

## 4. 核心能力

### 4.1 邮件读写与协作

- **三栏 Webmail**：文件夹栏、邮件列表、阅读面板；支持会话线程聚合、全文关键词搜索、按会话折叠与加载更多。
- **邮件操作**：回复、转发、星标、标记未读、移入已删除、批量已读/删除（单次上限 200 封）。
- **安全正文渲染**：HTML 邮件经白名单清洗后展示，只保留有限排版标签与 `http/https/mailto` 链接；外链资源、样式与事件属性一律丢弃。
- **附件**：普通附件单文件 ≤ 10 MB，最多 10 个；下载由网关代理，按当前用户凭据取回并重写响应头。
- **草稿**：停止输入约 1.2 秒自动保存；关闭或取消时先落盘；草稿箱打开可继续编辑，发送后自动移入已发送且不重复留存。
- **超大附件**：超过 10 MB 自动转入私有云盘（本地目录或 S3/MinIO），生成带 6 位提取码与有效期的下载页 `/c/{id}`；提取码只存 HMAC 哈希。
- **模板与统一签名**：管理台维护全局模板与强制企业签名档；经网关发信时由服务端强制追加，客户端无法绕过。
- **Sieve 过滤与休假回复**：可视化规则（发件人/收件人/主题/正文/任意位置）编译为 Sieve 脚本；支持休假自动回复与生效起止时间。
- **定时发送与延迟撤回**：支持指定时间发送或 10/15/30 秒延迟窗口；窗口内可通过 `POST /api/v1/mail/submissions/{id}/cancel` 撤回并退回当日外发额度。
- **通讯录与日历**：与引擎 CardDAV / CalDAV 共用同一份地址簿与日历；联系人可直接写信。
- **移动端与 PWA**：单栏阅读、底部导航、文件夹抽屉、安装到主屏幕、离线应用外壳与 Web Push 新邮件通知；后台每 8 秒轮询，只推送发件人与主题，不推送正文。

### 4.2 管理与投递

- **域名管理**：登记、编辑、删除、重试同步；支持说明、全收地址与域名别名；DNS 记录自动生成，DKIM 公钥自动从引擎读取。
- **账号管理**：开设、编辑、停用、删除、重置密码、重置 MFA、远程擦除；支持多别名、容量配额、单日外发上限与单封收件人上限。
- **离职交接**：冻结登录与外发（保留收信与历史邮件）、创建转发规则给接手人、立即吊销全部网页会话；支持一键恢复。
- **邮件列表与部门动态组**：普通邮件列表支持成员维护；部门与账号归属自动同步为动态邮件组（仅活跃且未转发的账号入组）。
- **共享邮箱**：`sales@`、`support@` 等多人共用邮箱；角色分只读 / 可回复 / 可代发；成员无需共享密码，发信以共享邮箱名义并记录实际操作人（Sender）。
- **共享邮箱客户端接入**：展示 IMAP 993 / SMTP 587 / POP3 995 参数，支持客户端专用密码查看、复制与一键重置。
- **队列管理**：查看排队邮件、收件人状态、重试次数与最近错误；支持立即重试、取消投递、暂停与恢复投递。
- **外发中继**：配置中继主机、端口、SSL/TLS 或 STARTTLS、认证账号与密码；支持真实 SMTP 连接 + AUTH 测试（不发信、不回显已保存密码）。
- **目录同步**：CSV 批量导入账号（支持预演校验、自动建部门、一次性初始密码）与 SCIM 2.0 入站（Users / Groups，Bearer Token 鉴权）。
- **Webhook 联动**：新邮件 JSON POST 到指定 URL，附带 HMAC-SHA256 签名；支持重试与最近 30 条投递记录。
- **超大附件与状态**：云附件列表、删除；发送提交状态查询与撤回。

### 4.3 多租户与权限

- **租户模型**：平台管理员、租户管理员、合规审计员与普通账号分层；域名、账号、共享邮箱、模板、Webhook、审计按租户归属隔离。
- **套餐与配额**：`starter`（1 域名 / 5 账号 / 10 GiB）、`business`（5 / 50 / 100 GiB）、`enterprise`（不限）；超限返回配额错误。
- **租户生命周期**：创建租户时可同时登记主域名并创建租户管理员；停用租户立即吊销该租户全部会话并阻止登录与新建资源；仍有资源时禁止删除。
- **租户管理台**：租户列表与用量、开通向导、编辑配额/套餐/负责人、停用/启用/删除。

### 4.4 企业身份与接入安全

- **OIDC 单点登录**：支持企业 IdP（授权码 + PKCE）；登录页按配置展示 SSO 入口。
- **TOTP 二次验证**：登录密码后要求动态验证码；提供恢复码；管理员可重置账号 MFA。
- **客户端专用密码**：为 IMAP / SMTP / POP3 客户端生成独立密码，避免把网页主密码写入第三方客户端；支持轮换与停用。
- **登录安全**：按 IP 与 IP+账号双维度限速，失败满 5 次触发指数退避锁定；新 IP 登录告警；记录最近登录与设备信息。
- **设备与远程擦除**：查看已绑定通知设备；管理员可远程擦除账号设备缓存并吊销全部会话。
- **传输与域名安全**：强制 HTTPS、HSTS、TLS 1.2+；MTA-STS 策略端点与 TLS-RPT 核查；安全中心展示核查结论。
- **凭据保护**：引擎管理员凭据只通过环境变量注入；会话邮箱口令暂存进程内存（`internal/vault`），不落盘、不写日志，退出或重启即失效。
- **Web 安全**：会话 Cookie 同源策略、写请求 Origin 校验（不一致返回 403）、安全响应头、附件下载类型限制、SSRF / 路径校验与 fail-closed 校验。

### 4.5 合规与数据保护

- **只读归档与 eDiscovery**：后台旁路采集普通账号、共享邮箱与内置管理员邮件（跳过草稿，删除邮件仍留存）；PostgreSQL 元数据与全文索引 + SHA-256 内容寻址原始 EML 只追加存储。
- **检索与导出**：按关键词、账号、方向、日期、附件等条件跨邮箱检索；支持原文下载与 CSV / MBOX / JSON 导出；合规审计员只读角色。
- **留存与法务保留**：按留存年限自动清理过期且未设法务保留的记录；支持单封与全局法务保留。
- **DLP 外发防护**：内置身份证号、银行卡号、合同金额、源代码片段等预置规则；支持关键词 / 正则 / 附件类型规则，以及放行、阻断、脱敏、转审批等动作；审批流覆盖申请、审批、取消。
- **S/MIME 与 OpenPGP**：支持证书/公钥登记、生成密钥、按账号配置默认模式；发信支持签名、加密、签名并加密；收信/阅读支持解密与验签结果展示。
- **操作留痕**：域名、账号、离职交接、恢复、共享邮箱、租户、DLP、归档等管理动作写入审计记录；支持按租户隔离与管理员查看。

### 4.6 开放集成

- **REST API**：`/api/v1/*` 覆盖会话、邮件、联系人、日历、管理、归档、DLP、加密、Webhook 与推送。
- **SCIM 2.0**：`/scim/v2/*` 标准端点，支持 ServiceProviderConfig、ResourceTypes、Schemas、Users 与 Groups。
- **JMAP 反代**：`/jmap/` 与 `/.well-known/jmap` 由网关校验会话或 Basic 认证后转发到引擎。
- **标准协议客户端**：IMAP / SMTP / POP3 / CalDAV / CardDAV / ManageSieve 由引擎直接提供。
- **Webhook**：新邮件事件推送，支持 HMAC 签名与投递记录查询。

---

## 5. 版本演进

| 版本 | 主要能力 |
|---|---|
| **v0.5.0** | 仓库骨架、白标登录与壳、三栏 Webmail、JMAP 读写、草稿与附件、基础管理台 |
| **v0.7.0** | 会话线程、通讯录、日历、IMAP 历史邮件迁移工具 |
| **v0.8.x** | 发送队列管理、外发中继、DNS 记录抽屉、登记簿持久化 |
| **v0.9.0** | 引擎 schema 适配、多域与别名、邮件列表、离职交接、外发风控、全端下线 |
| **v1.0.0** | 共享邮箱委派、部门动态邮件组、操作留痕 |
| **v1.1.1** | 共享邮箱客户端接入、独立风控、CSV 目录同步、SCIM 2.0、管理面权限加固 |
| **v1.2.0** | 超大附件中转站、模板与强制签名、Sieve 过滤/休假回复、定时与撤回发送、Webhook |
| **v1.3.0** | 移动端 PWA、离线应用外壳、Web Push 新邮件通知、单栏 Webmail |
| **v1.4.0** | PostgreSQL JSONB 登记簿、多租户 SaaS、套餐配额与租户管理台 |
| **v1.5.0** | OIDC SSO、TOTP、客户端专用密码、登录告警、远程擦除、TLS / MTA-STS 核查 |
| **v1.6.0** | 企业邮件归档、eDiscovery、审计员角色、法务保留与到期清理 |
| **v1.7.0** | DLP 外发防护与审批、Gitee Go 自动部署流水线 |
| **v1.8.0** | S/MIME 与 OpenPGP 端到端加密、签名/加密外发、解密/验签与前端管理 |
| **v1.9.0–v1.10.0** | 安全审查高危项修复（租户越权、JMAP 鉴权、SSRF、PKCE、fail-closed 等）、登记簿持久化异步化与优雅停机、侧栏分组折叠、邮箱设置页、阅读区铺满、DKIM 自动读取、MX 字段拆分、部署缺陷修复 |

> 当前版本 v1.10.0 已包含上述全部能力；生产部署与接口路径以本仓库源码为准。

---

## 6. 快速开始

### 6.1 前置条件

- Linux x86_64 或 arm64（Windows / macOS 可用于本地开发）
- Go **1.23+**
- 独立部署的 Stalwart 邮件引擎（本仓库不包含其源码与二进制，部署与许可见 `NOTICE.md` 与引擎官方文档）
- PostgreSQL 15+（推荐；不配置时登记簿回退 JSON 文件，归档使用内存仓库，仅适合试用）
- Nginx 或同类反向代理 + 有效 TLS 证书（生产必需；Web Push 与 Service Worker 要求 HTTPS）

### 6.2 拉取与构建

```bash
git clone https://gitee.com/l-zhiyuan/immutera-mail.git
cd immutera-mail

go mod download
go build -trimpath -ldflags "-s -w" -o bin/immutera-mail-gateway ./cmd/gateway
```

运行测试与静态检查：

```bash
go vet ./...
go test ./...
```

### 6.3 本地运行

先按引擎官方文档启动 Stalwart，并准备一个引擎管理员账号（用于管理侧 JMAP 对象调用）。随后：

```bash
cp .env.example .env
# 按第 7 节填写 .env；至少设置 IM_SECRET、IM_ENGINE_URL、IM_ENGINE_ACCOUNT、
# IM_ENGINE_USER、IM_ENGINE_PASS、IM_DB_URL

set -a
. ./.env
set +a

go run ./cmd/gateway
```

打开 `http://127.0.0.1:18444`，使用引擎管理员邮箱与密码登录后：

1. 在「邮箱管理 → 域名」登记客户域名，点击「记录」获取 MX / SPF / DKIM / DMARC / MTA-STS 配置；
2. 在 DNS 服务商完成记录配置并等待生效；
3. 在「账号」页开设邮箱账号，分配容量、别名与外发限额；
4. 返回 Webmail 登录新账号，开始收发邮件。

健康检查：

```bash
curl -fsS http://127.0.0.1:18444/healthz
# {"engine":{"latency_ms":0,"reachable":true},"status":"ok","version":"1.10.0"}
```

### 6.4 systemd 部署

仓库提供 `deploy/systemd/immutera-mail-gateway.service` 与 `deploy/nginx/immutera-mail.conf` 模板。典型目录：

```
/opt/immutera-mail/
  bin/immutera-mail-gateway
  web/
/etc/immutera-mail/gateway.env        # 0640 root:immutera
/var/lib/immutera-mail/               # registry.json、cloud、archive、vapid-keys.json
```

```bash
sudo useradd --system --home /var/lib/immutera-mail --shell /usr/sbin/nologin immutera
sudo install -d -o immutera -g immutera -m 0750 /var/lib/immutera-mail /opt/immutera-mail/web
sudo install -m 0640 -g immutera .env /etc/immutera-mail/gateway.env
sudo cp deploy/systemd/immutera-mail-gateway.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now immutera-mail-gateway
sudo systemctl status immutera-mail-gateway --no-pager
```

Nginx 部署要点：

- 将 `deploy/nginx/immutera-mail.conf` 中的 `server_name` 与证书路径替换为实际值；
- 如需启用超大附件（单文件最大 2 GiB），将 `client_max_body_size` 调整为 `2g`，并增加 `proxy_request_buffering off;` 与足够的 `proxy_read_timeout` / `proxy_send_timeout`；
- 确保反向代理传递 `Host`、`X-Real-IP`、`X-Forwarded-For`、`X-Forwarded-Proto`；
- 网关的 `IM_PUBLIC_URL` 设置为对外 HTTPS 地址（如 `https://mail.example.com`），用于生成云附件下载链接与 MTA-STS 信息；
- 开启强制 HTTPS 时设置 `IM_FORCE_HTTPS=1`，并确认代理已正确传递 `X-Forwarded-Proto`，避免重定向循环。

---

## 7. 配置参考

全部配置来自环境变量；生产建议放在权限 `0640` 的 `/etc/immutera-mail/gateway.env`，由 systemd 的 `EnvironmentFile` 加载。完整定义见 `internal/config/config.go` 与 `.env.example`。

### 7.1 基础与引擎

| 变量 | 默认值 | 说明 |
|---|---|---|
| `IM_LISTEN` | `127.0.0.1:18444` | 网关监听地址 |
| `IM_WEB_DIR` | 可执行文件上级 `web/` | 静态前端目录 |
| `IM_BRAND` | `immutera` | 品牌标识 |
| `IM_VERSION` | `1.10.0` | 版本号，显示在登录页与健康检查 |
| `IM_SECRET` | 随机生成 | 会话签名密钥；生产必须固定，建议 `openssl rand -hex 32` |
| `IM_DEV` | `false` | 开发模式：放宽静态资源缓存 |
| `IM_ENGINE_URL` | 空 | 引擎根地址，如 `http://127.0.0.1:8080` |
| `IM_ENGINE_ACCOUNT` | 空 | 管理侧 JMAP 对象所属 accountId |
| `IM_ENGINE_USER` / `IM_ENGINE_PASS` | 空 | 引擎管理员凭据（仅环境变量注入，禁止提交仓库） |
| `IM_PUBLIC_URL` | 按请求推断 | 对外访问基地址，用于云附件链接与 MTA-STS |
| `IM_FORCE_HTTPS` | `false` | 强制 HTTPS 跳转 |

### 7.2 持久化与目录

| 变量 | 默认值 | 说明 |
|---|---|---|
| `IM_STATE_FILE` | `/var/lib/immutera-mail/registry.json` | 登记簿 JSON 文件；数据库不可用时回退至此 |
| `IM_DB_URL` | 空 | PostgreSQL 连接串；启用后登记簿以 JSONB 快照存储，归档使用 PostgreSQL |
| `IM_CLOUD_BACKEND` | `local` | 超大附件后端：`local` 或 `s3` |
| `IM_CLOUD_DIR` | `/var/lib/immutera-mail/cloud` | 本地云盘目录 |
| `IM_CLOUD_MAX_BYTES` | `2147483648`（2 GiB） | 单个超大附件上限 |
| `IM_CLOUD_TTL_HOURS` | `168`（7 天） | 提取链接有效期 |
| `IM_S3_ENDPOINT` / `IM_S3_REGION` / `IM_S3_BUCKET` | 空 / `us-east-1` / 空 | S3 / MinIO 配置 |
| `IM_S3_ACCESS_KEY` / `IM_S3_SECRET_KEY` / `IM_S3_PATH_STYLE` | 空 / 空 / `true` | S3 凭据与路径风格 |

### 7.3 身份安全与推送

| 变量 | 默认值 | 说明 |
|---|---|---|
| `IM_OIDC_ISSUER` / `IM_OIDC_CLIENT_ID` / `IM_OIDC_CLIENT_SECRET` | 空 | 企业 OIDC 单点登录 |
| `IM_OIDC_REDIRECT_URL` / `IM_OIDC_SCOPES` / `IM_OIDC_LABEL` | 空 / `openid email profile` / `企业 SSO 登录` | OIDC 回调与展示 |
| `IM_MTA_STS_MODE` / `IM_MTA_STS_MX` / `IM_MTA_STS_MAX_AGE` | `testing` / 空 / `86400` | MTA-STS 策略 |
| `IM_VAPID_PUBLIC_KEY` / `IM_VAPID_PRIVATE_KEY` | 自动生成 | Web Push VAPID 密钥；未配置时写入 `IM_VAPID_KEY_FILE`（权限 0600） |
| `IM_VAPID_SUBJECT` | `mailto:noreply@ysdv.cn` | VAPID 联系地址，建议改为自有地址 |
| `IM_VAPID_KEY_FILE` | `<StateFile>.vapid.json` | VAPID 密钥文件路径 |
| `IM_PUSH_POLL_SECONDS` | `8` | 新邮件推送轮询间隔 |
| `IM_PUSH_ALLOW_INSECURE` | `false` | 仅本机 HTTP 冒烟测试；生产保持关闭 |

### 7.4 归档

| 变量 | 默认值 | 说明 |
|---|---|---|
| `IM_ARCHIVE_ENABLED` | `true` | 是否启用旁路归档 |
| `IM_ARCHIVE_DIR` | `/var/lib/immutera-mail/archive` | 原始 EML 只追加存储目录 |
| `IM_ARCHIVE_POLL_SECONDS` | `20` | 归档采集轮询间隔 |
| `IM_ARCHIVE_RETENTION_YEARS` | `5` | 默认留存年限 |
| `IM_ARCHIVE_MAX_MESSAGE_BYTES` | `67108864`（64 MiB） | 单封归档上限 |

> 生产建议配置 `IM_DB_URL` 以启用 PostgreSQL 归档；未配置时归档使用内存实现，重启后数据不保留，仅适合本地验证。

---

## 8. API 与集成

### 8.1 通用约定

- 除 `/healthz`、`/api/v1/meta`、登录与 OIDC 入口外，`/api/v1/*` 与 `/scim/v2/*` 均需要认证；
- Web 登录使用 HttpOnly 会话 Cookie；写请求需通过同源 Origin 校验；
- 错误响应统一为：

```json
{ "error": "可直接展示的中文错误说明", "code": "ERROR_CODE" }
```

- 常见错误码：`BAD_JSON`、`INVALID_FIELD`、`UNAUTHENTICATED`、`FORBIDDEN`、`CROSS_ORIGIN`、`TOO_MANY_ATTEMPTS`、`ENGINE_UNAVAILABLE`、`FILE_TOO_LARGE`、`DAILY_SEND_LIMIT`、`SHARED_READONLY`、`SHARED_REPLY_ONLY`、`TENANT_FORBIDDEN`、`TENANT_QUOTA`、`TENANT_SUSPENDED`、`TENANT_IN_USE`。

### 8.2 接口分组

| 分组 | 代表端点 | 说明 |
|---|---|---|
| 健康与会话 | `GET /healthz`、`GET /api/v1/meta`、`POST /api/v1/session`、`POST /api/v1/session/mfa`、`DELETE /api/v1/session` | 登录、MFA、退出、引擎状态 |
| 邮件 | `GET /api/v1/mail/mailboxes`、`GET /api/v1/mail/messages`、`GET /api/v1/mail/messages/{id}`、`POST /api/v1/mail/send`、`POST /api/v1/mail/drafts`、`POST /api/v1/mail/batch` | 文件夹、列表、详情、发信、草稿、批量操作 |
| 附件 | `POST /api/v1/mail/attachments`、`GET /api/v1/mail/attachments/{blobId}`、`POST /api/v1/cloud/attachments`、`GET /c/{id}` | 普通附件与超大附件 |
| 邮件设置 | `GET /api/v1/mail/templates`、`GET /api/v1/mail/signature`、`GET\|PUT /api/v1/mail/filters`、`GET\|PUT /api/v1/mail/vacation` | 模板、签名、Sieve、休假回复 |
| 通讯录与日历 | `GET\|POST /api/v1/contacts`、`GET\|POST /api/v1/calendar/events` | 联系人、日程 |
| 域名与账号 | `GET\|POST /api/v1/domains`、`POST /api/v1/domains/{name}/verify`、`GET\|POST /api/v1/accounts`、`POST /api/v1/accounts/{address}/offboard`、`POST /api/v1/accounts/{address}/restore` | 域名、DNS、账号与离职交接 |
| 组织与共享 | `/api/v1/shared-mailboxes`、`/api/v1/departments`、`/api/v1/mailing-lists`、`/api/v1/directory/*`、`/scim/v2/*` | 共享邮箱、部门、邮件列表、目录同步 |
| 投递与集成 | `/api/v1/queue`、`/api/v1/relay`、`/api/v1/webhooks`、`/api/v1/push/*` | 队列、中继、Webhook、Web Push |
| 租户与审计 | `/api/v1/tenants`、`/api/v1/overview`、`/api/v1/audit` | 多租户、概览、操作留痕 |
| 安全与合规 | `/api/v1/security/*`、`/api/v1/archive/*`、`/api/v1/dlp/*`、`/api/v1/crypto/*` | 身份安全、归档、DLP、S/MIME 与 OpenPGP |

> 完整路由定义见 `internal/httpapi/router.go`；前端调用示例见 `web/assets/*.js`。

### 8.3 Webhook 签名验证

网关向订阅 URL 发送 `POST` JSON，并附带：

- `X-Immutera-Event`：事件类型（如新邮件）
- `X-Immutera-Delivery`：投递 ID
- `X-Immutera-Timestamp`：Unix 时间戳
- `X-Immutera-Signature: sha256=<hex>`：`HMAC_SHA256(secret, timestamp + "." + rawBody)`

接收方应先验证签名与时间戳窗口，再处理正文。

---

## 9. 目录结构

```
cmd/gateway/              Go 网关入口、静态资源托管与 JMAP 反代
internal/config/          环境变量配置
internal/httpapi/         路由、会话、邮件、管理、安全、归档、DLP、加密与推送处理器
internal/jmap/            引擎会话探测、管理侧与用户侧 JMAP 客户端
internal/vault/           会话邮箱口令内存保管箱（不落盘、不写日志）
internal/store/           登记簿、PostgreSQL JSONB 快照、租户、DLP 与加密存储
internal/archive/         只读归档、eDiscovery（PostgreSQL / 内存实现）
internal/mailcrypto/      S/MIME 与 OpenPGP 签名、加密、解密与验签
internal/cloudstore/      超大附件私有存储（本地 / S3-MinIO SigV4）
internal/validate/        输入校验
web/                      白标前端（原生 ESM、CSS、PWA manifest、Service Worker、图标）
docs/                     架构、品牌、迁移指南与界面截图
deploy/                   systemd unit、Nginx 反向代理模板、CI 部署脚本
scripts/                  运维与迁移工具（如 migrate_imap.py）
.workflow/                Gitee Go 部署流水线
LICENSE                   AGPL-3.0-only 许可全文
COMMERCIAL-LICENSE.md     商业授权说明
NOTICE.md                 版权与第三方组件声明
TRADEMARKS.md             品牌与名称使用规则
CONTRIBUTING.md           贡献指南
SECURITY.md               安全披露流程
```

---

## 10. 部署与运维

### 10.1 配置与密钥

- `IM_SECRET` 必须固定并纳入密钥管理；留空会在每次启动时随机生成，导致全部会话失效。
- `IM_ENGINE_PASS`、OIDC Client Secret、S3 密钥、Webhook 签名密钥、归档库连接串均只放在受保护的服务器环境文件或密钥系统中，**不得提交到 Git**。
- 网关会把 Webhook 账号密码等敏感字段加密保存；仍建议限制 `/var/lib/immutera-mail` 与 `gateway.env` 的文件权限。
- 生产建议 `gateway.env` 由 `root:immutera` 持有、权限 `0640`；systemd 使用专用低权限用户 `immutera` 运行。

### 10.2 备份

至少备份以下内容：

| 内容 | 位置 | 方式 |
|---|---|---|
| 登记簿快照 | PostgreSQL `immutera_mail_registry` 或 `registry.json` | `pg_dump` / 文件快照 |
| 归档元数据与索引 | PostgreSQL 归档表 | `pg_dump` |
| 归档原始 EML | `IM_ARCHIVE_DIR` | 目录级备份 |
| 云附件 | `IM_CLOUD_DIR` 或 S3 桶 | 目录备份 / 对象存储版本化 |
| VAPID 密钥 | `IM_VAPID_KEY_FILE` | 权限 0600 备份，丢失会导致已订阅设备推送失效 |
| 邮件数据 | 引擎存储目录与引擎数据库 | 按引擎官方备份方案执行 |

### 10.3 监控与升级

- 存活与依赖检查：`GET /healthz`（返回 503 表示引擎不可达）。
- 服务日志：`journalctl -u immutera-mail-gateway -f`；引擎日志按引擎部署方式查看。
- 升级步骤：备份 → 替换 `bin/immutera-mail-gateway` 与 `web/` → `systemctl restart immutera-mail-gateway` → 验证 `/healthz` 与登录。
- 数据库表结构由网关启动时自动创建/迁移；升级前仍应完成数据库备份。
- 证书与域名：HTTPS 证书过期会影响登录、PWA 与 Web Push；建议启用自动续期并监控到期时间。
- 超大附件与归档会持续占用磁盘，建议对 `/var/lib/immutera-mail` 设置容量告警与清理策略。

### 10.4 推广渠道统计

官网与演示入口支持 `?from=<渠道>` 参数（如 `?from=v2ex`、`?from=juejin`），参数只接受 `^[a-z0-9_-]{1,24}$`：官网会把来源暂存在会话中并透传到“在线演示”链接，登录页在提交登录时把来源带到 `POST /api/v1/session?from=<渠道>`。Nginx 默认 `main` 日志格式的 `$request` 会记录查询串，可用脚本汇总各渠道效果：

```bash
python3 scripts/channel_stats.py /var/log/nginx/access.log
# 需要连同已轮转日志一起统计时，把日志文件按顺序传入即可
python3 scripts/channel_stats.py /var/log/nginx/access.log /var/log/nginx/access.log.1
```

输出每个渠道的页面访问数、登录成功/失败数与登录率，也支持 `--json`。口径说明：官网与在线演示共用同一份默认 access log 且默认格式不含 Host，`GET /?from=` 合并计为页面访问；`POST /api/v1/session?from=` 是更可靠的演示登录转化指标。

---

## 11. 数据迁移

历史邮件与账号迁移参见 `docs/MIGRATION.md`，脚本位于 `scripts/migrate_imap.py`：

- 纯 Python 标准库，读取源 IMAP 邮箱并投递到目标邮箱；
- 支持文件夹角色映射、`--map` 自定义映射、`--dry-run` 预演与 `--limit` 限制；
- 支持按 UID 断点续传，适合大批量分批迁移；
- 通讯录与日历通过 CardDAV / CalDAV 客户端同步，与 Webmail 共用同一份数据；
- 管理员先在「账号」页开通目标邮箱并完成 DNS 配置，再运行迁移脚本。

---

## 12. 贡献与安全

- 提交代码前请阅读 `CONTRIBUTING.md`，并确保 `go vet ./...` 与 `go test ./...` 通过；
- 前端位于 `web/`，为原生 ESM 与 CSS，无需构建步骤；修改后请手动验证桌面端、移动端与 PWA 离线行为；
- 请勿在 Issue、PR、测试数据或截图中放入真实邮箱密码、生产 IP、客户邮件正文、密钥或令牌；
- 安全问题请勿公开提交 Issue，先按 `SECURITY.md` 的私有渠道联系维护者，并附上复现步骤与影响范围；
- 提交前请确认未引入不兼容许可的第三方代码或资产，第三方组件需同步更新 `NOTICE.md`。

---

## 13. 许可与合规

本项目已采用 **AGPL-3.0-only** 开源，许可与商业授权文档均已落盘：

- **自有代码**：`cmd/`、`internal/`、`web/`、`docs/`、`deploy/`、`scripts/` 等由深圳市优思迪科技有限公司开发的代码与文档，采用 **GNU Affero General Public License v3.0 only（AGPL-3.0-only）**，全文见 `LICENSE`。
- **商业授权**：如不希望遵守 AGPL-3.0（包括闭源私有化、OEM、白标交付或不愿向网络用户提供对应源代码），可另行取得商业授权，详见 `COMMERCIAL-LICENSE.md`；商业授权以双方签署的书面合同为准。
- **Stalwart 邮件引擎**：作为独立进程运行，采用 **AGPL-3.0（Community）或商业许可（Enterprise）** 双许可；本仓库不包含、不链接、不修改其源码或二进制。部署或分发引擎时请遵守其许可；如需集群、法务留存等企业能力，须取得 Stalwart 商业许可。
- **品牌与标识**：“立言邮”“Immutera Mail”等名称、Logo 与品牌标识不在 AGPL-3.0 授权范围内，使用规则见 `TRADEMARKS.md`。
- **网络服务义务**：通过公网或内网向用户提供修改后的版本时，请按 AGPL-3.0 第 13 条在页面显著位置提供对应源代码获取链接；分发时请保留版权、许可与 `NOTICE.md` 声明。
- **第三方组件**：Go 依赖与前端实现均为自有或按兼容许可使用，详细署名与边界见 `NOTICE.md`。

---

## 14. 源码仓库

| 平台 | 地址 |
|---|---|
| 在线演示 | <https://mail.ysdv.cn/>（只读模拟，账号密码已预填） |
| 产品官网 | <https://yx.ysdv.cn/> |
| Gitee（主仓库，公开） | <https://gitee.com/l-zhiyuan/immutera-mail> |
| GitHub（当前为私有仓库） | <https://github.com/yeah013/immutera-mail> |
| GitCode 镜像 | <https://gitcode.com/yeah013/immutera-mail> |
| AtomGit 镜像 | <https://atomgit.com/yeah013/immutera-mail> |

- 安全问题请勿直接公开提交 Issue，先通过 `SECURITY.md` 的私有渠道联系维护者；
- 仓库不包含生产密钥、令牌、客户数据或生产环境配置文件；部署密钥请使用 CI 密钥变量或服务器本地密钥文件；
- 立言邮 · Immutera Mail —— 写在纸上的话，要立得住。