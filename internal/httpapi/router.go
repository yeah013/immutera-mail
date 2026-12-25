// Package httpapi 组装网关路由：健康检查、品牌元信息、登录会话、JMAP 反代、静态前端。
package httpapi

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/archive"
	"gitee.com/l-zhiyuan/immutera-mail/internal/cloudstore"
	"gitee.com/l-zhiyuan/immutera-mail/internal/config"
	"gitee.com/l-zhiyuan/immutera-mail/internal/jmap"
	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
	"gitee.com/l-zhiyuan/immutera-mail/internal/vault"
)

const sessionCookie = "im_session"

// Server 持有路由所需的依赖。
type Server struct {
	cfg      config.Config
	engine   *jmap.Client
	admin    *jmap.Admin
	registry *store.Registry
	creds    *vault.Vault
	limiter  *loginLimiter
	revoked  *revokeSet
	secret   []byte
	webDir   string
	cloud    cloudstore.Store
	cloudMax int64
	cloudTTL time.Duration
	push     *pushService
	// 第 10 期：MFA 登录挑战（短期内存态）与企业 OIDC 提供商
	mfaMu         sync.Mutex
	mfaChallenges map[string]*mfaChallenge
	oidc          *oidcProvider
	// 第 11 期：只读归档库、不可变原文存储与后台采集状态
	archiveRepo       archive.Repository
	archiveRaw        cloudstore.Store
	archiveMu         sync.Mutex
	archiveStateMu    sync.Mutex
	archiveAccounts   map[string]archiveAccountStatus
	archiveLastSync   time.Time
	archiveLastResult string
}

// New 构造 Server；webDir 为白标前端目录。
func New(cfg config.Config, webDir string) *Server {
	secret := []byte(cfg.Secret)
	if len(secret) == 0 {
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			panic("cannot init secret: " + err.Error())
		}
		log.Println("[warn] IM_SECRET 未设置，本次启动随机生成；重启后所有会话失效")
	}
	creds := vault.New()
	limiter := newLoginLimiter()
	revoked := newRevokeSet()
	go func() {
		t := time.NewTicker(10 * time.Minute)
		for range t.C {
			creds.Sweep()
			limiter.Sweep()
			revoked.Sweep()
		}
	}()
	cloudMax := cfg.CloudMaxBytes
	if cloudMax <= 0 {
		cloudMax = 2 << 30
	}
	cloudTTL := time.Duration(cfg.CloudTTLHours) * time.Hour
	if cloudTTL <= 0 {
		cloudTTL = 168 * time.Hour
	}
	var cloud cloudstore.Store
	if strings.EqualFold(cfg.CloudBackend, "s3") {
		if st, err := cloudstore.NewS3(cloudstore.S3Options{
			Endpoint: cfg.S3Endpoint, Region: cfg.S3Region, Bucket: cfg.S3Bucket,
			AccessKey: cfg.S3AccessKey, SecretKey: cfg.S3SecretKey, PathStyle: cfg.S3PathStyle,
		}); err != nil {
			log.Printf("[cloud] S3 配置无效，回退本地云盘: %v", err)
		} else {
			cloud = st
		}
	}
	if cloud == nil {
		dir := cfg.CloudDir
		if strings.TrimSpace(dir) == "" {
			dir = "cloud-data"
		}
		st, _ := cloudstore.NewLocal(dir)
		cloud = st
	}
	archiveDir := strings.TrimSpace(cfg.ArchiveDir)
	if archiveDir == "" {
		archiveDir = "archive-data"
	}
	archiveRaw, _ := cloudstore.NewLocal(archiveDir)
	srv := &Server{
		cfg:             cfg,
		engine:          jmap.New(cfg.EngineURL),
		admin:           jmap.NewAdmin(cfg.EngineURL, cfg.EngineAccount, cfg.EngineUser, cfg.EnginePass),
		registry:        store.NewWithDB(500, cfg.StateFile, cfg.DBURL),
		creds:           creds,
		limiter:         limiter,
		revoked:         revoked,
		secret:          secret,
		webDir:          webDir,
		cloud:           cloud,
		cloudMax:        cloudMax,
		cloudTTL:        cloudTTL,
		push:            newPushService(cfg),
		mfaChallenges:   make(map[string]*mfaChallenge),
		oidc:            newOIDCProvider(cfg),
		archiveRepo:     archive.Open(cfg.DBURL),
		archiveRaw:      archiveRaw,
		archiveAccounts: make(map[string]archiveAccountStatus),
	}
	srv.startWebhookPoller()
	srv.startPushPoller()
	if cfg.ArchiveEnabled {
		srv.startArchivePoller()
	}
	return srv
}

// Flush 等待登记簿已入队的异步持久化快照全部落盘，供网关优雅停机时调用。
func (s *Server) Flush() error {
	if s != nil && s.registry != nil {
		return s.registry.Flush()
	}
	return nil
}

