// 运维能力接口：发送队列管理与外发中继配置。
// 队列读写走引擎 x:QueuedMessage / x:Action；中继读写走 x:MtaRoute 与
// x:MtaOutboundStrategy，全部通过管理员 JMAP 凭据完成。

package httpapi

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/jmap"
	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
)

/* ---------------- 队列投递 ---------------- */

func (s *Server) handleQueueList(w http.ResponseWriter, r *http.Request, actor string) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	items, err := s.admin.ListQueued(r.Context(), q)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "count": len(items), "filter": q})
}

func (s *Server) handleQueueRetry(w http.ResponseWriter, r *http.Request, actor string) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "缺少队列邮件编号")
		return
	}
	if err := s.admin.RetryQueued(r.Context(), id); err != nil {
		apiError(w, err)
		return
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "queue.retry", Target: id, Result: "ok", Detail: "立即重试排队邮件",
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (s *Server) handleQueueCancel(w http.ResponseWriter, r *http.Request, actor string) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "缺少队列邮件编号")
		return
	}
	if err := s.admin.DestroyQueued(r.Context(), id); err != nil {
		apiError(w, err)
		return
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "queue.cancel", Target: id, Result: "ok", Detail: "取消排队邮件投递",
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (s *Server) queueAction(w http.ResponseWriter, r *http.Request, actor, action, detail string) {
	if err := s.admin.QueueAction(r.Context(), action); err != nil {
		apiError(w, err)
		return
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: strings.ToLower(action), Target: "mta-queue", Result: "ok", Detail: detail,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "action": action})
}

func (s *Server) handleQueuePause(w http.ResponseWriter, r *http.Request, actor string) {
	s.queueAction(w, r, actor, "PauseMtaQueue", "暂停 MTA 队列投递")
}

func (s *Server) handleQueueResume(w http.ResponseWriter, r *http.Request, actor string) {
	s.queueAction(w, r, actor, "ResumeMtaQueue", "恢复 MTA 队列投递")
}

/* ---------------- 外发中继 ---------------- */

