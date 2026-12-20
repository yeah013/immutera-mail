// 共享邮箱：独立引擎账号 + 网关侧成员角色矩阵 + 操作留痕。
package httpapi

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/jmap"
	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
	"gitee.com/l-zhiyuan/immutera-mail/internal/validate"
)

// isAdmin 判断操作人是否为系统管理员（部署时配置的引擎管理员账号）。
func (s *Server) isAdmin(actor string) bool {
	admin := strings.ToLower(strings.TrimSpace(s.admin.User))
	if admin == "" {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(actor), admin)
}

// requireAdmin 在非管理员访问管理接口时返回 403。
func (s *Server) requireAdmin(w http.ResponseWriter, actor string) bool {
	if s.isAdmin(actor) {
		return true
	}
	writeErr(w, http.StatusForbidden, "FORBIDDEN", "仅管理员可以执行该操作")
	return false
}

func (s *Server) sharedKey() []byte {
	sum := sha256.Sum256(append([]byte("immutera-mail.shared-mailbox.v1:"), s.secret...))
	return sum[:]
}

// encryptSecret 用 IM_SECRET 派生密钥对共享账号引擎密码做 AES-GCM 加密。
func (s *Server) encryptSecret(plain string) (string, error) {
	block, err := aes.NewCipher(s.sharedKey())
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nil, nonce, []byte(plain), []byte("immutera-shared-mailbox"))
	return base64.RawStdEncoding.EncodeToString(append(nonce, sealed...)), nil
}

// decryptSecret 还原共享账号引擎密码。
func (s *Server) decryptSecret(enc string) (string, error) {
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimSpace(enc))
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(s.sharedKey())
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("ciphertext too short")
	}
	nonce, ciphertext := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ciphertext, []byte("immutera-shared-mailbox"))
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// randomStrongPassword 生成共享账号的引擎密码；成员不需要知道它，只通过网关访问。
func randomStrongPassword() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "Sh-" + hex.EncodeToString(buf) + "!Aa9", nil
}

// sharedMailboxView 是共享邮箱对外展示结构，绝不包含引擎密码密文。
type sharedMailboxView struct {
	Address     string               `json:"address"`
	DisplayName string               `json:"display_name"`
	Description string               `json:"description,omitempty"`
	Members     []store.SharedMember `json:"members"`
	Role        string               `json:"role,omitempty"`
	CreatedAt   time.Time            `json:"created_at"`
	UpdatedAt   time.Time            `json:"updated_at"`
}

func sharedView(m store.SharedMailbox, role string) sharedMailboxView {
	members := m.Members
	if members == nil {
		members = []store.SharedMember{}
	}
	return sharedMailboxView{
		Address: m.Address, DisplayName: m.DisplayName, Description: m.Description,
		Members: members, Role: role, CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt,
	}
}

type sharedMemberReq struct {
	Address string `json:"address"`
	Role    string `json:"role"`
}

type sharedMailboxCreateReq struct {
	Address     string            `json:"address"`
	DisplayName string            `json:"display_name"`
	Description string            `json:"description"`
	Members     []sharedMemberReq `json:"members"`
	QuotaBytes  int64             `json:"quota_bytes"`
}

type sharedMailboxPatchReq struct {
	DisplayName *string            `json:"display_name"`
	Description *string            `json:"description"`
	Members     *[]sharedMemberReq `json:"members"`
}