// Handler 返回完整路由。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /api/v1/meta", s.handleMeta)
	mux.HandleFunc("POST /api/v1/session", s.handleLogin)
	mux.HandleFunc("POST /api/v1/session/mfa", s.handleMFAVerify)
	mux.HandleFunc("DELETE /api/v1/session", s.handleLogout)
	mux.HandleFunc("GET /api/v1/session", s.handleSession)
	// 第 10 期：企业 OIDC SSO、个人安全设置与 TLS/MTA-STS 核查
	mux.HandleFunc("GET /api/v1/auth/oidc/config", s.handleOIDCConfig)
	mux.HandleFunc("GET /api/v1/auth/oidc/start", s.handleOIDCStart)
	mux.HandleFunc("GET /api/v1/auth/oidc/callback", s.handleOIDCCallback)
	mux.HandleFunc("GET /.well-known/mta-sts.txt", s.handleMTASTSPolicy)
	mux.Handle("GET /api/v1/security/overview", s.authed(s.handleSecurityOverview))
	mux.Handle("POST /api/v1/security/mfa/setup", s.authed(s.handleMFASetup))
	mux.Handle("POST /api/v1/security/mfa/enable", s.authed(s.handleMFAEnable))
	mux.Handle("POST /api/v1/security/mfa/disable", s.authed(s.handleMFADisable))
	mux.Handle("POST /api/v1/security/client-password/enable", s.authed(s.handleClientPasswordEnable))
	mux.Handle("POST /api/v1/security/client-password/rotate", s.authed(s.handleClientPasswordRotate))
	mux.Handle("POST /api/v1/security/client-password/disable", s.authed(s.handleClientPasswordDisable))
	mux.Handle("GET /api/v1/security/posture", s.authedAdmin(s.handleSecurityPosture))
	// 第 11 期（企业能力第 2 阶段）：邮件归档、eDiscovery 检索导出与留存策略
	mux.Handle("GET /api/v1/archive/status", s.authed(s.handleArchiveStatus))
	mux.Handle("POST /api/v1/archive/sync", s.authed(s.handleArchiveSync))
	mux.Handle("GET /api/v1/archive/search", s.authed(s.handleArchiveSearch))
	mux.Handle("GET /api/v1/archive/export", s.authed(s.handleArchiveExport))
	mux.Handle("GET /api/v1/archive/settings", s.authed(s.handleArchiveSettingsGet))
	mux.Handle("PUT /api/v1/archive/settings", s.authed(s.handleArchiveSettingsSave))
	mux.Handle("GET /api/v1/archive/messages/{id}", s.authed(s.handleArchiveDetail))
	mux.Handle("GET /api/v1/archive/messages/{id}/raw", s.authed(s.handleArchiveRaw))
	mux.Handle("POST /api/v1/archive/messages/{id}/hold", s.authed(s.handleArchiveHold))

	// 第 3 阶段：DLP 外发防泄漏与审批
	mux.Handle("GET /api/v1/dlp", s.authed(s.handleDLPOverview))
	mux.Handle("PUT /api/v1/dlp/policy", s.authed(s.handleDLPPolicySave))
	mux.Handle("POST /api/v1/dlp/approvals/{id}/decide", s.authed(s.handleDLPApprovalDecide))
	mux.Handle("POST /api/v1/dlp/approvals/{id}/cancel", s.authed(s.handleDLPApprovalCancel))
	mux.Handle("GET /api/v1/dlp/approvals/mine", s.authed(s.handleDLPMyApprovals))
	// 第 4 阶段：加密与认证（S/MIME / OpenPGP 密钥托管、签名加密、解密验签）
	mux.Handle("GET /api/v1/crypto", s.authed(s.handleCryptoOverview))
	mux.Handle("GET /api/v1/crypto/me", s.authed(s.handleCryptoMe))
	mux.Handle("PUT /api/v1/crypto/accounts/{address}/smime", s.authed(s.handleCryptoSMIMEPut))
	mux.Handle("POST /api/v1/crypto/accounts/{address}/smime/generate", s.authed(s.handleCryptoSMIMEGenerate))
	mux.Handle("DELETE /api/v1/crypto/accounts/{address}/smime", s.authed(s.handleCryptoSMIMEDelete))
	mux.Handle("PUT /api/v1/crypto/accounts/{address}/pgp", s.authed(s.handleCryptoPGPPut))
	mux.Handle("POST /api/v1/crypto/accounts/{address}/pgp/generate", s.authed(s.handleCryptoPGPGenerate))
	mux.Handle("DELETE /api/v1/crypto/accounts/{address}/pgp", s.authed(s.handleCryptoPGPDelete))
	mux.Handle("PUT /api/v1/crypto/accounts/{address}/preferences", s.authed(s.handleCryptoPreferencesPut))
	mux.Handle("PUT /api/v1/crypto/contacts", s.authed(s.handleCryptoContactPut))
	mux.Handle("DELETE /api/v1/crypto/contacts/{email}", s.authed(s.handleCryptoContactDelete))
	mux.Handle("POST /api/v1/mail/messages/{id}/decrypt", s.authed(s.handleMailDecrypt))
	// 第 7 期：超大附件公开提取下载页（凭提取码访问，无需登录）
	mux.HandleFunc("GET /c/{id}", s.handleCloudPage)
	mux.HandleFunc("POST /c/{id}", s.handleCloudPageDownload)

	// 管理接口：统一要求管理员会话，普通账号仅能访问邮件/通讯录/日历
	mux.Handle("GET /api/v1/domains", s.authedAdmin(s.handleDomainList))
	mux.Handle("POST /api/v1/domains", s.authedAdmin(s.handleDomainCreate))
	mux.Handle("PATCH /api/v1/domains/{name}", s.authedAdmin(s.handleDomainPatch))
	mux.Handle("DELETE /api/v1/domains/{name}", s.authedAdmin(s.handleDomainDelete))
	mux.Handle("POST /api/v1/domains/{name}/verify", s.authedAdmin(s.handleDomainVerify))
	mux.Handle("GET /api/v1/accounts", s.authedAdmin(s.handleAccountList))
	mux.Handle("POST /api/v1/accounts", s.authedAdmin(s.handleAccountCreate))
	mux.Handle("PATCH /api/v1/accounts/{address}", s.authedAdmin(s.handleAccountPatch))
	mux.Handle("DELETE /api/v1/accounts/{address}", s.authedAdmin(s.handleAccountDelete))
	mux.Handle("POST /api/v1/accounts/{address}/offboard", s.authedAdmin(s.handleAccountOffboard))
	mux.Handle("POST /api/v1/accounts/{address}/restore", s.authedAdmin(s.handleAccountRestore))
	mux.Handle("POST /api/v1/accounts/{address}/password", s.authedAdmin(s.handleAccountPasswordReset))
	mux.Handle("POST /api/v1/accounts/{address}/wipe", s.authedAdmin(s.handleAccountWipe))
	mux.Handle("POST /api/v1/accounts/{address}/mfa-reset", s.authedAdmin(s.handleAccountMFAReset))
	mux.Handle("GET /api/v1/accounts/{address}/security", s.authedAdmin(s.handleAccountSecurityDetail))

	// 邮件列表：对接引擎 x:MailingList 对象，分发类地址（all@、dev@ 等）
	mux.Handle("GET /api/v1/mailing-lists", s.authedSuperAdmin(s.handleMailingListList))
	mux.Handle("POST /api/v1/mailing-lists", s.authedSuperAdmin(s.handleMailingListCreate))
	mux.Handle("PUT /api/v1/mailing-lists/{id}", s.authedSuperAdmin(s.handleMailingListUpdate))
	mux.Handle("DELETE /api/v1/mailing-lists/{id}", s.authedSuperAdmin(s.handleMailingListDelete))
	// 共享邮箱：独立引擎账号 + 成员角色矩阵（readonly / reply / send），发送留痕可查
	mux.Handle("GET /api/v1/shared-mailboxes", s.authedAdmin(s.handleSharedMailboxList))
	mux.Handle("POST /api/v1/shared-mailboxes", s.authedAdmin(s.handleSharedMailboxCreate))
	mux.Handle("GET /api/v1/shared-mailboxes/mine", s.authed(s.handleSharedMailboxMine))
	mux.Handle("PATCH /api/v1/shared-mailboxes/{address}", s.authedAdmin(s.handleSharedMailboxPatch))
	mux.Handle("DELETE /api/v1/shared-mailboxes/{address}", s.authedAdmin(s.handleSharedMailboxDelete))
	mux.Handle("GET /api/v1/shared-mailboxes/{address}/audit", s.authed(s.handleSharedMailboxAudit))
	mux.Handle("GET /api/v1/shared-mailboxes/{address}/client-credentials", s.authedAdmin(s.handleSharedMailboxClientCredentials))
	mux.Handle("POST /api/v1/shared-mailboxes/{address}/client-password/rotate", s.authedAdmin(s.handleSharedMailboxRotatePassword))

	// 部门与动态邮件组：账号归属部门，活跃成员自动同步到引擎 MailingList
	mux.Handle("GET /api/v1/departments", s.authedSuperAdmin(s.handleDepartmentList))
	mux.Handle("POST /api/v1/departments", s.authedSuperAdmin(s.handleDepartmentCreate))
	mux.Handle("POST /api/v1/departments/sync", s.authedSuperAdmin(s.handleDepartmentSyncAll))
	mux.Handle("PATCH /api/v1/departments/{name}", s.authedSuperAdmin(s.handleDepartmentPatch))
	mux.Handle("DELETE /api/v1/departments/{name}", s.authedSuperAdmin(s.handleDepartmentDelete))

	// 企业目录同步：CSV 批量导入 + SCIM 2.0 配置与入站端点
	mux.Handle("POST /api/v1/directory/import", s.authedSuperAdmin(s.handleDirectoryImport))
	mux.Handle("GET /api/v1/directory/scim", s.authedSuperAdmin(s.handleDirectorySCIMConfig))
	mux.Handle("PATCH /api/v1/directory/scim", s.authedSuperAdmin(s.handleDirectorySCIMPatch))
	mux.Handle("POST /api/v1/directory/scim/token", s.authedSuperAdmin(s.handleDirectorySCIMTokenCreate))
	mux.Handle("DELETE /api/v1/directory/scim/token", s.authedSuperAdmin(s.handleDirectorySCIMRevoke))
	mux.HandleFunc("GET /scim/v2/ServiceProviderConfig", s.scimAuth(s.handleSCIMServiceProviderConfig))
	mux.HandleFunc("GET /scim/v2/ResourceTypes", s.scimAuth(s.handleSCIMResourceTypes))
	mux.HandleFunc("GET /scim/v2/Schemas", s.scimAuth(s.handleSCIMSchemas))
	mux.HandleFunc("GET /scim/v2/Users", s.scimAuth(s.handleSCIMUserList))
	mux.HandleFunc("POST /scim/v2/Users", s.scimAuth(s.handleSCIMUserCreate))
	mux.HandleFunc("GET /scim/v2/Users/{id}", s.scimAuth(s.handleSCIMUserGet))
	mux.HandleFunc("PUT /scim/v2/Users/{id}", s.scimAuth(s.handleSCIMUserPut))
	mux.HandleFunc("PATCH /scim/v2/Users/{id}", s.scimAuth(s.handleSCIMUserPatch))
	mux.HandleFunc("DELETE /scim/v2/Users/{id}", s.scimAuth(s.handleSCIMUserDelete))
	mux.HandleFunc("GET /scim/v2/Groups", s.scimAuth(s.handleSCIMGroupList))
	mux.HandleFunc("POST /scim/v2/Groups", s.scimAuth(s.handleSCIMGroupCreate))
	mux.HandleFunc("GET /scim/v2/Groups/{id}", s.scimAuth(s.handleSCIMGroupGet))
	mux.HandleFunc("PUT /scim/v2/Groups/{id}", s.scimAuth(s.handleSCIMGroupPut))
	mux.HandleFunc("PATCH /scim/v2/Groups/{id}", s.scimAuth(s.handleSCIMGroupPatch))
	mux.HandleFunc("DELETE /scim/v2/Groups/{id}", s.scimAuth(s.handleSCIMGroupDelete))

	mux.Handle("GET /api/v1/overview", s.authedAdmin(s.handleOverview))
	mux.Handle("GET /api/v1/audit", s.authedAdmin(s.handleAudit))
	mux.Handle("POST /api/v1/sync", s.authedAdmin(s.handleResync))
	mux.Handle("GET /api/v1/tenants", s.authedSuperAdmin(s.handleTenantList))
	mux.Handle("POST /api/v1/tenants", s.authedSuperAdmin(s.handleTenantCreate))
	mux.Handle("GET /api/v1/tenants/{id}", s.authedSuperAdmin(s.handleTenantGet))
	mux.Handle("PATCH /api/v1/tenants/{id}", s.authedSuperAdmin(s.handleTenantPatch))
	mux.Handle("DELETE /api/v1/tenants/{id}", s.authedSuperAdmin(s.handleTenantDelete))

	// 队列投递管理：查看引擎发送队列、重试/取消、暂停/恢复 MTA 投递
	mux.Handle("GET /api/v1/queue", s.authedSuperAdmin(s.handleQueueList))
	mux.Handle("POST /api/v1/queue/pause", s.authedSuperAdmin(s.handleQueuePause))
	mux.Handle("POST /api/v1/queue/resume", s.authedSuperAdmin(s.handleQueueResume))
	mux.Handle("POST /api/v1/queue/{id}/retry", s.authedSuperAdmin(s.handleQueueRetry))
	mux.Handle("DELETE /api/v1/queue/{id}", s.authedSuperAdmin(s.handleQueueCancel))

	// 外发中继：读取/保存引擎 Relay 路由与默认外发策略，测试 SMTP 连接与认证
	mux.Handle("GET /api/v1/relay", s.authedSuperAdmin(s.handleRelayGet))
	mux.Handle("PUT /api/v1/relay", s.authedSuperAdmin(s.handleRelaySave))
	mux.Handle("POST /api/v1/relay/test", s.authedSuperAdmin(s.handleRelayTest))

	// 邮件接口：以当前登录用户的凭据访问引擎，供三栏视图与写信使用
	mux.Handle("GET /api/v1/mail/mailboxes", s.authed(s.handleMailMailboxes))
	mux.Handle("GET /api/v1/mail/messages", s.authed(s.handleMailList))
	mux.Handle("GET /api/v1/mail/threads/{id}", s.authed(s.handleMailThread))
	mux.Handle("GET /api/v1/mail/messages/{id}", s.authed(s.handleMailDetail))
	mux.Handle("PATCH /api/v1/mail/messages/{id}", s.authed(s.handleMailPatch))
	mux.Handle("DELETE /api/v1/mail/messages/{id}", s.authed(s.handleMailDelete))
	mux.Handle("POST /api/v1/mail/send", s.authed(s.handleMailSend))
	mux.Handle("POST /api/v1/mail/batch", s.authed(s.handleMailBatch))
	mux.Handle("GET /api/v1/mail/attachments/{blobId}", s.authed(s.handleMailAttachment))
	mux.Handle("POST /api/v1/mail/attachments", s.authed(s.handleMailUpload))
	mux.Handle("POST /api/v1/mail/drafts", s.authed(s.handleDraftCreate))
	mux.Handle("PUT /api/v1/mail/drafts/{id}", s.authed(s.handleDraftUpdate))
	mux.Handle("DELETE /api/v1/mail/drafts/{id}", s.authed(s.handleDraftDelete))
	// 第 7 期：超大附件、模板/签名、过滤规则/休假自动回复、提交状态与撤回
	mux.Handle("POST /api/v1/cloud/attachments", s.authed(s.handleCloudUpload))
	mux.Handle("GET /api/v1/cloud/attachments", s.authed(s.handleCloudList))
	mux.Handle("DELETE /api/v1/cloud/attachments/{id}", s.authed(s.handleCloudDelete))
	mux.Handle("GET /api/v1/mail/templates", s.authed(s.handleTemplateList))
	mux.Handle("GET /api/v1/mail/signature", s.authed(s.handleSignatureGet))
	mux.Handle("GET /api/v1/mail/filters", s.authed(s.handleFiltersGet))
	mux.Handle("PUT /api/v1/mail/filters", s.authed(s.handleFiltersSave))
	mux.Handle("GET /api/v1/mail/vacation", s.authed(s.handleVacationGet))
	mux.Handle("PUT /api/v1/mail/vacation", s.authed(s.handleVacationSave))
	mux.Handle("GET /api/v1/mail/submissions/{id}", s.authed(s.handleSubmissionGet))
	mux.Handle("POST /api/v1/mail/submissions/{id}/cancel", s.authed(s.handleSubmissionCancel))
	// 第 7 期管理端：模板与强制企业签名档、Webhook 订阅
	mux.Handle("GET /api/v1/templates", s.authed(s.handleTemplateList))
	mux.Handle("POST /api/v1/templates", s.authedAdmin(s.handleTemplateCreate))
	mux.Handle("PUT /api/v1/templates/{id}", s.authedAdmin(s.handleTemplateUpdate))
	mux.Handle("DELETE /api/v1/templates/{id}", s.authedAdmin(s.handleTemplateDelete))
	mux.Handle("GET /api/v1/signature", s.authed(s.handleSignatureGet))
	mux.Handle("PUT /api/v1/signature", s.authedAdmin(s.handleSignatureSave))
	mux.Handle("GET /api/v1/webhooks", s.authedAdmin(s.handleWebhookList))
	mux.Handle("POST /api/v1/webhooks", s.authedAdmin(s.handleWebhookCreate))
	mux.Handle("PUT /api/v1/webhooks/{id}", s.authedAdmin(s.handleWebhookUpdate))
	mux.Handle("DELETE /api/v1/webhooks/{id}", s.authedAdmin(s.handleWebhookDelete))
	mux.Handle("POST /api/v1/webhooks/{id}/test", s.authedAdmin(s.handleWebhookTest))
	// 第 8 期：移动端 PWA 新邮件 Web Push
	mux.Handle("GET /api/v1/push/config", s.authed(s.handlePushConfig))
	mux.Handle("POST /api/v1/push/subscribe", s.authed(s.handlePushSubscribe))
	mux.Handle("POST /api/v1/push/unsubscribe", s.authed(s.handlePushUnsubscribe))
	mux.Handle("POST /api/v1/push/test", s.authed(s.handlePushTest))

	// 通讯录与日历：走引擎 JMAP Contacts / Calendars，与 CardDAV / CalDAV 数据一致
	mux.Handle("GET /api/v1/contacts", s.authed(s.handleContactList))
	mux.Handle("POST /api/v1/contacts", s.authed(s.handleContactCreate))
	mux.Handle("PUT /api/v1/contacts/{id}", s.authed(s.handleContactUpdate))
	mux.Handle("DELETE /api/v1/contacts/{id}", s.authed(s.handleContactDelete))
	mux.Handle("GET /api/v1/calendar/events", s.authed(s.handleCalendarList))
	mux.Handle("POST /api/v1/calendar/events", s.authed(s.handleCalendarCreate))
	mux.Handle("PUT /api/v1/calendar/events/{id}", s.authed(s.handleCalendarUpdate))
	mux.Handle("DELETE /api/v1/calendar/events/{id}", s.authed(s.handleCalendarDelete))

	// 引擎 JMAP 端点反代：前端只认网关一个源，避免 CORS 与混合内容；
	// 反代前校验网关会话或 Basic 认证账号状态，避免被停用账号绕过网关封锁。
	if s.cfg.EngineURL != "" {
		proxy := s.jmapProxy()
		mux.Handle("/jmap/", proxy)
		mux.Handle("/.well-known/jmap", proxy)
	}

	mux.Handle("/", s.static())
	return logRequests(securityHeaders(s.enforceHTTPS(sameOriginWrites(s.demoReadOnly(mux)))))
}

