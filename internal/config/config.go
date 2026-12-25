// Package config 读取网关运行参数：全部来自环境变量，便于 systemd 与私有化交付。
package config

import (
	"log"
	"os"
	"strconv"
	"strings"
)

// Config 是网关的最小配置集。引擎地址为空时网关仍可启动，只提供静态前端与健康检查。
type Config struct {
	Listen    string // 监听地址，如 127.0.0.1:18444
	EngineURL string // 邮件引擎根地址，如 http://127.0.0.1:8080
	Brand     string // 品牌标识：决定前端读取的品牌包
	Version   string // 构建版本
	Secret    string // 会话签名密钥；为空则启动时随机生成（重启后会话失效）
	// EngineAccount 是引擎侧管理对象所属的 accountId。为空时管理调用会被引擎拒绝，
	// 但域名与账号的本地登记、界面展示不受影响。
	EngineAccount string
	// EngineUser / EnginePass 是管理侧调用引擎 JMAP 对象时使用的管理员凭据（Basic 认证）。
	// 只通过进程环境注入，不落盘到代码仓库；为空时管理接口会收到引擎 401。
	EngineUser string
	EnginePass string
	// StateFile 是域名/账号登记簿的持久化文件路径；为空时仅保存在内存。
	StateFile string
	// DBURL 是 PostgreSQL 连接串（可选）。配置后登记簿以 PostgreSQL JSONB 快照为主存储，
	// 首次启用会把现有 StateFile 自动导入数据库。
	DBURL   string
	DevMode bool // 开发模式：放宽静态资源缓存
	// 第 7 期：超大附件中转站与公开链接
	CloudDir      string // 本地云盘目录（默认 cloud-data）
	CloudMaxBytes int64  // 单个超大附件上限，默认 2 GiB
	CloudTTLHours int    // 提取链接有效期（小时），默认 168
	PublicURL     string // 对外访问基地址，如 https://mail.ysdv.cn；为空时按请求 Host/Proto 推断
	// 对象存储（S3/MinIO）配置：IM_CLOUD_BACKEND=local|s3
	CloudBackend string
	S3Endpoint   string
	S3Region     string
	S3Bucket     string
	S3AccessKey  string
	S3SecretKey  string
	S3PathStyle  bool
	// 第 8 期：PWA Web Push（VAPID）。Public/Private 为空时自动生成并持久化到 VAPIDKeyFile。
	VAPIDPublicKey  string
	VAPIDPrivateKey string
	VAPIDSubject    string
	VAPIDKeyFile    string
	PushPollSeconds int
	// PushAllowInsecure 仅用于本机冒烟测试：允许 http://127.0.0.1 测试推送端点。生产默认关闭。
	PushAllowInsecure bool
	// 第 10 期：企业身份与接入安全（OIDC SSO / 强制 HTTPS / MTA-STS）
	OIDCIssuer       string
	OIDCClientID     string
	OIDCClientSecret string
	OIDCRedirectURL  string
	OIDCScopes       string
	OIDCLabel        string
	ForceHTTPS       bool
	MTASTSMode       string
	MTASTSMX         string
	MTASTSMaxAge     int
	// 第 11 期（企业能力第 2 阶段）：只读邮件归档、eDiscovery 与留存策略
	ArchiveEnabled         bool
	ArchiveDir             string
	ArchivePollSeconds     int
	ArchiveRetentionYears  int
	ArchiveMaxMessageBytes int64
	// 公开演示模式：只允许固定演示凭据登录，演示会话禁止所有写操作（前端模拟，后端拒绝落库）。
	DemoMode bool
	DemoUser string
	DemoPass string
}