func (s *Server) normalizeSharedMembers(raw []sharedMemberReq, sharedAddr string) ([]store.SharedMember, error) {
	if len(raw) > 200 {
		return nil, &validate.FieldError{Field: "members", Message: "单个共享邮箱最多委派 200 位成员"}
	}
	seen := make(map[string]bool, len(raw))
	out := make([]store.SharedMember, 0, len(raw))
	for _, item := range raw {
		addr, err := validate.Address(item.Address)
		if err != nil {
			return nil, err
		}
		role := strings.ToLower(strings.TrimSpace(item.Role))
		if role != "readonly" && role != "reply" && role != "send" {
			return nil, &validate.FieldError{Field: "members", Message: "成员权限只能是 readonly（只读）/ reply（可回复）/ send（可代发）"}
		}
		if addr == sharedAddr {
			return nil, &validate.FieldError{Field: "members", Message: "共享邮箱本身不能作为委派成员"}
		}
		if _, ok := s.registry.GetAccount(addr); !ok {
			return nil, &validate.FieldError{Field: "members", Message: "成员必须是本系统已开设的账号：" + addr}
		}
		if seen[addr] {
			continue
		}
		seen[addr] = true
		out = append(out, store.SharedMember{Address: addr, Role: role})
	}
	return out, nil
}

// handleSharedMailboxList 列出全部共享邮箱（管理员）。
func (s *Server) handleSharedMailboxList(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.requireAdmin(w, actor) {
		return
	}
	items := s.registry.ListSharedMailboxes()
	views := make([]sharedMailboxView, 0, len(items))
	for _, m := range items {
		views = append(views, sharedView(m, ""))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": views, "count": len(views)})
}

// handleSharedMailboxMine 返回当前登录用户被委派的共享邮箱，供 Webmail 切换使用。
func (s *Server) handleSharedMailboxMine(w http.ResponseWriter, r *http.Request, actor string) {
	items := s.registry.ListSharedMailboxes()
	views := make([]sharedMailboxView, 0)
	for _, m := range items {
		role, ok := s.registry.SharedRole(m.Address, actor)
		if !ok {
			continue
		}
		views = append(views, sharedView(m, role))
	}
	writeJSON(w, http.StatusOK, map[string]any{"actor": actor, "items": views, "count": len(views)})
}

// handleSharedMailboxCreate 创建共享邮箱：引擎里落一个独立账号，密码随机生成并加密保存。
func (s *Server) handleSharedMailboxCreate(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.requireAdmin(w, actor) {
		return
	}
	var in sharedMailboxCreateReq
	if !decodeJSON(w, r, &in) {
		return
	}
	addr, err := validate.Address(in.Address)
	if err != nil {
		apiError(w, err)
		return
	}
	at := strings.LastIndex(addr, "@")
	if _, ok := s.registry.GetDomain(addr[at+1:]); !ok {
		apiError(w, store.ErrDomainMissing)
		return
	}
	if _, ok := s.registry.GetAccount(addr); ok {
		apiError(w, store.ErrExists)
		return
	}
	if _, ok := s.registry.GetSharedMailbox(addr); ok {
		apiError(w, store.ErrExists)
		return
	}
	display, err := validate.DisplayName(in.DisplayName)
	if err != nil {
		apiError(w, err)
		return
	}
	if strings.TrimSpace(display) == "" {
		display = addr
	}
	desc := strings.TrimSpace(in.Description)
	if len([]rune(desc)) > 200 {
		apiError(w, &validate.FieldError{Field: "description", Message: "说明不能超过 200 个字符"})
		return
	}
	members, err := s.normalizeSharedMembers(in.Members, addr)
	if err != nil {
		apiError(w, err)
		return
	}
	quota := in.QuotaBytes
	if quota == 0 {
		quota = defaultQuota
	}
	if err := validate.QuotaBytes(quota); err != nil {
		apiError(w, err)
		return
	}
	pwd, err := randomStrongPassword()
	if err != nil {
		apiError(w, err)
		return
	}
	enc, err := s.encryptSecret(pwd)
	if err != nil {
		apiError(w, err)
		return
	}
	if err := s.admin.CreateAccount(r.Context(), addr, display, pwd, quota); err != nil {
		apiError(w, err)
		return
	}
	saved, err := s.registry.UpsertSharedMailbox(store.SharedMailbox{
		Address: addr, DisplayName: display, Description: desc, Secret: enc, Members: members,
	})
	if err != nil {
		_ = s.admin.DestroyAccount(r.Context(), addr) // 本地登记失败时回滚引擎账号
		apiError(w, err)
		return
	}
	roleDetail := "初始成员 " + itoa(len(members)) + " 人"
	if len(members) == 0 {
		roleDetail = "未委派成员"
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "shared_mailbox.create", Target: addr, Result: "synced", Detail: display + "，" + roleDetail,
	})
	writeJSON(w, http.StatusCreated, sharedView(saved, ""))
}

