// Package config 读取网关运行参数：全部来自环境变量，便于 systemd 与私有化交付。
package config

import (
	"os"
	"strings"
)

// Config 是网关的最小配置集。引擎地址为空时网关仍可启动，只提供静态前端与健康检查。
type Config struct {
	Listen    string // 监听地址，如 :8443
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
	DevMode   bool // 开发模式：放宽静态资源缓存
}

func Load() Config {
	return Config{
		Listen:        env("IM_LISTEN", ":8443"),
		EngineURL:     strings.TrimRight(env("IM_ENGINE_URL", ""), "/"),
		Brand:         env("IM_BRAND", "immutera"),
		Version:       env("IM_VERSION", "0.6.0-m2"),
		Secret:        env("IM_SECRET", ""),
		EngineAccount: env("IM_ENGINE_ACCOUNT", ""),
		EngineUser:    env("IM_ENGINE_USER", ""),
		EnginePass:    env("IM_ENGINE_PASS", ""),
		StateFile:     env("IM_STATE_FILE", ""),
		DevMode:       env("IM_DEV", "") == "1",
	}
}

func env(k, def string) string {
	if v, ok := os.LookupEnv(k); ok && v != "" {
		return v
	}
	return def
}