type relaySaveReq struct {
	RouteID     string `json:"route_id"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Encryption  string `json:"encryption"`
	Username    string `json:"username"`
	Password    string `json:"password"`
	Description string `json:"description"`
	MakeDefault bool   `json:"make_default"`
}

type relayTestReq struct {
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Encryption string `json:"encryption"`
	Username   string `json:"username"`
	Password   string `json:"password"`
}

func (s *Server) handleRelayGet(w http.ResponseWriter, r *http.Request, actor string) {
	cfg, err := s.admin.GetRelay(r.Context())
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) handleRelaySave(w http.ResponseWriter, r *http.Request, actor string) {
	var in relaySaveReq
	if !decodeJSON(w, r, &in) {
		return
	}
	in.Host = strings.TrimSpace(in.Host)
	in.Username = strings.TrimSpace(in.Username)
	in.Encryption = strings.ToLower(strings.TrimSpace(in.Encryption))
	if in.Host == "" || strings.ContainsAny(in.Host, " \t\r\n/") {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "中继服务器主机名不正确")
		return
	}
	if in.Port < 1 || in.Port > 65535 {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "中继端口必须在 1–65535 之间")
		return
	}
	if in.Encryption != "ssl" && in.Encryption != "starttls" {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "加密方式只支持 SSL/TLS 或 STARTTLS")
		return
	}
	if in.Username == "" {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "中继用户名不能为空")
		return
	}

	cur, err := s.admin.GetRelay(r.Context())
	if err != nil {
		apiError(w, err)
		return
	}
	// 允许编辑当前路由且用户名未变时留空密码；新建或换用户名时必须重新提供密码。
	if in.Password == "" && (cur.RouteID == "" || strings.TrimSpace(in.RouteID) != cur.RouteID || in.Username != cur.Username) {
		writeErr(w, http.StatusBadRequest, "RELAY_PASSWORD_REQUIRED", "首次配置或修改中继用户名时必须填写密码")
		return
	}

	cfg, err := s.admin.SaveRelay(r.Context(), jmap.RelayInput{
		RouteID:     strings.TrimSpace(in.RouteID),
		Host:        in.Host,
		Port:        in.Port,
		Encryption:  in.Encryption,
		Username:    in.Username,
		Password:    in.Password,
		Description: in.Description,
		MakeDefault: in.MakeDefault,
	})
	if err != nil {
		apiError(w, err)
		return
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "relay.save", Target: cfg.Name, Result: "ok",
		Detail: fmt.Sprintf("%s:%d (%s)，默认中继=%v", cfg.Host, cfg.Port, cfg.Encryption, cfg.IsDefault),
	})
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) handleRelayTest(w http.ResponseWriter, r *http.Request, actor string) {
	var in relayTestReq
	if !decodeJSON(w, r, &in) {
		return
	}
	in.Host = strings.TrimSpace(in.Host)
	in.Username = strings.TrimSpace(in.Username)
	in.Encryption = strings.ToLower(strings.TrimSpace(in.Encryption))
	if in.Host == "" || strings.ContainsAny(in.Host, " \t\r\n/") || in.Port < 1 || in.Port > 65535 {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "中继服务器地址或端口不正确")
		return
	}
	if in.Encryption != "ssl" && in.Encryption != "starttls" {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "加密方式只支持 SSL/TLS 或 STARTTLS")
		return
	}
	if in.Username == "" || in.Password == "" {
		writeErr(w, http.StatusBadRequest, "RELAY_PASSWORD_REQUIRED", "测试连接需要填写用户名和密码")
		return
	}
	msg, err := testRelaySMTP(r.Context(), in)
	if err != nil {
		s.registry.AppendAudit(store.Audit{
			Actor: actor, Action: "relay.test", Target: in.Host, Result: "failed", Detail: err.Error(),
		})
		writeErr(w, http.StatusBadGateway, "RELAY_TEST_FAILED", err.Error())
		return
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "relay.test", Target: fmt.Sprintf("%s:%d", in.Host, in.Port), Result: "ok", Detail: msg,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": msg})
}

// testRelaySMTP 在网关侧直接建立 SMTP 会话并执行 EHLO + AUTH，用来验证
// 中继主机连通性、证书与账号密码是否可用（不会真正发信，也不验证发件人域名）。
func testRelaySMTP(ctx context.Context, in relayTestReq) (string, error) {
	addr := net.JoinHostPort(in.Host, strconv.Itoa(in.Port))
	deadline := time.Now().Add(10 * time.Second)
	dialer := &net.Dialer{Timeout: 8 * time.Second}
	tlsCfg := &tls.Config{ServerName: in.Host, MinVersion: tls.VersionTLS12}

	var conn net.Conn
	var err error
	if in.Encryption == "ssl" {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return "", fmt.Errorf("连接 %s 失败：%v", addr, trimErr(err.Error()))
	}
	defer conn.Close()
	_ = conn.SetDeadline(deadline)

	c, err := smtp.NewClient(conn, in.Host)
	if err != nil {
		return "", fmt.Errorf("SMTP 握手失败：%v", trimErr(err.Error()))
	}
	defer c.Close()

	if in.Encryption == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return "", fmt.Errorf("服务器未提供 STARTTLS，请改用 SSL/TLS 或更换端口")
		}
		if err := c.StartTLS(tlsCfg); err != nil {
			return "", fmt.Errorf("STARTTLS 握手失败：%v", trimErr(err.Error()))
		}
	}
	if ok, _ := c.Extension("AUTH"); !ok {
		return "", fmt.Errorf("服务器未提供 AUTH 认证能力")
	}
	if err := c.Auth(smtp.PlainAuth("", in.Username, in.Password, in.Host)); err != nil {
		return "", fmt.Errorf("认证失败：%v", trimErr(err.Error()))
	}
	_ = c.Quit()
	return "SMTP 连接与认证成功（未实际发信，请确认中继允许以本域地址作为发件人）", nil
}

func trimErr(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > 240 {
		s = s[:240] + "…"
	}
	return s
}
