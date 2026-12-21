// Package store 维护网关自己的登记簿：域名、账号及其在邮件引擎侧的同步状态。
//
// 引擎是权威数据源，但它是独立进程，可能随时不可达。控制面因此保留一份登记簿，
// 记录"本地已创建、引擎侧是否已落地"的差异，供重试与界面展示使用。
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// SyncState 表示本地登记项在引擎侧的落地状态。
type SyncState string

const (
	StatePending SyncState = "pending" // 已登记，待同步
	StateSynced  SyncState = "synced"  // 引擎侧已确认
	StateFailed  SyncState = "failed"  // 同步失败，等待重试
)

// 登记簿的语义错误，接口层据此映射状态码。
var (
	ErrNotFound      = errors.New("登记项不存在")
	ErrExists        = errors.New("登记项已存在")
	ErrHasAccounts   = errors.New("域名下仍有账号，不能删除")
	ErrDomainMissing = errors.New("账号所属域名不存在")
)

// Tenant 是 SaaS 多租户组织。所有域名、账号及配置均归属某个租户；ID=default 为历史数据与平台默认租户。
type Tenant struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	Slug            string    `json:"slug"`
	Status          string    `json:"status"` // active / suspended
	Plan            string    `json:"plan"`   // starter / business / enterprise
	OwnerEmail      string    `json:"owner_email,omitempty"`
	MaxDomains      int       `json:"max_domains"`       // 0 表示不限
	MaxAccounts     int       `json:"max_accounts"`      // 0 表示不限
	MaxStorageBytes int64     `json:"max_storage_bytes"` // 0 表示不限
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// Domain 是域名登记项。
type Domain struct {
	Name         string    `json:"name"`
	Status       string    `json:"status"` // active / disabled
	TenantID     string    `json:"tenant_id,omitempty"`
	Description  string    `json:"description,omitempty"`
	Aliases      []string  `json:"aliases,omitempty"`   // 域名别名，收信时等价于本域
	CatchAll     string    `json:"catch_all,omitempty"` // 未匹配地址的兜底收件人
	DKIMSelector string    `json:"dkim_selector"`       // 引擎侧使用的选择器，便于展示 DNS 记录
	MXVerified   bool      `json:"mx_verified"`
	State        SyncState `json:"sync_state"`
	LastError    string    `json:"last_error,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Account 是邮箱账号登记项。Address 为唯一键，小写。
type Account struct {
	Address        string    `json:"address"`
	Domain         string    `json:"domain"`
	DisplayName    string    `json:"display_name"`
	QuotaBytes     int64     `json:"quota_bytes"`
	Disabled       bool      `json:"disabled"`
	Aliases        []string  `json:"aliases,omitempty"`          // 额外收件/发件别名
	DailySendLimit int       `json:"daily_send_limit,omitempty"` // 单日外发封数上限，0 为不限
	MaxRecipients  int       `json:"max_recipients,omitempty"`   // 单封收件人上限，0 为默认 100
	ForwardTo      string    `json:"forward_to,omitempty"`       // 离职交接的接手人
	ForwardRuleID  string    `json:"forward_rule_id,omitempty"`  // 引擎侧转发规则 id
	Department     string    `json:"department,omitempty"`       // 所属部门（用于动态邮件组）
	ExternalID     string    `json:"external_id,omitempty"`      // SCIM / 目录源的外部标识
	Role           string    `json:"role,omitempty"`             // admin 表示租户管理员
	State          SyncState `json:"sync_state"`
	LastError      string    `json:"last_error,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// AccountSecurity 保存账号在网关侧的安全设置：密码摘要、引擎侧访问密钥密文、
// 客户端专用密码状态、TOTP 二次验证与恢复码。字段里的密钥均为 AES-GCM 密文或摘要。
type AccountSecurity struct {
	Address               string    `json:"address"`
	PasswordHash          string    `json:"password_hash,omitempty"`
	EngineSecret          string    `json:"engine_secret,omitempty"`
	ClientPasswordEnabled bool      `json:"client_password_enabled,omitempty"`
	ClientPasswordHint    string    `json:"client_password_hint,omitempty"`
	ClientPasswordSetAt   time.Time `json:"client_password_set_at,omitempty"`
	MFAEnabled            bool      `json:"mfa_enabled,omitempty"`
	MFASecret             string    `json:"mfa_secret,omitempty"`
	MFAPendingSecret      string    `json:"mfa_pending_secret,omitempty"`
	MFARecoveryHashes     []string  `json:"mfa_recovery_hashes,omitempty"`
	UpdatedAt             time.Time `json:"updated_at,omitempty"`
}

// LoginEvent 是一次成功登录的安全记录，用于异地/新设备告警与审计追溯。
type LoginEvent struct {
	At        time.Time `json:"at"`
	Address   string    `json:"address"`
	TenantID  string    `json:"tenant_id,omitempty"`
	IP        string    `json:"ip,omitempty"`
	UserAgent string    `json:"user_agent,omitempty"`
	Method    string    `json:"method"` // password / mfa / recovery / oidc
	Anomaly   bool      `json:"anomaly,omitempty"`
	Reason    string    `json:"reason,omitempty"`
}

// SharedMember 是共享邮箱的一名委派成员，Role 为 readonly / reply / send。
type SharedMember struct {
	Address string `json:"address"`
	Role    string `json:"role"`
}

// SharedMailbox 是共享邮箱登记项。它是引擎里的独立账号，密码密文只保存在网关侧，
// 成员通过网关代理访问并按角色获得只读 / 可回复 / 可代发权限。
type SharedMailbox struct {
	Address        string         `json:"address"`
	DisplayName    string         `json:"display_name"`
	TenantID       string         `json:"tenant_id,omitempty"`
	Description    string         `json:"description,omitempty"`
	Secret         string         `json:"secret,omitempty"` // AES-GCM 加密后的引擎密码，API 层绝不返回
	QuotaBytes     int64          `json:"quota_bytes,omitempty"`
	DailySendLimit int            `json:"daily_send_limit,omitempty"` // 共享邮箱单日外发上限，0 为不限
	MaxRecipients  int            `json:"max_recipients,omitempty"`   // 共享邮箱单封收件人上限，0 为默认 100
	Members        []SharedMember `json:"members,omitempty"`
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

// Department 是部门登记项；GroupAddress 非空时对应引擎里由网关托管的动态邮件列表。
type Department struct {
	Name         string    `json:"name"`
	Description  string    `json:"description,omitempty"`
	GroupAddress string    `json:"group_address,omitempty"`
	ExternalID   string    `json:"external_id,omitempty"` // SCIM 组外部标识
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// DirectorySync 是企业目录同步（SCIM 2.0）的配置与最近一次同步摘要。
// 接入令牌只保存 SHA-256 摘要与末四位提示，明文只在生成时返回一次。
type DirectorySync struct {
	Enabled        bool      `json:"enabled"`
	TokenHash      string    `json:"token_hash,omitempty"`
	TokenHint      string    `json:"token_hint,omitempty"`
	DefaultDomain  string    `json:"default_domain,omitempty"`
	LastSyncAt     time.Time `json:"last_sync_at,omitempty"`
	LastSyncTarget string    `json:"last_sync_target,omitempty"`
	LastSyncResult string    `json:"last_sync_result,omitempty"`
	UpdatedAt      time.Time `json:"updated_at,omitempty"`
}

// CloudAttachment 是超大附件中转站的文件元数据。文件本体在私有对象存储/本地云盘，提取码只保存哈希。
type CloudAttachment struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Type      string    `json:"type"`
	Size      int64     `json:"size"`
	Owner     string    `json:"owner"`
	Key       string    `json:"key"`
	CodeHash  string    `json:"code_hash"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
	Downloads int       `json:"downloads"`
}

// MailTemplate 是邮件模板；Owner 为空表示管理员下发的全局模板。
type MailTemplate struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Subject   string    `json:"subject"`
	Body      string    `json:"body"`
	Owner     string    `json:"owner,omitempty"`
	TenantID  string    `json:"tenant_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// SignatureConfig 是统一企业签名档；Enabled 时所有 Webmail 外发邮件自动追加。
type SignatureConfig struct {
	Enabled   bool      `json:"enabled"`
	Text      string    `json:"text"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
}

// SieveRule 是用户侧可视化 Sieve 过滤规则。
type SieveRule struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Enabled   bool   `json:"enabled"`
	Field     string `json:"field"` // from / to / subject / body / any
	Contains  string `json:"contains"`
	MoveTo    string `json:"move_to,omitempty"`
	Label     string `json:"label,omitempty"`
	Star      bool   `json:"star,omitempty"`
	MarkRead  bool   `json:"mark_read,omitempty"`
	ForwardTo string `json:"forward_to,omitempty"`
}

// VacationConfig 是休假自动回复配置，按账号保存。
type VacationConfig struct {
	Enabled   bool      `json:"enabled"`
	Subject   string    `json:"subject,omitempty"`
	TextBody  string    `json:"text_body,omitempty"`
	FromDate  string    `json:"from_date,omitempty"`
	ToDate    string    `json:"to_date,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
}

// WebhookDelivery 是一次 Webhook 投递摘要。
type WebhookDelivery struct {
	ID        string    `json:"id"`
	Event     string    `json:"event"`
	MessageID string    `json:"message_id,omitempty"`
	Subject   string    `json:"subject,omitempty"`
	Status    string    `json:"status"`
	Code      int       `json:"code,omitempty"`
	Error     string    `json:"error,omitempty"`
	At        time.Time `json:"at"`
}

// Webhook 是邮箱新邮件联动订阅。MailboxSecret 是加密后的邮箱密码（共享邮箱为空，轮询时复用共享邮箱密文）。
type Webhook struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Address       string            `json:"address"`
	TenantID      string            `json:"tenant_id,omitempty"`
	URL           string            `json:"url"`
	SigningSecret string            `json:"signing_secret"`
	MailboxSecret string            `json:"mailbox_secret,omitempty"`
	Enabled       bool              `json:"enabled"`
	LastSeenAt    time.Time         `json:"last_seen_at,omitempty"`
	LastPollAt    time.Time         `json:"last_poll_at,omitempty"`
	LastResult    string            `json:"last_result,omitempty"`
	Deliveries    []WebhookDelivery `json:"deliveries,omitempty"`
	CreatedAt     time.Time         `json:"created_at"`
	UpdatedAt     time.Time         `json:"updated_at"`
}

// PushSubscription 是 PWA Web Push 的一台设备订阅；Endpoint 与密钥由浏览器 PushManager 生成。
type PushSubscription struct {
	ID         string    `json:"id"`
	Address    string    `json:"address"`
	Endpoint   string    `json:"endpoint"`
	P256dh     string    `json:"p256dh"`
	Auth       string    `json:"auth"`
	UserAgent  string    `json:"user_agent,omitempty"`
	DeviceName string    `json:"device_name,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// PushAccount 是开启新邮件推送的账号状态：Secret 为加密后的邮箱密码（后台轮询用），
// LastSeenAt 是已通知过的最新邮件时间游标，避免补推历史邮件。
type PushAccount struct {
	Address    string    `json:"address"`
	Secret     string    `json:"secret,omitempty"`
	LastSeenAt time.Time `json:"last_seen_at,omitempty"`
	LastPollAt time.Time `json:"last_poll_at,omitempty"`
	LastResult string    `json:"last_result,omitempty"`
	LastPushAt time.Time `json:"last_push_at,omitempty"`
	UpdatedAt  time.Time `json:"updated_at,omitempty"`
}

// Audit 是一条操作留痕，用于界面展示与事后追责。
type Audit struct {
	At       time.Time `json:"at"`
	TenantID string    `json:"tenant_id,omitempty"`
	Actor    string    `json:"actor"`
	Action   string    `json:"action"`
	Target   string    `json:"target"`
	Result   string    `json:"result"`
	Detail   string    `json:"detail,omitempty"`
}

type sendCounter struct {
	Date  string `json:"date"`
	Count int    `json:"count"`
}

// Registry 是并发安全的登记簿；配置了状态文件时，域名、账号与留痕会
// 原子写入磁盘并在重启后恢复，避免每次重启控制面都丢失登记信息。
type Registry struct {
	mu               sync.RWMutex
	db               *sql.DB
	tenants          map[string]*Tenant
	domains          map[string]*Domain
	accounts         map[string]*Account
	audit            []Audit
	auditMax         int
	path             string
	revokedBefore    map[string]int64       // address -> 早于该 unix 秒签发的会话一律失效
	sendCounts       map[string]sendCounter // address -> 当日外发计数（按北京时间）
	sharedMailboxes  map[string]*SharedMailbox
	departments      map[string]*Department // key 为 normalizeDeptName
	directory        DirectorySync
	cloud            map[string]*CloudAttachment
	templates        map[string]*MailTemplate
	signatures       map[string]SignatureConfig // tenantID -> 签名档
	sieveRules       map[string][]SieveRule     // address -> rules
	vacations        map[string]VacationConfig
	webhooks         map[string]*Webhook
	pushSubs         map[string]*PushSubscription
	pushAccounts     map[string]PushAccount
	security         map[string]*AccountSecurity
	loginEvents      []LoginEvent
	dlpPolicies      map[string]*DLPPolicy
	dlpApprovals     []*DLPApproval
	cryptoIdentities map[string]*CryptoIdentity
	cryptoContacts   map[string]*CryptoContact
	revision         int64 // PostgreSQL 快照版本号，用于乐观锁防止多实例互相覆盖
}

type persistedState struct {
	Tenants           []Tenant                   `json:"tenants,omitempty"`
	Domains           []Domain                   `json:"domains"`
	Accounts          []Account                  `json:"accounts"`
	Audit             []Audit                    `json:"audit"`
	RevokedBefore     map[string]int64           `json:"session_revoked_before,omitempty"`
	SendCounts        map[string]sendCounter     `json:"send_counts,omitempty"`
	SharedMailboxes   []SharedMailbox            `json:"shared_mailboxes,omitempty"`
	Departments       []Department               `json:"departments,omitempty"`
	DirectorySync     DirectorySync              `json:"directory_sync,omitempty"`
	CloudAttachments  []CloudAttachment          `json:"cloud_attachments,omitempty"`
	Templates         []MailTemplate             `json:"templates,omitempty"`
	Signature         SignatureConfig            `json:"signature,omitempty"` // 兼容旧数据
	Signatures        map[string]SignatureConfig `json:"signatures,omitempty"`
	SieveRules        map[string][]SieveRule     `json:"sieve_rules,omitempty"`
	Vacations         map[string]VacationConfig  `json:"vacations,omitempty"`
	Webhooks          []Webhook                  `json:"webhooks,omitempty"`
	PushSubscriptions []PushSubscription         `json:"push_subscriptions,omitempty"`
	PushAccounts      []PushAccount              `json:"push_accounts,omitempty"`
	AccountSecurity   []AccountSecurity          `json:"account_security,omitempty"`
	LoginEvents       []LoginEvent               `json:"login_events,omitempty"`
	DLPPolicies       map[string]*DLPPolicy      `json:"dlp_policies,omitempty"`
	DLPApprovals      []DLPApproval              `json:"dlp_approvals,omitempty"`
	CryptoIdentities  []CryptoIdentity           `json:"crypto_identities,omitempty"`
	CryptoContacts    []CryptoContact            `json:"crypto_contacts,omitempty"`
}

// New 构造登记簿，auditMax 为留痕保留条数；可选传入状态文件路径以启用持久化。
func New(auditMax int, statePath ...string) *Registry {
	return NewWithDB(auditMax, firstOrEmpty(statePath), "")
}

// NewWithDB 在文件持久化之外支持 PostgreSQL 持久化。dbURL 非空时以数据库为主存储，
// 首次启动若数据库尚无快照则从状态文件导入；数据库不可用时自动回退到文件模式。
func NewWithDB(auditMax int, statePath, dbURL string) *Registry {
	if auditMax <= 0 {
		auditMax = 500
	}
	r := &Registry{
		tenants:          make(map[string]*Tenant),
		domains:          make(map[string]*Domain),
		accounts:         make(map[string]*Account),
		auditMax:         auditMax,
		revokedBefore:    make(map[string]int64),
		sendCounts:       make(map[string]sendCounter),
		sharedMailboxes:  make(map[string]*SharedMailbox),
		departments:      make(map[string]*Department),
		cloud:            make(map[string]*CloudAttachment),
		templates:        make(map[string]*MailTemplate),
		signatures:       make(map[string]SignatureConfig),
		sieveRules:       make(map[string][]SieveRule),
		vacations:        make(map[string]VacationConfig),
		webhooks:         make(map[string]*Webhook),
		pushSubs:         make(map[string]*PushSubscription),
		pushAccounts:     make(map[string]PushAccount),
		security:         make(map[string]*AccountSecurity),
		dlpPolicies:      make(map[string]*DLPPolicy),
		cryptoIdentities: make(map[string]*CryptoIdentity),
		cryptoContacts:   make(map[string]*CryptoContact),
		path:             strings.TrimSpace(statePath),
	}
	if strings.TrimSpace(dbURL) != "" {
		db, err := openPG(dbURL)
		if err != nil {
			log.Printf("[store] PostgreSQL 初始化失败，回退文件持久化: %v", err)
		} else {
			r.db = db
			log.Println("[store] 已启用 PostgreSQL 持久化")
		}
	}
	if r.db != nil {
		raw, rev, ok, err := r.loadDB()
		if err != nil {
			log.Printf("[store] 读取 PostgreSQL 快照失败: %v", err)
		} else if ok {
			r.revision = rev
			if err := r.decodeState(raw); err != nil {
				log.Printf("[store] PostgreSQL 快照损坏，已忽略: %v", err)
			} else {
				_, hadDefault := r.tenants[defaultTenantID]
				r.ensureDefaultTenant()
				if !hadDefault {
					r.saveLocked() // 旧快照首次升级：把默认租户与历史数据归属写回数据库
				}
				return r
			}
		}
	}
	if r.path != "" {
		if loaded := r.load(); loaded {
			r.ensureDefaultTenant()
			if r.db != nil {
				r.saveLocked() // 首次启用 PostgreSQL：把现有文件快照（含默认租户）导入数据库
			}
		}
	}
	r.ensureDefaultTenant()
	return r
}

func firstOrEmpty(v []string) string {
	if len(v) > 0 {
		return v[0]
	}
	return ""
}

// load 读取状态文件；文件不存在或损坏时从空登记簿启动，不让控制面无法启动。
func (r *Registry) load() bool {
	raw, err := os.ReadFile(r.path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("[store] 读取状态文件失败: %v", err)
		}
		return false
	}
	if err := r.decodeState(raw); err != nil {
		backup := fmt.Sprintf("%s.corrupt-%d", r.path, time.Now().Unix())
		if renameErr := os.Rename(r.path, backup); renameErr != nil {
			log.Printf("[store] 状态文件损坏且备份失败: decode=%v rename=%v", err, renameErr)
		} else {
			log.Printf("[store] 状态文件损坏，原文件已备份至 %s: %v", backup, err)
		}
		return false
	}
	return true
}

func (r *Registry) decodeState(raw []byte) error {
	var st persistedState
	if err := json.Unmarshal(raw, &st); err != nil {
		return err
	}
	for i := range st.Tenants {
		t := st.Tenants[i]
		t.ID = normalizeTenantID(t.ID)
		if t.ID == "" {
			continue
		}
		if t.Status == "" {
			t.Status = "active"
		}
		r.tenants[t.ID] = &t
	}
	for i := range st.Domains {
		d := st.Domains[i]
		if d.Name == "" {
			continue
		}
		d.Name = strings.ToLower(strings.TrimSpace(d.Name))
		d.TenantID = normalizeTenantID(d.TenantID)
		if d.State == "" {
			d.State = StatePending
		}
		r.domains[d.Name] = &d
	}
	for i := range st.Accounts {
		a := st.Accounts[i]
		if a.Address == "" {
			continue
		}
		a.Address = strings.ToLower(strings.TrimSpace(a.Address))
		if a.State == "" {
			a.State = StatePending
		}
		r.accounts[a.Address] = &a
	}
	if len(st.Audit) > r.auditMax {
		st.Audit = st.Audit[len(st.Audit)-r.auditMax:]
	}
	for i := range st.Audit {
		st.Audit[i].TenantID = normalizeTenantID(st.Audit[i].TenantID)
	}
	r.audit = st.Audit
	if st.RevokedBefore != nil {
		r.revokedBefore = st.RevokedBefore
	}
	if st.SendCounts != nil {
		r.sendCounts = st.SendCounts
	}
	for i := range st.SharedMailboxes {
		m := st.SharedMailboxes[i]
		m.Address = strings.ToLower(strings.TrimSpace(m.Address))
		if m.Address == "" {
			continue
		}
		m.TenantID = normalizeTenantID(m.TenantID)
		r.sharedMailboxes[m.Address] = &m
	}
	for i := range st.Departments {
		d := st.Departments[i]
		d.Name = strings.TrimSpace(d.Name)
		if d.Name == "" {
			continue
		}
		d.GroupAddress = strings.ToLower(strings.TrimSpace(d.GroupAddress))
		r.departments[normalizeDeptName(d.Name)] = &d
	}
	r.directory = st.DirectorySync
	for i := range st.CloudAttachments {
		c := st.CloudAttachments[i]
		if c.ID == "" {
			continue
		}
		r.cloud[c.ID] = &c
	}
	for i := range st.Templates {
		t := st.Templates[i]
		if t.ID == "" {
			continue
		}
		t.TenantID = normalizeTenantID(t.TenantID)
		r.templates[t.ID] = &t
	}
	if len(st.Signatures) > 0 {
		for tid, sig := range st.Signatures {
			r.signatures[tenantOrDefault(tid)] = sig
		}
	} else if st.Signature.Enabled || st.Signature.Text != "" {
		r.signatures[defaultTenantID] = st.Signature
	}
	for addr, rules := range st.SieveRules {
		r.sieveRules[strings.ToLower(strings.TrimSpace(addr))] = rules
	}
	for addr, vac := range st.Vacations {
		r.vacations[strings.ToLower(strings.TrimSpace(addr))] = vac
	}
	for i := range st.Webhooks {
		w := st.Webhooks[i]
		if w.ID == "" {
			continue
		}
		w.TenantID = normalizeTenantID(w.TenantID)
		r.webhooks[w.ID] = &w
	}
	for i := range st.PushSubscriptions {
		ps := st.PushSubscriptions[i]
		if ps.ID == "" || ps.Address == "" {
			continue
		}
		ps.Address = strings.ToLower(strings.TrimSpace(ps.Address))
		r.pushSubs[ps.ID] = &ps
	}
	for _, pa := range st.PushAccounts {
		pa.Address = strings.ToLower(strings.TrimSpace(pa.Address))
		if pa.Address == "" {
			continue
		}
		r.pushAccounts[pa.Address] = pa
	}
	for i := range st.AccountSecurity {
		sec := st.AccountSecurity[i]
		sec.Address = strings.ToLower(strings.TrimSpace(sec.Address))
		if sec.Address == "" {
			continue
		}
		r.security[sec.Address] = &sec
	}
	if len(st.LoginEvents) > 1000 {
		st.LoginEvents = st.LoginEvents[len(st.LoginEvents)-1000:]
	}
	for i := range st.LoginEvents {
		st.LoginEvents[i].Address = strings.ToLower(strings.TrimSpace(st.LoginEvents[i].Address))
	}
	r.loginEvents = st.LoginEvents
	for tid, pol := range st.DLPPolicies {
		if pol == nil {
			continue
		}
		cp := cloneDLPPolicy(*pol)
		cp.TenantID = normalizeTenantID(tid)
		r.dlpPolicies[cp.TenantID] = &cp
	}
	for i := range st.DLPApprovals {
		a := cloneDLPApproval(st.DLPApprovals[i])
		if a.ID == "" {
			continue
		}
		a.TenantID = normalizeTenantID(a.TenantID)
		r.dlpApprovals = append(r.dlpApprovals, &a)
	}
	for i := range st.CryptoIdentities {
		id := cloneCryptoIdentity(st.CryptoIdentities[i])
		if id.Address == "" {
			continue
		}
		id.TenantID = normalizeTenantID(id.TenantID)
		r.cryptoIdentities[id.Address] = &id
	}
	for i := range st.CryptoContacts {
		c := cloneCryptoContact(st.CryptoContacts[i])
		if c.Email == "" {
			continue
		}
		c.TenantID = normalizeTenantID(c.TenantID)
		r.cryptoContacts[cryptoContactKey(c.TenantID, c.Email)] = &c
	}
	return nil
}

// ensureDefaultTenant 补齐平台默认租户，并把历史无租户字段的数据归入 default。
func (r *Registry) ensureDefaultTenant() {
	now := time.Now().UTC()
	if _, ok := r.tenants[defaultTenantID]; !ok {
		r.tenants[defaultTenantID] = &Tenant{
			ID: defaultTenantID, Name: "默认组织", Slug: defaultTenantID,
			Status: "active", Plan: "enterprise", CreatedAt: now, UpdatedAt: now,
		}
	}
	for _, d := range r.domains {
		if d.TenantID == "" {
			d.TenantID = defaultTenantID
		}
	}
	for _, m := range r.sharedMailboxes {
		if m.TenantID == "" {
			m.TenantID = r.tenantOfAddressLocked(m.Address)
		}
	}
	for _, t := range r.templates {
		if t.TenantID == "" {
			t.TenantID = defaultTenantID
		}
	}
	for _, w := range r.webhooks {
		if w.TenantID == "" {
			w.TenantID = r.tenantOfAddressLocked(w.Address)
		}
	}
	for i := range r.audit {
		if r.audit[i].TenantID == "" {
			r.audit[i].TenantID = defaultTenantID
		}
	}
}

// saveLocked 原子写入状态文件或 PostgreSQL；调用方必须已持有写锁。
func (r *Registry) saveLocked() {
	if r.path == "" && r.db == nil {
		return
	}
	st := persistedState{
		Domains:           make([]Domain, 0, len(r.domains)),
		Accounts:          make([]Account, 0, len(r.accounts)),
		Audit:             r.audit,
		RevokedBefore:     r.revokedBefore,
		SendCounts:        r.sendCounts,
		SharedMailboxes:   make([]SharedMailbox, 0, len(r.sharedMailboxes)),
		Departments:       make([]Department, 0, len(r.departments)),
		DirectorySync:     r.directory,
		CloudAttachments:  make([]CloudAttachment, 0, len(r.cloud)),
		Templates:         make([]MailTemplate, 0, len(r.templates)),
		Signatures:        r.signatures,
		SieveRules:        r.sieveRules,
		Vacations:         r.vacations,
		Webhooks:          make([]Webhook, 0, len(r.webhooks)),
		PushSubscriptions: make([]PushSubscription, 0, len(r.pushSubs)),
		PushAccounts:      make([]PushAccount, 0, len(r.pushAccounts)),
		AccountSecurity:   make([]AccountSecurity, 0, len(r.security)),
		LoginEvents:       r.loginEvents,
		DLPPolicies:       r.dlpPolicies,
		DLPApprovals:      make([]DLPApproval, 0, len(r.dlpApprovals)),
		CryptoIdentities:  make([]CryptoIdentity, 0, len(r.cryptoIdentities)),
		CryptoContacts:    make([]CryptoContact, 0, len(r.cryptoContacts)),
	}
	for _, t := range r.tenants {
		st.Tenants = append(st.Tenants, *t)
	}
	for _, d := range r.domains {
		st.Domains = append(st.Domains, *d)
	}
	for _, a := range r.accounts {
		st.Accounts = append(st.Accounts, *a)
	}
	for _, m := range r.sharedMailboxes {
		st.SharedMailboxes = append(st.SharedMailboxes, *m)
	}
	for _, d := range r.departments {
		st.Departments = append(st.Departments, *d)
	}
	for _, c := range r.cloud {
		st.CloudAttachments = append(st.CloudAttachments, *c)
	}
	for _, t := range r.templates {
		st.Templates = append(st.Templates, *t)
	}
	for _, w := range r.webhooks {
		st.Webhooks = append(st.Webhooks, *w)
	}
	for _, ps := range r.pushSubs {
		st.PushSubscriptions = append(st.PushSubscriptions, *ps)
	}
	for _, pa := range r.pushAccounts {
		st.PushAccounts = append(st.PushAccounts, pa)
	}
	for _, sec := range r.security {
		st.AccountSecurity = append(st.AccountSecurity, *sec)
	}
	for _, a := range r.dlpApprovals {
		st.DLPApprovals = append(st.DLPApprovals, cloneDLPApproval(*a))
	}
	for _, id := range r.cryptoIdentities {
		st.CryptoIdentities = append(st.CryptoIdentities, cloneCryptoIdentity(*id))
	}
	for _, c := range r.cryptoContacts {
		cc := cloneCryptoContact(*c)
		cc.TenantID = normalizeTenantID(cc.TenantID)
		st.CryptoContacts = append(st.CryptoContacts, cc)
	}
	sort.Slice(st.DLPApprovals, func(i, j int) bool { return st.DLPApprovals[i].CreatedAt.Before(st.DLPApprovals[j].CreatedAt) })
	sort.Slice(st.Tenants, func(i, j int) bool { return st.Tenants[i].ID < st.Tenants[j].ID })
	sort.Slice(st.Domains, func(i, j int) bool { return st.Domains[i].Name < st.Domains[j].Name })
	sort.Slice(st.Accounts, func(i, j int) bool { return st.Accounts[i].Address < st.Accounts[j].Address })
	sort.Slice(st.SharedMailboxes, func(i, j int) bool { return st.SharedMailboxes[i].Address < st.SharedMailboxes[j].Address })
	sort.Slice(st.Departments, func(i, j int) bool { return st.Departments[i].Name < st.Departments[j].Name })
	sort.Slice(st.CloudAttachments, func(i, j int) bool { return st.CloudAttachments[i].ID < st.CloudAttachments[j].ID })
	sort.Slice(st.Templates, func(i, j int) bool { return st.Templates[i].ID < st.Templates[j].ID })
	sort.Slice(st.Webhooks, func(i, j int) bool { return st.Webhooks[i].ID < st.Webhooks[j].ID })
	sort.Slice(st.PushSubscriptions, func(i, j int) bool { return st.PushSubscriptions[i].ID < st.PushSubscriptions[j].ID })
	sort.Slice(st.PushAccounts, func(i, j int) bool { return st.PushAccounts[i].Address < st.PushAccounts[j].Address })
	sort.Slice(st.AccountSecurity, func(i, j int) bool { return st.AccountSecurity[i].Address < st.AccountSecurity[j].Address })
	sort.Slice(st.CryptoIdentities, func(i, j int) bool { return st.CryptoIdentities[i].Address < st.CryptoIdentities[j].Address })
	sort.Slice(st.CryptoContacts, func(i, j int) bool {
		if st.CryptoContacts[i].TenantID == st.CryptoContacts[j].TenantID {
			return st.CryptoContacts[i].Email < st.CryptoContacts[j].Email
		}
		return st.CryptoContacts[i].TenantID < st.CryptoContacts[j].TenantID
	})
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		log.Printf("[store] 序列化状态失败: %v", err)
		return
	}
	if r.db != nil {
		if err := r.saveDB(raw, r.revision); err == nil {
			r.revision++
			return
		} else if errors.Is(err, errSnapshotConflict) {
			// 乐观锁冲突：说明另一实例已更新快照，拒绝用旧状态覆盖，也不回退写本地文件。
			log.Printf("[store] PostgreSQL 快照版本冲突，本次写入已放弃: %v", err)
			return
		} else {
			log.Printf("[store] 写入 PostgreSQL 失败，回退状态文件: %v", err)
		}
	}
	if r.path == "" {
		return
	}
	if dir := filepath.Dir(r.path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			log.Printf("[store] 创建状态目录失败: %v", err)
			return
		}
	}
	tmp := r.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		log.Printf("[store] 写入状态文件失败: %v", err)
		return
	}
	if err := os.Rename(tmp, r.path); err != nil {
		log.Printf("[store] 替换状态文件失败: %v", err)
	}
}

// ---------- 域名 ----------

// UpsertDomain 写入或更新域名登记项。
func (r *Registry) UpsertDomain(d Domain) (Domain, error) {
	name := strings.ToLower(strings.TrimSpace(d.Name))
	if name == "" {
		return Domain{}, ErrNotFound
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now().UTC()
	if cur, ok := r.domains[name]; ok {
		cur.Status = orDefault(d.Status, cur.Status)
		if d.TenantID != "" {
			cur.TenantID = tenantOrDefault(d.TenantID)
		}
		if d.DKIMSelector != "" {
			cur.DKIMSelector = d.DKIMSelector
		}
		if d.Description != "" {
			cur.Description = d.Description
		}
		if d.State != "" {
			cur.State = d.State
		}
		cur.MXVerified = d.MXVerified || cur.MXVerified
		cur.LastError = d.LastError
		cur.UpdatedAt = now
		out := *cur
		r.saveLocked()
		return out, nil
	}
	item := &Domain{
		Name:         name,
		TenantID:     tenantOrDefault(d.TenantID),
		Status:       orDefault(d.Status, "active"),
		Description:  d.Description,
		Aliases:      normalizeStrings(d.Aliases),
		CatchAll:     strings.ToLower(strings.TrimSpace(d.CatchAll)),
		DKIMSelector: d.DKIMSelector,
		MXVerified:   d.MXVerified,
		State:        orDefaultState(d.State, StatePending),
		LastError:    d.LastError,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	r.domains[name] = item
	out := *item
	r.saveLocked()
	return out, nil
}

// SetDomainMeta 保存域名说明、别名与全收地址；字段以传入值为准（允许清空）。
func (r *Registry) SetDomainMeta(name, description, catchAll string, aliases []string) (Domain, error) {
	key := strings.ToLower(strings.TrimSpace(name))
	r.mu.Lock()
	defer r.mu.Unlock()
	cur, ok := r.domains[key]
	if !ok {
		return Domain{}, ErrNotFound
	}
	cur.Description = strings.TrimSpace(description)
	cur.CatchAll = strings.ToLower(strings.TrimSpace(catchAll))
	cur.Aliases = normalizeStrings(aliases)
	cur.UpdatedAt = time.Now().UTC()
	out := *cur
	r.saveLocked()
	return out, nil
}

// GetDomain 读取单个域名。
func (r *Registry) GetDomain(name string) (Domain, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	item, ok := r.domains[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return Domain{}, false
	}
	return *item, true
}

// ListDomains 按名称排序返回全部域名，保证界面顺序稳定。
func (r *Registry) ListDomains() []Domain {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Domain, 0, len(r.domains))
	for _, d := range r.domains {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// DeleteDomain 删除域名；域名下仍有账号时拒绝，避免产生孤立账号。
func (r *Registry) DeleteDomain(name string) error {
	key := strings.ToLower(strings.TrimSpace(name))
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.domains[key]; !ok {
		return ErrNotFound
	}
	for _, a := range r.accounts {
		if a.Domain == key {
			return ErrHasAccounts
		}
	}
	for _, m := range r.sharedMailboxes {
		if strings.HasSuffix(m.Address, "@"+key) {
			return ErrHasAccounts
		}
	}
	delete(r.domains, key)
	r.saveLocked()
	return nil
}

// ---------- 账号 ----------

// UpsertAccount 写入或更新账号登记项；域名必须已登记。
// 更新分支以传入对象为准，调用方应传入完整快照（例如先 GetAccount 再修改）。
func (r *Registry) UpsertAccount(a Account) (Account, error) {
	addr := strings.ToLower(strings.TrimSpace(a.Address))
	at := strings.LastIndex(addr, "@")
	if at <= 0 {
		return Account{}, ErrNotFound
	}
	domain := addr[at+1:]
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.domains[domain]; !ok {
		return Account{}, ErrDomainMissing
	}
	now := time.Now().UTC()
	if cur, ok := r.accounts[addr]; ok {
		cur.DisplayName = a.DisplayName
		cur.QuotaBytes = a.QuotaBytes
		cur.Disabled = a.Disabled
		cur.Aliases = normalizeStrings(a.Aliases)
		cur.DailySendLimit = a.DailySendLimit
		cur.MaxRecipients = a.MaxRecipients
		cur.ForwardTo = strings.ToLower(strings.TrimSpace(a.ForwardTo))
		cur.ForwardRuleID = a.ForwardRuleID
		cur.Department = strings.TrimSpace(a.Department)
		cur.ExternalID = strings.TrimSpace(a.ExternalID)
		if a.Role != "" {
			cur.Role = a.Role
		}
		if a.State != "" {
			cur.State = a.State
		}
		cur.LastError = a.LastError
		cur.UpdatedAt = now
		out := *cur
		r.saveLocked()
		return out, nil
	}
	item := &Account{
		Address:        addr,
		Domain:         domain,
		DisplayName:    a.DisplayName,
		QuotaBytes:     a.QuotaBytes,
		Disabled:       a.Disabled,
		Aliases:        normalizeStrings(a.Aliases),
		DailySendLimit: a.DailySendLimit,
		MaxRecipients:  a.MaxRecipients,
		ForwardTo:      strings.ToLower(strings.TrimSpace(a.ForwardTo)),
		ForwardRuleID:  a.ForwardRuleID,
		Department:     strings.TrimSpace(a.Department),
		ExternalID:     strings.TrimSpace(a.ExternalID),
		Role:           strings.TrimSpace(a.Role),
		State:          orDefaultState(a.State, StatePending),
		LastError:      a.LastError,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	r.accounts[addr] = item
	out := *item
	r.saveLocked()
	return out, nil
}

// GetAccount 读取单个账号。
func (r *Registry) GetAccount(addr string) (Account, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	item, ok := r.accounts[strings.ToLower(strings.TrimSpace(addr))]
	if !ok {
		return Account{}, false
	}
	return *item, true
}

// ListAccounts 返回账号列表；domain 为空时返回全部，否则按域名过滤。
func (r *Registry) ListAccounts(domain string) []Account {
	r.mu.RLock()
	defer r.mu.RUnlock()
	key := strings.ToLower(strings.TrimSpace(domain))
	out := make([]Account, 0, len(r.accounts))
	for _, a := range r.accounts {
		if key != "" && a.Domain != key {
			continue
		}
		out = append(out, *a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	return out
}

// DeleteAccount 删除账号登记项及附属会话/计数状态。
func (r *Registry) DeleteAccount(addr string) error {
	key := strings.ToLower(strings.TrimSpace(addr))
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.accounts[key]; !ok {
		return ErrNotFound
	}
	delete(r.accounts, key)
	delete(r.sendCounts, key)
	delete(r.sieveRules, key)
	delete(r.vacations, key)
	delete(r.pushAccounts, key)
	for id, ps := range r.pushSubs {
		if strings.ToLower(strings.TrimSpace(ps.Address)) == key {
			delete(r.pushSubs, id)
		}
	}
	r.saveLocked()
	return nil
}

// ---------- 会话吊销与外发计数 ----------

// RevokeSessions 让该地址此前签发的全部会话立即失效，并写入持久化状态。
func (r *Registry) RevokeSessions(addr string) {
	key := strings.ToLower(strings.TrimSpace(addr))
	r.mu.Lock()
	defer r.mu.Unlock()
	// 多留 1 秒，确保与吊销同秒签发的会话也失效。
	r.revokedBefore[key] = time.Now().Unix() + 1
	r.saveLocked()
}

// SessionAllowed 判断会话签发时间是否晚于该地址最近一次全端下线时间。
func (r *Registry) SessionAllowed(addr string, issuedAt int64) bool {
	key := strings.ToLower(strings.TrimSpace(addr))
	r.mu.RLock()
	defer r.mu.RUnlock()
	before := r.revokedBefore[key]
	return issuedAt >= before
}

// ConsumeSendQuota 原子占用一次当日外发额度；返回已用次数与是否允许。
// limit<=0 表示不限量，但仍累计次数供概览/排查使用。
func (r *Registry) ConsumeSendQuota(addr, day string, limit int) (int, bool) {
	key := strings.ToLower(strings.TrimSpace(addr))
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.sendCounts[key]
	if c.Date != day {
		c = sendCounter{Date: day}
	}
	if limit > 0 && c.Count >= limit {
		r.sendCounts[key] = c
		return c.Count, false
	}
	c.Count++
	r.sendCounts[key] = c
	r.saveLocked()
	return c.Count, true
}

// RefundSendQuota 在引擎发信失败时退回刚占用的次数，避免误扣额度。
func (r *Registry) RefundSendQuota(addr, day string) {
	key := strings.ToLower(strings.TrimSpace(addr))
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.sendCounts[key]
	if c.Date == day && c.Count > 0 {
		c.Count--
		r.sendCounts[key] = c
		r.saveLocked()
	}
}

// SentToday 返回某账号当日已占用的外发次数。
func (r *Registry) SentToday(addr, day string) int {
	key := strings.ToLower(strings.TrimSpace(addr))
	r.mu.RLock()
	defer r.mu.RUnlock()
	if c := r.sendCounts[key]; c.Date == day {
		return c.Count
	}
	return 0
}

// ---------- 共享邮箱 ----------

// normalizeRole 把共享邮箱角色收敛到三个合法值；非法值返回空串。
func normalizeRole(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "readonly", "reply", "send":
		return strings.ToLower(strings.TrimSpace(role))
	}
	return ""
}

// SharedRole 返回某成员在共享邮箱上的角色；不是成员时 ok=false。
func (r *Registry) SharedRole(address, member string) (string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	m, ok := r.sharedMailboxes[strings.ToLower(strings.TrimSpace(address))]
	if !ok {
		return "", false
	}
	member = strings.ToLower(strings.TrimSpace(member))
	for _, x := range m.Members {
		if strings.EqualFold(x.Address, member) {
			return x.Role, true
		}
	}
	return "", false
}

// UpsertSharedMailbox 写入或更新共享邮箱登记项。
func (r *Registry) UpsertSharedMailbox(in SharedMailbox) (SharedMailbox, error) {
	addr := strings.ToLower(strings.TrimSpace(in.Address))
	if addr == "" {
		return SharedMailbox{}, ErrNotFound
	}
	members := make([]SharedMember, 0, len(in.Members))
	seen := make(map[string]bool, len(in.Members))
	for _, m := range in.Members {
		a := strings.ToLower(strings.TrimSpace(m.Address))
		role := normalizeRole(m.Role)
		if a == "" || role == "" || seen[a] {
			continue
		}
		seen[a] = true
		members = append(members, SharedMember{Address: a, Role: role})
	}
	sort.Slice(members, func(i, j int) bool { return members[i].Address < members[j].Address })
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now().UTC()
	if cur, ok := r.sharedMailboxes[addr]; ok {
		if in.TenantID != "" {
			cur.TenantID = tenantOrDefault(in.TenantID)
		}
		cur.DisplayName = in.DisplayName
		cur.Description = strings.TrimSpace(in.Description)
		if in.Secret != "" {
			cur.Secret = in.Secret
		}
		if in.QuotaBytes > 0 {
			cur.QuotaBytes = in.QuotaBytes
		}
		cur.DailySendLimit = in.DailySendLimit
		cur.MaxRecipients = in.MaxRecipients
		cur.Members = members
		cur.UpdatedAt = now
		out := *cur
		r.saveLocked()
		return out, nil
	}
	item := &SharedMailbox{
		Address:        addr,
		TenantID:       tenantOrDefault(in.TenantID),
		DisplayName:    in.DisplayName,
		Description:    strings.TrimSpace(in.Description),
		Secret:         in.Secret,
		QuotaBytes:     in.QuotaBytes,
		DailySendLimit: in.DailySendLimit,
		MaxRecipients:  in.MaxRecipients,
		Members:        members,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	r.sharedMailboxes[addr] = item
	out := *item
	r.saveLocked()
	return out, nil
}

// GetSharedMailbox 读取单个共享邮箱登记项。
func (r *Registry) GetSharedMailbox(addr string) (SharedMailbox, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	m, ok := r.sharedMailboxes[strings.ToLower(strings.TrimSpace(addr))]
	if !ok {
		return SharedMailbox{}, false
	}
	return *m, true
}

// ListSharedMailboxes 按地址排序列出全部共享邮箱。
func (r *Registry) ListSharedMailboxes() []SharedMailbox {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]SharedMailbox, 0, len(r.sharedMailboxes))
	for _, m := range r.sharedMailboxes {
		out = append(out, *m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	return out
}

// RemoveSharedMember 从所有共享邮箱的委派成员中移除指定账号（账号删除时清理残留授权）。
func (r *Registry) RemoveSharedMember(addr string) {
	key := strings.ToLower(strings.TrimSpace(addr))
	r.mu.Lock()
	defer r.mu.Unlock()
	changed := false
	for _, m := range r.sharedMailboxes {
		kept := make([]SharedMember, 0, len(m.Members))
		for _, x := range m.Members {
			if strings.EqualFold(x.Address, key) {
				changed = true
				continue
			}
			kept = append(kept, x)
		}
		m.Members = kept
	}
	if changed {
		r.saveLocked()
	}
}

// DeleteSharedMailbox 删除共享邮箱登记项。
func (r *Registry) DeleteSharedMailbox(addr string) error {
	key := strings.ToLower(strings.TrimSpace(addr))
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.sharedMailboxes[key]; !ok {
		return ErrNotFound
	}
	delete(r.sharedMailboxes, key)
	r.saveLocked()
	return nil
}

// ---------- 部门与动态邮件组 ----------

func normalizeDeptName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// UpsertDepartment 写入或更新部门；名称重复时更新说明与动态组地址。
func (r *Registry) UpsertDepartment(in Department) (Department, error) {
	name := strings.TrimSpace(in.Name)
	key := normalizeDeptName(name)
	if key == "" {
		return Department{}, ErrNotFound
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now().UTC()
	group := strings.ToLower(strings.TrimSpace(in.GroupAddress))
	if cur, ok := r.departments[key]; ok {
		cur.Name = name
		cur.Description = strings.TrimSpace(in.Description)
		cur.GroupAddress = group
		if strings.TrimSpace(in.ExternalID) != "" {
			cur.ExternalID = strings.TrimSpace(in.ExternalID)
		}
		cur.UpdatedAt = now
		out := *cur
		r.saveLocked()
		return out, nil
	}
	item := &Department{
		Name:         name,
		Description:  strings.TrimSpace(in.Description),
		GroupAddress: group,
		ExternalID:   strings.TrimSpace(in.ExternalID),
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	r.departments[key] = item
	out := *item
	r.saveLocked()
	return out, nil
}

// GetDepartment 按名称读取部门（忽略大小写与首尾空白）。
func (r *Registry) GetDepartment(name string) (Department, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.departments[normalizeDeptName(name)]
	if !ok {
		return Department{}, false
	}
	return *d, true
}

// ListDepartments 按名称排序列出全部部门。
func (r *Registry) ListDepartments() []Department {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Department, 0, len(r.departments))
	for _, d := range r.departments {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// DeleteDepartment 删除部门登记项；调用方需先确认没有成员。
func (r *Registry) DeleteDepartment(name string) error {
	key := normalizeDeptName(name)
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.departments[key]; !ok {
		return ErrNotFound
	}
	delete(r.departments, key)
	r.saveLocked()
	return nil
}

// DepartmentMembers 返回部门下处于正常可用状态的成员地址（已同步、未停用、未离职交接）。
func (r *Registry) DepartmentMembers(name string) []string {
	key := normalizeDeptName(name)
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0)
	for _, a := range r.accounts {
		if normalizeDeptName(a.Department) != key {
			continue
		}
		if a.Disabled || a.ForwardTo != "" || a.State != StateSynced {
			continue
		}
		out = append(out, a.Address)
	}
	sort.Strings(out)
	return out
}

// AccountsInDepartment 返回归属该部门的全部账号（含停用/交接中），用于删除前校验。
func (r *Registry) AccountsInDepartment(name string) []Account {
	key := normalizeDeptName(name)
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Account, 0)
	for _, a := range r.accounts {
		if normalizeDeptName(a.Department) == key {
			out = append(out, *a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	return out
}

// ListAuditByTarget 按 action 与 target（忽略大小写）过滤留痕，最新在前。
func (r *Registry) ListAuditByTarget(action, target string, limit int) []Audit {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if limit <= 0 {
		limit = 200
	}
	target = strings.ToLower(strings.TrimSpace(target))
	out := make([]Audit, 0, limit)
	for i := len(r.audit) - 1; i >= 0 && len(out) < limit; i-- {
		e := r.audit[i]
		if e.Action == action && strings.EqualFold(e.Target, target) {
			out = append(out, e)
		}
	}
	return out
}

// ---------- 企业目录同步（SCIM） ----------

// GetDirectorySync 返回企业目录同步配置副本（含令牌摘要，不对外直接暴露）。
func (r *Registry) GetDirectorySync() DirectorySync {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.directory
}

// SetDirectorySync 覆盖保存目录同步配置。
func (r *Registry) SetDirectorySync(in DirectorySync) DirectorySync {
	r.mu.Lock()
	defer r.mu.Unlock()
	in.UpdatedAt = time.Now().UTC()
	r.directory = in
	r.saveLocked()
	return r.directory
}

// RecordDirectorySync 记录一次目录同步活动摘要（用于管理台展示最近同步状态）。
func (r *Registry) RecordDirectorySync(target, result string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.directory.LastSyncAt = time.Now().UTC()
	r.directory.LastSyncTarget = target
	r.directory.LastSyncResult = result
	r.saveLocked()
}

// ---------- 第 7 期：云附件、模板签名、Sieve/休假与 Webhook ----------

func (r *Registry) PutCloudAttachment(a CloudAttachment) CloudAttachment {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now().UTC()
	}
	cp := a
	r.cloud[a.ID] = &cp
	r.saveLocked()
	return a
}

func (r *Registry) GetCloudAttachment(id string) (CloudAttachment, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.cloud[strings.TrimSpace(id)]
	if !ok {
		return CloudAttachment{}, false
	}
	return *c, true
}

func (r *Registry) DeleteCloudAttachment(id string) (CloudAttachment, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.cloud[id]
	if !ok {
		return CloudAttachment{}, false
	}
	delete(r.cloud, id)
	r.saveLocked()
	return *c, true
}

func (r *Registry) ListCloudAttachments() []CloudAttachment {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]CloudAttachment, 0, len(r.cloud))
	for _, c := range r.cloud {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// BumpCloudDownload 记录下载次数（调用方已校验提取码）。
func (r *Registry) BumpCloudDownload(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.cloud[id]; ok {
		c.Downloads++
		r.saveLocked()
	}
}

func (r *Registry) ListTemplates() []MailTemplate {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]MailTemplate, 0, len(r.templates))
	for _, t := range r.templates {
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].Owner == "") != (out[j].Owner == "") {
			return out[i].Owner == "" // 全局模板在前
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out
}

func (r *Registry) GetTemplate(id string) (MailTemplate, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.templates[id]
	if !ok {
		return MailTemplate{}, false
	}
	return *t, true
}

func (r *Registry) PutTemplate(t MailTemplate) MailTemplate {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now().UTC()
	if t.CreatedAt.IsZero() {
		if old, ok := r.templates[t.ID]; ok {
			t.CreatedAt = old.CreatedAt
		} else {
			t.CreatedAt = now
		}
	}
	t.UpdatedAt = now
	cp := t
	r.templates[t.ID] = &cp
	r.saveLocked()
	return t
}

func (r *Registry) DeleteTemplate(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.templates[id]; !ok {
		return false
	}
	delete(r.templates, id)
	r.saveLocked()
	return true
}

func (r *Registry) GetSignature() SignatureConfig {
	return r.SignatureFor(defaultTenantID)
}

func (r *Registry) SetSignature(in SignatureConfig) SignatureConfig {
	return r.SetSignatureFor(defaultTenantID, in)
}

func normalizeAccountKey(addr string) string { return strings.ToLower(strings.TrimSpace(addr)) }

func (r *Registry) GetSieveRules(addr string) []SieveRule {
	r.mu.RLock()
	defer r.mu.RUnlock()
	src := r.sieveRules[normalizeAccountKey(addr)]
	out := make([]SieveRule, len(src))
	copy(out, src)
	return out
}

func (r *Registry) SetSieveRules(addr string, rules []SieveRule) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := make([]SieveRule, len(rules))
	copy(cp, rules)
	r.sieveRules[normalizeAccountKey(addr)] = cp
	r.saveLocked()
}

func (r *Registry) GetVacation(addr string) (VacationConfig, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.vacations[normalizeAccountKey(addr)]
	return v, ok
}

func (r *Registry) SetVacation(addr string, in VacationConfig) VacationConfig {
	r.mu.Lock()
	defer r.mu.Unlock()
	in.UpdatedAt = time.Now().UTC()
	r.vacations[normalizeAccountKey(addr)] = in
	r.saveLocked()
	return in
}

func (r *Registry) ListWebhooks() []Webhook {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Webhook, 0, len(r.webhooks))
	for _, w := range r.webhooks {
		cp := *w
		cp.Deliveries = append([]WebhookDelivery(nil), w.Deliveries...)
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (r *Registry) GetWebhook(id string) (Webhook, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	w, ok := r.webhooks[id]
	if !ok {
		return Webhook{}, false
	}
	cp := *w
	cp.Deliveries = append([]WebhookDelivery(nil), w.Deliveries...)
	return cp, true
}

func (r *Registry) PutWebhook(in Webhook) Webhook {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now().UTC()
	if old, ok := r.webhooks[in.ID]; ok {
		if in.CreatedAt.IsZero() {
			in.CreatedAt = old.CreatedAt
		}
		if len(old.Deliveries) > len(in.Deliveries) {
			in.Deliveries = old.Deliveries
		}
	} else if in.CreatedAt.IsZero() {
		in.CreatedAt = now
	}
	in.UpdatedAt = now
	cp := in
	r.webhooks[in.ID] = &cp
	r.saveLocked()
	return in
}

func (r *Registry) DeleteWebhook(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.webhooks[id]; !ok {
		return false
	}
	delete(r.webhooks, id)
	r.saveLocked()
	return true
}

// MutateWebhook 在锁内修改 Webhook，供轮询器更新状态与投递记录。
func (r *Registry) MutateWebhook(id string, fn func(*Webhook)) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.webhooks[id]
	if !ok {
		return false
	}
	fn(w)
	w.UpdatedAt = time.Now().UTC()
	if len(w.Deliveries) > 30 {
		w.Deliveries = w.Deliveries[len(w.Deliveries)-30:]
	}
	r.saveLocked()
	return true
}

// ---------- PWA Web Push 订阅 ----------

// ErrPushLimit 表示单账号订阅设备数达到上限。
var ErrPushLimit = errors.New("推送设备数达到上限")

// UpsertPushSubscription 新增或更新一台设备的推送订阅；新设备超过 maxPerAddress 时返回 ErrPushLimit。
func (r *Registry) UpsertPushSubscription(in PushSubscription, maxPerAddress int) (PushSubscription, int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	in.ID = strings.TrimSpace(in.ID)
	in.Address = strings.ToLower(strings.TrimSpace(in.Address))
	in.Endpoint = strings.TrimSpace(in.Endpoint)
	in.P256dh = strings.TrimSpace(in.P256dh)
	in.Auth = strings.TrimSpace(in.Auth)
	if in.ID == "" || in.Address == "" || in.Endpoint == "" {
		return PushSubscription{}, 0, ErrNotFound
	}
	now := time.Now().UTC()
	if cur, ok := r.pushSubs[in.ID]; ok {
		// 同一 endpoint 不允许改挂到其他账号；同账号重新订阅时保留创建时间
		if cur.Address != in.Address {
			return PushSubscription{}, 0, ErrExists
		}
		cur.Endpoint, cur.P256dh, cur.Auth = in.Endpoint, in.P256dh, in.Auth
		if in.UserAgent != "" {
			cur.UserAgent = in.UserAgent
		}
		if in.DeviceName != "" {
			cur.DeviceName = in.DeviceName
		}
		cur.UpdatedAt = now
	} else {
		count := 0
		for _, ps := range r.pushSubs {
			if ps.Address == in.Address {
				count++
			}
		}
		if maxPerAddress > 0 && count >= maxPerAddress {
			return PushSubscription{}, count, ErrPushLimit
		}
		if in.CreatedAt.IsZero() {
			in.CreatedAt = now
		}
		in.UpdatedAt = now
		cp := in
		r.pushSubs[cp.ID] = &cp
	}
	count := r.pushCountLocked(in.Address)
	r.saveLocked()
	return *r.pushSubs[in.ID], count, nil
}

func (r *Registry) pushCountLocked(addr string) int {
	n := 0
	for _, ps := range r.pushSubs {
		if ps.Address == addr {
			n++
		}
	}
	return n
}

// DeletePushSubscription 删除指定账号名下的一台设备订阅；删到零台时同时清理该账号的轮询凭据与游标。
func (r *Registry) DeletePushSubscription(id, address string) (int, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	addr := strings.ToLower(strings.TrimSpace(address))
	ps, ok := r.pushSubs[id]
	if !ok || (addr != "" && ps.Address != addr) {
		return 0, false
	}
	owner := ps.Address
	delete(r.pushSubs, id)
	left := r.pushCountLocked(owner)
	if left == 0 {
		delete(r.pushAccounts, owner)
	}
	r.saveLocked()
	return left, true
}

// ListPushSubscriptionsByAddress 返回某账号名下全部设备订阅。
func (r *Registry) ListPushSubscriptionsByAddress(addr string) []PushSubscription {
	r.mu.RLock()
	defer r.mu.RUnlock()
	addr = strings.ToLower(strings.TrimSpace(addr))
	out := make([]PushSubscription, 0)
	for _, ps := range r.pushSubs {
		if ps.Address == addr {
			out = append(out, *ps)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// CountPushSubscriptions 返回某账号当前订阅设备数。
func (r *Registry) CountPushSubscriptions(addr string) int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.pushCountLocked(strings.ToLower(strings.TrimSpace(addr)))
}

// DeletePushForAddress 清理某账号的全部推送订阅与轮询状态（删除账号时调用）。
func (r *Registry) DeletePushForAddress(addr string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	addr = strings.ToLower(strings.TrimSpace(addr))
	changed := false
	for id, ps := range r.pushSubs {
		if ps.Address == addr {
			delete(r.pushSubs, id)
			changed = true
		}
	}
	if _, ok := r.pushAccounts[addr]; ok {
		delete(r.pushAccounts, addr)
		changed = true
	}
	if changed {
		r.saveLocked()
	}
}

// PutPushAccount 保存/更新账号的推送轮询凭据；首次创建或 resetCursor=true 时把游标设为当前时间，只推送之后的新邮件。
func (r *Registry) PutPushAccount(addr, encSecret string, resetCursor bool) PushAccount {
	r.mu.Lock()
	defer r.mu.Unlock()
	addr = strings.ToLower(strings.TrimSpace(addr))
	now := time.Now().UTC()
	pa, ok := r.pushAccounts[addr]
	if !ok {
		pa = PushAccount{Address: addr, LastSeenAt: now}
	}
	if encSecret != "" {
		pa.Secret = encSecret
	}
	if resetCursor || pa.LastSeenAt.IsZero() {
		pa.LastSeenAt = now
	}
	pa.UpdatedAt = now
	r.pushAccounts[addr] = pa
	r.saveLocked()
	return pa
}

// GetPushAccount 读取账号推送轮询状态。
func (r *Registry) GetPushAccount(addr string) (PushAccount, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	pa, ok := r.pushAccounts[strings.ToLower(strings.TrimSpace(addr))]
	return pa, ok
}

// ListPushAccounts 返回全部开启推送的账号，供后台轮询器遍历。
func (r *Registry) ListPushAccounts() []PushAccount {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]PushAccount, 0, len(r.pushAccounts))
	for _, pa := range r.pushAccounts {
		out = append(out, pa)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	return out
}

// MutatePushAccount 在锁内更新账号轮询状态。
func (r *Registry) MutatePushAccount(addr string, fn func(*PushAccount)) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	addr = strings.ToLower(strings.TrimSpace(addr))
	pa, ok := r.pushAccounts[addr]
	if !ok {
		return false
	}
	fn(&pa)
	pa.UpdatedAt = time.Now().UTC()
	r.pushAccounts[addr] = pa
	r.saveLocked()
	return true
}

// ---------- 留痕与统计 ----------

// AppendAudit 追加一条操作留痕，超出上限时丢弃最旧记录。
func (r *Registry) AppendAudit(e Audit) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e.At.IsZero() {
		e.At = time.Now().UTC()
	}
	e.TenantID = tenantOrDefault(e.TenantID)
	if e.TenantID == defaultTenantID && e.Target != "" {
		e.TenantID = r.tenantForAuditLocked(e)
	}
	r.audit = append(r.audit, e)
	if len(r.audit) > r.auditMax {
		r.audit = r.audit[len(r.audit)-r.auditMax:]
	}
	r.saveLocked()
}

// ListAudit 返回最近的留痕，最新在前。
func (r *Registry) ListAudit(limit int) []Audit {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if limit <= 0 || limit > len(r.audit) {
		limit = len(r.audit)
	}
	out := make([]Audit, 0, limit)
	for i := len(r.audit) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, r.audit[i])
	}
	return out
}

// Stats 汇总登记簿规模，供健康检查与元信息接口展示。
func (r *Registry) Stats() (domains int, accounts int, pending int) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, d := range r.domains {
		if d.State != StateSynced {
			pending++
		}
	}
	for _, a := range r.accounts {
		if a.State != StateSynced {
			pending++
		}
	}
	return len(r.domains), len(r.accounts), pending
}

func normalizeStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		v := strings.ToLower(strings.TrimSpace(raw))
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func orDefault(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

func orDefaultState(v, def SyncState) SyncState {
	if v == "" {
		return def
	}
	return v
}

// ---------- 账号安全 / 登录事件（第 10 期） ----------

// GetAccountSecurity 读取账号安全设置；不存在时返回空结构（不落盘）。
func (r *Registry) GetAccountSecurity(addr string) (AccountSecurity, bool) {
	key := strings.ToLower(strings.TrimSpace(addr))
	r.mu.RLock()
	defer r.mu.RUnlock()
	sec, ok := r.security[key]
	if !ok {
		return AccountSecurity{}, false
	}
	cp := *sec
	cp.MFARecoveryHashes = append([]string(nil), sec.MFARecoveryHashes...)
	return cp, true
}

// MutateAccountSecurity 在写锁内原子更新账号安全设置。
func (r *Registry) MutateAccountSecurity(addr string, fn func(*AccountSecurity)) AccountSecurity {
	key := strings.ToLower(strings.TrimSpace(addr))
	r.mu.Lock()
	defer r.mu.Unlock()
	sec, ok := r.security[key]
	if !ok {
		sec = &AccountSecurity{Address: key}
		r.security[key] = sec
	}
	fn(sec)
	sec.Address = key
	sec.UpdatedAt = time.Now().UTC()
	cp := *sec
	cp.MFARecoveryHashes = append([]string(nil), sec.MFARecoveryHashes...)
	r.saveLocked()
	return cp
}

// DeleteAccountSecurity 删除账号安全设置与登录历史（删除账号时调用）。
func (r *Registry) DeleteAccountSecurity(addr string) {
	key := strings.ToLower(strings.TrimSpace(addr))
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.security, key)
	out := r.loginEvents[:0]
	for _, ev := range r.loginEvents {
		if ev.Address != key {
			out = append(out, ev)
		}
	}
	r.loginEvents = out
	r.saveLocked()
}

// AppendLoginEvent 记录一次成功登录，保留最近 1000 条。
func (r *Registry) AppendLoginEvent(ev LoginEvent) {
	ev.Address = strings.ToLower(strings.TrimSpace(ev.Address))
	if ev.At.IsZero() {
		ev.At = time.Now().UTC()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if ev.TenantID == "" {
		ev.TenantID = r.tenantOfAddressLocked(ev.Address)
	}
	r.loginEvents = append(r.loginEvents, ev)
	if len(r.loginEvents) > 1000 {
		r.loginEvents = r.loginEvents[len(r.loginEvents)-1000:]
	}
	r.saveLocked()
}

// ListLoginEvents 返回某账号（address 为空则全部）最近的登录事件，按时间倒序。
func (r *Registry) ListLoginEvents(address string, limit int) []LoginEvent {
	key := strings.ToLower(strings.TrimSpace(address))
	r.mu.RLock()
	defer r.mu.RUnlock()
	if limit <= 0 {
		limit = 50
	}
	out := make([]LoginEvent, 0, limit)
	for i := len(r.loginEvents) - 1; i >= 0 && len(out) < limit; i-- {
		ev := r.loginEvents[i]
		if key != "" && ev.Address != key {
			continue
		}
		out = append(out, ev)
	}
	return out
}

// AddressHasLoginHistory 判断该账号在本次登录之前是否有过成功登录记录。
func (r *Registry) AddressHasLoginHistory(address string) bool {
	key := strings.ToLower(strings.TrimSpace(address))
	r.mu.RLock()
	defer r.mu.RUnlock()
	for i := len(r.loginEvents) - 1; i >= 0; i-- {
		if r.loginEvents[i].Address == key {
			return true
		}
	}
	return false
}