// handleSharedMailboxPatch 修改共享邮箱显示名、说明或成员权限矩阵。
func (s *Server) handleSharedMailboxPatch(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.requireAdmin(w, actor) {
		return
	}
	addr, err := validate.Address(r.PathValue("address"))
	if err != nil {
		apiError(w, err)
		return
	}
	cur, ok := s.registry.GetSharedMailbox(addr)
	if !ok {
		apiError(w, store.ErrNotFound)
		return
	}
	var in sharedMailboxPatchReq
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.DisplayName != nil {
		display, err := validate.DisplayName(*in.DisplayName)
		if err != nil {
			apiError(w, err)
			return
		}
		if strings.TrimSpace(display) == "" {
			display = cur.Address
		}
		cur.DisplayName = display
	}
	if in.Description != nil {
		desc := strings.TrimSpace(*in.Description)
		if len([]rune(desc)) > 200 {
			apiError(w, &validate.FieldError{Field: "description", Message: "说明不能超过 200 个字符"})
			return
		}
		cur.Description = desc
	}
	if in.Members != nil {
		members, err := s.normalizeSharedMembers(*in.Members, addr)
		if err != nil {
			apiError(w, err)
			return
		}
		cur.Members = members
	}
	if err := s.admin.UpdateAccount(r.Context(), addr, map[string]any{"description": cur.DisplayName}); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
		apiError(w, err)
		return
	}
	saved, err := s.registry.UpsertSharedMailbox(cur)
	if err != nil {
		apiError(w, err)
		return
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "shared_mailbox.update", Target: addr, Result: "ok", Detail: "成员 " + itoa(len(saved.Members)) + " 人",
	})
	writeJSON(w, http.StatusOK, sharedView(saved, ""))
}

// handleSharedMailboxDelete 删除共享邮箱：先销毁引擎账号，再清理本地登记。
func (s *Server) handleSharedMailboxDelete(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.requireAdmin(w, actor) {
		return
	}
	addr, err := validate.Address(r.PathValue("address"))
	if err != nil {
		apiError(w, err)
		return
	}
	if _, ok := s.registry.GetSharedMailbox(addr); !ok {
		apiError(w, store.ErrNotFound)
		return
	}
	if err := s.admin.DestroyAccount(r.Context(), addr); err != nil {
		if !errors.Is(err, jmap.ErrNoEngine) && !errors.Is(err, jmap.ErrNotFoundOnEngine) {
			apiError(w, err)
			return
		}
	}
	if err := s.registry.DeleteSharedMailbox(addr); err != nil {
		apiError(w, err)
		return
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "shared_mailbox.delete", Target: addr, Result: "ok",
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "address": addr})
}

// handleSharedMailboxAudit 返回该共享邮箱的发送留痕；管理员或该邮箱成员可查看。
func (s *Server) handleSharedMailboxAudit(w http.ResponseWriter, r *http.Request, actor string) {
	addr, err := validate.Address(r.PathValue("address"))
	if err != nil {
		apiError(w, err)
		return
	}
	if _, ok := s.registry.GetSharedMailbox(addr); !ok {
		apiError(w, store.ErrNotFound)
		return
	}
	if _, member := s.registry.SharedRole(addr, actor); !member && !s.isAdmin(actor) {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", "无权查看该共享邮箱的操作记录")
		return
	}
	items := s.registry.ListAuditByTarget("shared_mail.send", addr, 200)
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "count": len(items), "mailbox": addr})
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	buf := [20]byte{}
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