// ---------- 健康与元信息 ----------

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ok, latency := s.engine.Reachable(r.Context())
	status := "ok"
	code := http.StatusOK
	if !ok {
		status = "degraded"
		code = http.StatusServiceUnavailable
	}
	writeJSON(w, code, map[string]any{
		"status":  status,
		"version": s.cfg.Version,
		"engine": map[string]any{
			"reachable":  ok,
			"latency_ms": latency.Milliseconds(),
		},
	})
}

func (s *Server) handleMeta(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{
		"product": "Immutera Mail",
		"brand":   s.cfg.Brand,
		"version": s.cfg.Version,
		"engine":  s.cfg.EngineURL != "",
	}
	if s.cfg.DemoMode {
		out["demo"] = true
		out["demo_login"] = map[string]string{
			"address":  s.cfg.DemoUser,
			"password": s.cfg.DemoPass,
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// ---------- 会话 ----------

type loginReq struct {
	Address  string `json:"address"`
	Password string `json:"password"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var in loginReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_JSON", "请求体解析失败")
		return
	}
	in.Address = strings.TrimSpace(strings.ToLower(in.Address))
	if in.Address == "" || in.Password == "" {
		writeErr(w, http.StatusBadRequest, "MISSING_FIELD", "请填写邮箱地址与密码")
		return
	}
	if !strings.Contains(in.Address, "@") {
		writeErr(w, http.StatusBadRequest, "BAD_ADDRESS", "请填写完整邮箱地址")
		return
	}

	// 只按来源 IP 与「IP+账号」组合计数，避免攻击者从任意 IP 失败登录即可锁定受害者账号。
	keys := []string{"ip:" + clientIP(r), "pair:" + clientIP(r) + "|" + strings.ToLower(strings.TrimSpace(in.Address))}
	if left, blocked := s.limiter.Blocked(keys...); blocked {
		w.Header().Set("Retry-After", strconv.Itoa(RetryAfterSeconds(left)))
		writeErr(w, http.StatusTooManyRequests, "TOO_MANY_ATTEMPTS", "登录尝试过于频繁，请稍后再试")
		return
	}

	// 公开演示模式：只接受固定演示凭据，签发带 demo 标记的只读会话；
	// 真实管理员密码不会被弱口令替代，也不会因为演示登录进入真实后台。
	if s.cfg.DemoMode {
		demoUser := strings.ToLower(strings.TrimSpace(s.cfg.DemoUser))
		if in.Address == demoUser && in.Password == s.cfg.DemoPass {
			s.limiter.Reset(keys...)
			s.issueDemoSession(w, r, in.Address)
			return
		}
		s.limiter.Fail(keys...)
		writeErr(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "演示模式仅支持使用页面预填的演示账号登录")
		return
	}

	engineSecret, _, ok, err := s.verifyMainPassword(r.Context(), in.Address, in.Password)
	if err != nil {
		if errors.Is(err, jmap.ErrUnreachable) {
			log.Printf("[login] 引擎不可达: %v", err)
			writeErr(w, http.StatusServiceUnavailable, "ENGINE_UNAVAILABLE", "邮件引擎暂不可用，请稍后重试")
			return
		}
		log.Printf("[login] 凭据校验失败: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "登录校验失败")
		return
	}
	if !ok {
		// 不区分"账号不存在"与"密码错误"，避免枚举账号
		s.limiter.Fail(keys...)
		writeErr(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "邮箱或密码不正确")
		return
	}
	if !s.tenantActive(in.Address) {
		writeErr(w, http.StatusForbidden, "TENANT_SUSPENDED", "所属组织已停用，请联系平台管理员")
		return
	}
	if acct, exists := s.registry.GetAccount(in.Address); exists && acct.Disabled {
		writeErr(w, http.StatusForbidden, "ACCOUNT_DISABLED", "邮箱账号已停用，请联系管理员")
		return
	}

	// 第二步验证：启用了 TOTP 的账号先签发短期挑战，不发放网页会话
	if sec, has := s.registry.GetAccountSecurity(in.Address); has && sec.MFAEnabled {
		id, err := s.newMFAChallenge(in.Address, engineSecret, "password", keys)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "INTERNAL", "创建二次验证挑战失败")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"mfa_required": true, "challenge_id": id,
			"expires_in": int(mfaChallengeTTL.Seconds()), "address": in.Address,
		})
		return
	}
	sess, status, codeName, msg := s.issueSession(w, r, in.Address, engineSecret, "password", keys)
	if status != 0 {
		writeErr(w, status, codeName, msg)
		return
	}
	out := s.sessionInfo(in.Address)
	out["address"] = in.Address
	out["state"] = sess.State
	out["apiUrl"] = sess.APIURL
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) issueDemoSession(w http.ResponseWriter, r *http.Request, addr string) {
	engineSecret := s.cfg.EnginePass
	sess, err := s.engine.Authenticate(r.Context(), addr, engineSecret)
	if err != nil {
		if errors.Is(err, jmap.ErrUnreachable) {
			log.Printf("[demo] 引擎不可达: %v", err)
			writeErr(w, http.StatusServiceUnavailable, "ENGINE_UNAVAILABLE", "邮件引擎暂不可用，请稍后重试")
			return
		}
		log.Printf("[demo] 演示会话引擎认证失败: %v", err)
		writeErr(w, http.StatusBadGateway, "DEMO_ENGINE_UNAVAILABLE", "演示邮箱暂不可用，请稍后重试")
		return
	}
	token := s.signDemo(addr, 12*time.Hour)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   requestSecure(r),
		MaxAge:   int((12 * time.Hour).Seconds()),
	})
	out := s.sessionInfo(addr)
	out["address"] = addr
	out["state"] = sess.State
	out["apiUrl"] = sess.APIURL
	out["demo"] = true
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		if _, exp, ok := s.verifyRaw(c.Value); ok {
			s.creds.DeleteSession(c.Value)
			s.revoked.Revoke(c.Value, exp)
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "NO_SESSION", "未登录")
		return
	}
	addr, exp, ok := s.verify(c.Value)
	if !ok || time.Now().After(exp) {
		writeErr(w, http.StatusUnauthorized, "SESSION_EXPIRED", "会话已过期")
		return
	}
	if !s.tenantActive(addr) {
		writeErr(w, http.StatusForbidden, "TENANT_SUSPENDED", "所属组织已停用，请联系平台管理员")
		return
	}
	out := s.sessionInfo(addr)
	out["address"] = addr
	out["expiresAt"] = exp.Unix()
	out["demo"] = s.isDemoCookie(r)
	writeJSON(w, http.StatusOK, out)
}

// ---------- 会话签名 ----------

func (s *Server) sign(address string, ttl time.Duration) string {
	now := time.Now()
	exp := now.Add(ttl).Unix()
	iat := now.Unix()
	nonce := make([]byte, 9)
	if _, err := rand.Read(nonce); err != nil {
		panic("cannot init session nonce: " + err.Error())
	}
	payload := address + "|" + strconv.FormatInt(exp, 10) + "|" + strconv.FormatInt(iat, 10) + "|" + base64.RawURLEncoding.EncodeToString(nonce)
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." +
		base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// verify 在签名校验之外再查注销名单与按账号的全端下线时间。
func (s *Server) verify(v string) (string, time.Time, bool) {
	addr, exp, iat, ok := s.verifyRawIat(v)
	if !ok {
		return "", time.Time{}, false
	}
	if s.revoked != nil && !s.revoked.Allowed(v) {
		return "", time.Time{}, false
	}
	if s.registry != nil && !s.registry.SessionAllowed(addr, iat) {
		return "", time.Time{}, false
	}
	return addr, exp, true
}

// verifyRaw 只校验签名与过期时间，不查注销名单（供退出登录时登记注销使用）。
func (s *Server) verifyRaw(v string) (string, time.Time, bool) {
	addr, exp, _, ok := s.verifyRawIat(v)
	return addr, exp, ok
}

func (s *Server) verifyRawIat(v string) (string, time.Time, int64, bool) {
	parts := strings.SplitN(v, ".", 2)
	if len(parts) != 2 {
		return "", time.Time{}, 0, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", time.Time{}, 0, false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", time.Time{}, 0, false
	}
	mac := hmac.New(sha256.New, s.secret)
	mac.Write(payload)
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return "", time.Time{}, 0, false
	}
	f := strings.Split(string(payload), "|")
	if len(f) < 2 {
		return "", time.Time{}, 0, false
	}
	exp, err := strconv.ParseInt(f[1], 10, 64)
	if err != nil {
		return "", time.Time{}, 0, false
	}
	var iat int64
	// 兼容旧格式 地址|过期|随机数：没有签发时间时视作 0（仅受单票据注销约束）。
	if len(f) >= 4 {
		if parsed, err := strconv.ParseInt(f[2], 10, 64); err == nil {
			iat = parsed
		}
	}
	return f[0], time.Unix(exp, 0), iat, true
}

// signDemo 签发带 demo 标记的会话票据；该标记参与 HMAC，客户端无法伪造或篡改。
func (s *Server) signDemo(address string, ttl time.Duration) string {
	now := time.Now()
	exp := now.Add(ttl).Unix()
	iat := now.Unix()
	nonce := make([]byte, 9)
	if _, err := rand.Read(nonce); err != nil {
		panic("cannot init demo nonce: " + err.Error())
	}
	payload := address + "|" + strconv.FormatInt(exp, 10) + "|" + strconv.FormatInt(iat, 10) + "|" +
		base64.RawURLEncoding.EncodeToString(nonce) + "|demo"
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." +
		base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// isDemoCookie 判断请求是否携带有效的演示会话票据。
func (s *Server) isDemoCookie(r *http.Request) bool {
	if r == nil || !s.cfg.DemoMode {
		return false
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return false
	}
	return s.isDemoToken(c.Value)
}

func (s *Server) isDemoToken(v string) bool {
	parts := strings.SplitN(v, ".", 2)
	if len(parts) != 2 {
		return false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, s.secret)
	mac.Write(payload)
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return false
	}
	f := strings.Split(string(payload), "|")
	if len(f) < 5 || f[4] != "demo" {
		return false
	}
	exp, err := strconv.ParseInt(f[1], 10, 64)
	if err != nil || time.Now().After(time.Unix(exp, 0)) {
		return false
	}
	return true
}

// demoReadOnly 是演示会话的服务端硬闸门：任何写方法落到网关或 JMAP 都会 403，绝不写库/发信。
func (s *Server) demoReadOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/api/v1/session" && r.Method == http.MethodDelete {
			next.ServeHTTP(w, r)
			return
		}
		p := r.URL.Path
		if !s.isDemoCookie(r) || !(strings.HasPrefix(p, "/api/") || p == "/jmap" || strings.HasPrefix(p, "/jmap/") || p == "/.well-known/jmap") {
			next.ServeHTTP(w, r)
			return
		}
		writeErr(w, http.StatusForbidden, "DEMO_READONLY", "演示模式仅支持浏览与模拟操作，修改不会保存")
	})
}

// ---------- 反代 ----------

func (s *Server) jmapProxy() http.Handler {
	rp := s.proxy()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if actor, ok := s.actor(r); ok {
			if acct, exists := s.registry.GetAccount(actor); exists && acct.Disabled {
				writeErr(w, http.StatusForbidden, "ACCOUNT_DISABLED", "邮箱账号已停用，请联系管理员")
				return
			}
			if !s.tenantActive(actor) {
				writeErr(w, http.StatusForbidden, "TENANT_SUSPENDED", "所属组织已停用，请联系平台管理员")
				return
			}
			rp.ServeHTTP(w, r)
			return
		}
		user, _, ok := r.BasicAuth()
		if !ok {
			writeErr(w, http.StatusUnauthorized, "NO_SESSION", "未登录或会话已过期")
			return
		}
		addr := strings.ToLower(strings.TrimSpace(user))
		if acct, exists := s.registry.GetAccount(addr); exists {
			if acct.Disabled {
				writeErr(w, http.StatusForbidden, "ACCOUNT_DISABLED", "邮箱账号已停用，请联系管理员")
				return
			}
			if !s.tenantActive(addr) {
				writeErr(w, http.StatusForbidden, "TENANT_SUSPENDED", "所属组织已停用，请联系平台管理员")
				return
			}
			rp.ServeHTTP(w, r)
			return
		}
		if _, shared := s.registry.GetSharedMailbox(addr); shared || s.isAdmin(addr) {
			rp.ServeHTTP(w, r)
			return
		}
		writeErr(w, http.StatusUnauthorized, "NO_SESSION", "未登录或会话已过期")
	})
}

func (s *Server) proxy() http.Handler {
	target, err := url.Parse(s.cfg.EngineURL)
	if err != nil {
		log.Printf("[proxy] 引擎地址非法: %v", err)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeErr(w, http.StatusBadGateway, "BAD_ENGINE_URL", "引擎地址配置错误")
		})
	}
	rp := httputil.NewSingleHostReverseProxy(target)
	rp.ErrorHandler = func(w http.ResponseWriter, r *http.Request, e error) {
		log.Printf("[proxy] %s: %v", r.URL.Path, e)
		writeErr(w, http.StatusBadGateway, "ENGINE_UNAVAILABLE", "邮件引擎暂不可用")
	}
	return rp
}

// ---------- 静态前端 ----------

func (s *Server) static() http.Handler {
	fs := http.FileServer(http.Dir(s.webDir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			writeErr(w, http.StatusNotFound, "NOT_FOUND", "接口不存在")
			return
		}
		p := filepath.Join(s.webDir, filepath.Clean(r.URL.Path))
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			base := filepath.Base(p)
			switch base {
			case "sw.js":
				// Service Worker 必须每次检查更新，且允许控制站点根作用域
				w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
				w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
				w.Header().Set("Service-Worker-Allowed", "/")
			case "manifest.webmanifest":
				w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
				w.Header().Set("Cache-Control", "no-cache")
			default:
				if !s.cfg.DevMode {
					// 仅静态资源带版本查询串时长期缓存；入口 HTML 不允许 immutable，避免 ?utm 等查询串锁死旧页面。
					if r.URL.RawQuery != "" && strings.ToLower(filepath.Ext(base)) != ".html" {
						w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					} else {
						w.Header().Set("Cache-Control", "no-cache")
					}
				}
			}
			fs.ServeHTTP(w, r)
			return
		}
		// SPA 兜底
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, filepath.Join(s.webDir, "index.html"))
	})
}

// ---------- 中间件 ----------

// enforceHTTPS 在配置 IM_FORCE_HTTPS=1 时强制跳转 HTTPS；反向代理通过 X-Forwarded-Proto 识别原始协议。
func (s *Server) enforceHTTPS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.ForceHTTPS && !requestSecure(r) {
			// 本机回环的 /healthz 供 systemd/监控探活走明文，不强制跳转；外部访问仍由反代与网关共同强制 HTTPS。
			if r.URL.Path == "/healthz" && isLoopbackRequest(r) && r.Header.Get("X-Forwarded-For") == "" {
				next.ServeHTTP(w, r)
				return
			}
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				target := "https://" + r.Host + r.URL.RequestURI()
				http.Redirect(w, r, target, http.StatusPermanentRedirect)
				return
			}
			writeErr(w, http.StatusForbidden, "HTTPS_REQUIRED", "请通过 HTTPS 加密连接访问")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy",
			"default-src 'self'; img-src 'self' data:; script-src 'self'; style-src 'self' 'unsafe-inline'; "+
				"connect-src 'self'; font-src 'self'; worker-src 'self'; manifest-src 'self'; frame-ancestors 'self'")
		if requestSecure(r) {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

// sameOriginWrites 拒绝跨站发起的写请求：浏览器若带 Origin 头，其主机必须与本次请求的 Host 一致。
func sameOriginWrites(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// SCIM 由外部目录服务（服务端到服务端）调用，使用 Bearer Token 鉴权，不适用浏览器同源策略。
		if strings.HasPrefix(r.URL.Path, "/scim/") {
			next.ServeHTTP(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if o := r.Header.Get("Origin"); o != "" {
				u, err := url.Parse(o)
				if err != nil || !strings.EqualFold(u.Host, r.Host) {
					writeErr(w, http.StatusForbidden, "CROSS_ORIGIN", "不允许跨站写入请求")
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, codeName, msg string) {
	writeJSON(w, code, map[string]any{"error": msg, "code": codeName})
}