func Load() Config {
	return Config{
		Listen:                 env("IM_LISTEN", "127.0.0.1:18444"),
		EngineURL:              strings.TrimRight(env("IM_ENGINE_URL", ""), "/"),
		Brand:                  env("IM_BRAND", "immutera"),
		Version:                env("IM_VERSION", "1.10.0"),
		Secret:                 env("IM_SECRET", ""),
		EngineAccount:          env("IM_ENGINE_ACCOUNT", ""),
		EngineUser:             env("IM_ENGINE_USER", ""),
		EnginePass:             env("IM_ENGINE_PASS", ""),
		StateFile:              env("IM_STATE_FILE", "/var/lib/immutera-mail/registry.json"),
		DBURL:                  strings.TrimSpace(env("IM_DB_URL", "")),
		DevMode:                envBool("IM_DEV", false),
		CloudDir:               env("IM_CLOUD_DIR", "/var/lib/immutera-mail/cloud"),
		CloudMaxBytes:          int64(envInt("IM_CLOUD_MAX_BYTES", 2<<30)),
		CloudTTLHours:          envInt("IM_CLOUD_TTL_HOURS", 168),
		PublicURL:              strings.TrimRight(env("IM_PUBLIC_URL", ""), "/"),
		CloudBackend:           strings.ToLower(env("IM_CLOUD_BACKEND", "local")),
		S3Endpoint:             strings.TrimRight(env("IM_S3_ENDPOINT", ""), "/"),
		S3Region:               env("IM_S3_REGION", "us-east-1"),
		S3Bucket:               env("IM_S3_BUCKET", ""),
		S3AccessKey:            env("IM_S3_ACCESS_KEY", ""),
		S3SecretKey:            env("IM_S3_SECRET_KEY", ""),
		S3PathStyle:            envBool("IM_S3_PATH_STYLE", true),
		VAPIDPublicKey:         strings.TrimSpace(env("IM_VAPID_PUBLIC_KEY", "")),
		VAPIDPrivateKey:        strings.TrimSpace(env("IM_VAPID_PRIVATE_KEY", "")),
		VAPIDSubject:           strings.TrimSpace(env("IM_VAPID_SUBJECT", "mailto:noreply@ysdv.cn")),
		VAPIDKeyFile:           strings.TrimSpace(env("IM_VAPID_KEY_FILE", "")),
		PushPollSeconds:        envInt("IM_PUSH_POLL_SECONDS", 8),
		PushAllowInsecure:      envBool("IM_PUSH_ALLOW_INSECURE", false),
		OIDCIssuer:             strings.TrimRight(strings.TrimSpace(env("IM_OIDC_ISSUER", "")), "/"),
		OIDCClientID:           strings.TrimSpace(env("IM_OIDC_CLIENT_ID", "")),
		OIDCClientSecret:       env("IM_OIDC_CLIENT_SECRET", ""),
		OIDCRedirectURL:        strings.TrimRight(strings.TrimSpace(env("IM_OIDC_REDIRECT_URL", "")), "/"),
		OIDCScopes:             strings.TrimSpace(env("IM_OIDC_SCOPES", "openid email profile")),
		OIDCLabel:              env("IM_OIDC_LABEL", "企业 SSO 登录"),
		ForceHTTPS:             envBool("IM_FORCE_HTTPS", false),
		MTASTSMode:             strings.TrimSpace(env("IM_MTA_STS_MODE", "testing")),
		MTASTSMX:               strings.TrimSpace(env("IM_MTA_STS_MX", "")),
		MTASTSMaxAge:           envInt("IM_MTA_STS_MAX_AGE", 86400),
		ArchiveEnabled:         envBool("IM_ARCHIVE_ENABLED", true),
		ArchiveDir:             env("IM_ARCHIVE_DIR", "/var/lib/immutera-mail/archive"),
		ArchivePollSeconds:     envInt("IM_ARCHIVE_POLL_SECONDS", 20),
		ArchiveRetentionYears:  envInt("IM_ARCHIVE_RETENTION_YEARS", 5),
		ArchiveMaxMessageBytes: int64(envInt("IM_ARCHIVE_MAX_MESSAGE_BYTES", 64<<20)),
		DemoMode:               envBool("IM_DEMO_MODE", false),
		DemoUser:               strings.ToLower(strings.TrimSpace(env("IM_DEMO_USER", "admin@mail.ysdv.cn"))),
		DemoPass:               env("IM_DEMO_PASS", "admin"),
	}
}

func env(k, def string) string {
	if v, ok := os.LookupEnv(k); ok && v != "" {
		return v
	}
	return def
}

func envBool(k string, def bool) bool {
	raw, ok := os.LookupEnv(k)
	if !ok || strings.TrimSpace(raw) == "" {
		return def
	}
	v, err := strconv.ParseBool(strings.TrimSpace(raw))
	if err != nil {
		log.Printf("[config] %s=%q 不是有效布尔值，按默认值 %v 处理", k, raw, def)
		return def
	}
	return v
}

func envInt(k string, def int) int {
	v := os.Getenv(k)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return def
	}
	return n
}
