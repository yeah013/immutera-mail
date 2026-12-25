# 版权与第三方组件声明

Copyright (c) 2026 深圳市优思迪科技有限公司.

## 1. 本仓库自有代码

本仓库内由深圳市优思迪科技有限公司开发的代码与文档（包括 `cmd/`、`internal/`、`web/`、`docs/`、`deploy/`、`scripts/` 等）采用 **GNU Affero General Public License v3.0 only（AGPL-3.0-only）** 授权，许可全文见 `LICENSE`。

如不希望遵守 AGPL-3.0 的源代码提供等义务，可另行联系著作权人取得商业授权，详见 `COMMERCIAL-LICENSE.md`。

“立言邮”“Immutera Mail”等名称、Logo 与品牌标识不在 AGPL-3.0 的授权范围内，详见 `TRADEMARKS.md`。

## 2. Stalwart 邮件引擎（独立进程，未包含在本仓库发布包内）

- 项目：Stalwart Mail Server（Rust）
- 许可：**AGPL-3.0（Community）** 或 **商业许可（Enterprise）**，双许可，以官方仓库 LICENSE 为准
- 使用方式：以独立进程运行，通过 JMAP（HTTP）、LMTP、管理 API 与本仓库代码通信；本仓库不包含 Stalwart 源码或二进制，不链接、不修改其源码
- 合规提示：
  1. 若单独部署或分发 Stalwart，应遵守其 AGPL-3.0 或商业许可条款；
  2. 若向他人分发 Stalwart 二进制，在 AGPL-3.0 下须提供对应源码或有效的源码获取方式，并保留其许可与版权声明；
  3. 使用 Stalwart Enterprise 特性（集群、SCIM、法务留存、品牌定制等）须按其商业条款取得授权。

## 3. PostgreSQL / Go 标准库 / 前端

- PostgreSQL：PostgreSQL License（类 BSD），允许商用与闭源分发，保留版权声明即可。
- Go 标准库：BSD-3-Clause，随二进制分发时保留版权声明。
- 前端：本仓库 `web/` 为自研代码，不包含上游 Webmail 资产；字体不内嵌，使用系统字体栈。

## 4. 历史项目

OpenMail（MIT，Copyright (c) 2026 OpenMail Contributors）**未纳入本仓库**，仅在迁移文档中作为数据来源被引用；如需复用其代码，须在该文件保留原始版权与 MIT 文本。

## 5. 网络服务场景下的源码提供

依据 AGPL-3.0 第 13 条，如果通过计算机网络向用户提供本软件服务，应向用户提供对应源代码的有效获取方式。在对外提供服务时，建议在登录页或页脚显著位置放置“Source / 源代码”链接，指向实际部署版本对应的公开代码仓库或源码归档。
