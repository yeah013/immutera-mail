// 企业能力第 2 阶段：邮件归档与合规留存（Archiving / eDiscovery）。
//
// 归档器在后台以各账号凭据轮询引擎邮箱，把收发邮件旁路复制到独立的只追加
// 归档库：原始 RFC822 按 SHA-256 内容寻址落盘，元数据与检索索引写入 PostgreSQL。
// 员工删除邮箱里的邮件不会影响归档；审计员/管理员可跨邮箱全文检索、下载原文和导出。
package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/archive"
	"gitee.com/l-zhiyuan/immutera-mail/internal/jmap"
	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
)

const (
	archivePageSize      = 100
	archiveMaxPages      = 200
	defaultRetentionYear = 5
	maxArchiveExportRows = 5000
)

type archiveAccountStatus struct {
	Address     string    `json:"address"`
	TenantID    string    `json:"tenant_id"`
	Kind        string    `json:"kind"` // account / shared
	State       string    `json:"state"`
	Message     string    `json:"message,omitempty"`
	LastSyncAt  time.Time `json:"last_sync_at,omitempty"`
	NewMessages int       `json:"new_messages,omitempty"`
}

type archiveTarget struct {
	Address       string
	TenantID      string
	Kind          string
	Secret        string // 已加密的引擎凭据或共享邮箱密钥
	PlainPassword string // 仅用于引擎内置管理员账号（来自进程环境，不落盘）
	Disabled      bool
	Display       string
}

type archiveSyncSummary struct {
	StartedAt  time.Time              `json:"started_at"`
	FinishedAt time.Time              `json:"finished_at"`
	Accounts   int                    `json:"accounts"`
	Archived   int                    `json:"archived"`
	Skipped    int                    `json:"skipped"`
	Errors     int                    `json:"errors"`
	Items      []archiveAccountStatus `json:"items"`
}

type archiveScope struct {
	Actor    string
	Super    bool
	TenantID string
	CanWrite bool
}

// archiveScope 判断操作人是否可访问归档：平台管理员、租户管理员、以及角色为 auditor 的合规审计员。
// 审计员只读（检索 / 导出 / 下载原文），不能修改留存策略或法务保留标记。
func (s *Server) archiveScope(actor string) (archiveScope, bool) {
	actor = strings.ToLower(strings.TrimSpace(actor))
	if s.isAdmin(actor) {
		return archiveScope{Actor: actor, Super: true, TenantID: "", CanWrite: true}, true
	}
	acct, ok := s.registry.GetAccount(actor)
	if !ok || acct.Disabled {
		return archiveScope{}, false
	}
	if acct.Role != "admin" && acct.Role != "auditor" {
		return archiveScope{}, false
	}
	tid := s.registry.TenantOfActor(actor)
	if t, ok := s.registry.GetTenant(tid); !ok || t.Status != "active" {
		return archiveScope{}, false
	}
	return archiveScope{Actor: actor, TenantID: tid, CanWrite: acct.Role == "admin"}, true
}

func (s *Server) requireArchiveAccess(w http.ResponseWriter, actor string) (archiveScope, bool) {
	sc, ok := s.archiveScope(actor)
	if !ok {
		writeErr(w, http.StatusForbidden, "ARCHIVE_FORBIDDEN", "仅管理员或合规审计员可以访问邮件归档")
		return archiveScope{}, false
	}
	return sc, true
}

func (s *Server) archiveMaxBytes() int64 {
	if s.cfg.ArchiveMaxMessageBytes > 0 {
		return s.cfg.ArchiveMaxMessageBytes
	}
	return 64 << 20
}

func (s *Server) archiveRetentionDefault() int {
	n := s.cfg.ArchiveRetentionYears
	if n <= 0 {
		n = defaultRetentionYear
	}
	if n > 10 {
		n = 10
	}
	return n
}

func (s *Server) startArchivePoller() {
	sec := s.cfg.ArchivePollSeconds
	if sec <= 0 {
		sec = 20
	}
	go func() {
		// 启动后先等引擎与网关就绪，再跑首轮采集与留存清理。
		time.Sleep(5 * time.Second)
		s.archiveCycle()
		tick := time.NewTicker(time.Duration(sec) * time.Second)
		defer tick.Stop()
		for range tick.C {
			s.archiveCycle()
		}
	}()
	go func() {
		t := time.NewTicker(6 * time.Hour)
		defer t.Stop()
		for range t.C {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			s.runArchiveRetention(ctx)
			cancel()
		}
	}()
}

func (s *Server) archiveCycle() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	s.runArchiveSync(ctx, "")
}

func (s *Server) archiveTargets(tenantID string) []archiveTarget {
	var out []archiveTarget
	for _, a := range s.registry.ListAccounts("") {
		tid := s.registry.TenantOfAddress(a.Address)
		if tenantID != "" && tid != tenantID {
			continue
		}
		sec, _ := s.registry.GetAccountSecurity(a.Address)
		out = append(out, archiveTarget{
			Address: strings.ToLower(a.Address), TenantID: tid, Kind: "account",
			Secret: sec.EngineSecret, Disabled: a.Disabled, Display: a.DisplayName,
		})
	}
	for _, m := range s.registry.ListSharedMailboxes() {
		tid := m.TenantID
		if tid == "" {
			tid = s.registry.TenantOfAddress(m.Address)
		}
		if tenantID != "" && tid != tenantID {
			continue
		}
		out = append(out, archiveTarget{
			Address: strings.ToLower(m.Address), TenantID: tid, Kind: "shared",
			Secret: m.Secret, Display: m.DisplayName,
		})
	}
	// 引擎内置管理员通常直接创建在 Stalwart 侧、不在网关登记簿中；用进程内的引擎管理凭据一并归档。
	adminAddr := strings.ToLower(strings.TrimSpace(s.cfg.EngineUser))
	if adminAddr != "" && s.cfg.EnginePass != "" {
		seen := false
		for _, t := range out {
			if t.Address == adminAddr {
				seen = true
				break
			}
		}
		if !seen {
			tid := s.registry.TenantOfAddress(adminAddr)
			if tenantID == "" || tid == tenantID {
				out = append(out, archiveTarget{
					Address: adminAddr, TenantID: tid, Kind: "account",
					PlainPassword: s.cfg.EnginePass, Display: "系统管理员",
				})
			}
		}
	}
	return out
}

func (s *Server) setArchiveAccountStatus(st archiveAccountStatus) {
	s.archiveStateMu.Lock()
	defer s.archiveStateMu.Unlock()
	if s.archiveAccounts == nil {
		s.archiveAccounts = map[string]archiveAccountStatus{}
	}
	s.archiveAccounts[strings.ToLower(st.Address)] = st
}

func (s *Server) archiveAccountStatuses(tenantID string) []archiveAccountStatus {
	targets := s.archiveTargets(tenantID)
	s.archiveStateMu.Lock()
	saved := make(map[string]archiveAccountStatus, len(s.archiveAccounts))
	for k, v := range s.archiveAccounts {
		saved[k] = v
	}
	s.archiveStateMu.Unlock()
	out := make([]archiveAccountStatus, 0, len(targets))
	for _, t := range targets {
		st, ok := saved[t.Address]
		if !ok {
			st = archiveAccountStatus{Address: t.Address, TenantID: t.TenantID, Kind: t.Kind, State: "idle", Message: "等待首轮同步"}
			if strings.TrimSpace(t.Secret) == "" && t.PlainPassword == "" {
				st.State = "pending_credentials"
				st.Message = "账号尚未由网关托管密码，登录一次或管理员重置密码后自动纳入归档"
			}
		}
		if t.Disabled {
			st.Message = strings.TrimSpace(st.Message + " · 账号已停用")
		}
		out = append(out, st)
	}
	return out
}

func (s *Server) runArchiveSync(ctx context.Context, tenantID string) archiveSyncSummary {
	s.archiveMu.Lock()
	defer s.archiveMu.Unlock()
	started := time.Now().UTC()
	summary := archiveSyncSummary{StartedAt: started, Items: []archiveAccountStatus{}}
	targets := s.archiveTargets(tenantID)
	summary.Accounts = len(targets)
	for _, t := range targets {
		st := s.syncArchiveTarget(ctx, t, &summary)
		s.setArchiveAccountStatus(st)
		summary.Items = append(summary.Items, st)
	}
	summary.FinishedAt = time.Now().UTC()
	s.archiveStateMu.Lock()
	s.archiveLastSync = summary.FinishedAt
	msg := fmt.Sprintf("同步 %d 个邮箱，新归档 %d 封", summary.Accounts, summary.Archived)
	if summary.Skipped > 0 {
		msg += fmt.Sprintf("，跳过 %d 个", summary.Skipped)
	}
	if summary.Errors > 0 {
		msg += fmt.Sprintf("，失败 %d 次", summary.Errors)
	}
	s.archiveLastResult = msg
	s.archiveStateMu.Unlock()
	if summary.Archived > 0 || summary.Errors > 0 {
		log.Printf("[archive] %s", msg)
	}
	return summary
}

func (s *Server) syncArchiveTarget(ctx context.Context, t archiveTarget, summary *archiveSyncSummary) archiveAccountStatus {
	st := archiveAccountStatus{Address: t.Address, TenantID: t.TenantID, Kind: t.Kind, LastSyncAt: time.Now().UTC()}
	pwd := t.PlainPassword
	if pwd == "" {
		if strings.TrimSpace(t.Secret) == "" {
			st.State = "pending_credentials"
			st.Message = "账号尚未由网关托管密码，登录一次或管理员重置密码后自动纳入归档"
			summary.Skipped++
			return st
		}
		var err error
		pwd, err = s.decryptSecret(t.Secret)
		if err != nil {
			st.State = "error"
			st.Message = "凭据无法解密：" + err.Error()
			summary.Errors++
			return st
		}
	}
	svc, err := jmap.NewMailService(ctx, s.cfg.EngineURL, t.Address, pwd)
	if err != nil {
		st.State = "error"
		st.Message = "连接邮件引擎失败：" + describe(err)
		summary.Errors++
		return st
	}
	boxes, err := svc.Mailboxes(ctx)
	if err != nil {
		st.State = "error"
		st.Message = "读取邮箱文件夹失败：" + describe(err)
		summary.Errors++
		return st
	}
	newCount, errCount := 0, 0
	var firstErr string
	for _, box := range boxes {
		if box.Role == "drafts" || box.Total == 0 {
			continue
		}
		n, e, msg := s.syncArchiveMailbox(ctx, svc, t, box)
		newCount += n
		errCount += e
		if firstErr == "" && msg != "" {
			firstErr = msg
		}
	}
	summary.Archived += newCount
	st.NewMessages = newCount
	if errCount > 0 {
		summary.Errors += errCount
		st.State = "error"
		if firstErr != "" {
			st.Message = fmt.Sprintf("新归档 %d 封，失败 %d 次：%s", newCount, errCount, firstErr)
		} else {
			st.Message = fmt.Sprintf("新归档 %d 封，失败 %d 次", newCount, errCount)
		}
		return st
	}
	st.State = "ok"
	if newCount > 0 {
		st.Message = fmt.Sprintf("本次新归档 %d 封", newCount)
	} else {
		st.Message = "已是最新"
	}
	return st
}

func (s *Server) syncArchiveMailbox(ctx context.Context, svc *jmap.MailService, t archiveTarget, box jmap.Mailbox) (newCount, errCount int, firstErr string) {
	for page := 0; page < archiveMaxPages; page++ {
		ids, _, err := svc.QueryEmails(ctx, box.ID, "", archivePageSize, page*archivePageSize, false)
		if err != nil {
			return newCount, errCount + 1, "查询邮件失败：" + describe(err)
		}
		if len(ids) == 0 {
			break
		}
		known := 0
		for _, id := range ids {
			exists, err := s.archiveRepo.Exists(ctx, t.Address, id)
			if err != nil {
				errCount++
				if firstErr == "" {
					firstErr = "查询归档索引失败：" + describe(err)
				}
				continue
			}
			if exists {
				known++
				continue
			}
			if err := s.archiveOneMessage(ctx, svc, t, box, id); err != nil {
				errCount++
				if firstErr == "" {
					firstErr = describe(err)
				}
				continue
			}
			newCount++
		}
		// 当前页全部已在归档库中，说明更新的邮件也都处理过，无需再翻更早的页。
		if known == len(ids) || len(ids) < archivePageSize {
			break
		}
	}
	return newCount, errCount, firstErr
}

var archiveHTMLTags = regexp.MustCompile(`(?is)<script.*?</script>|<style.*?</style>|<[^>]+>`)

func stripHTMLText(in string) string {
	if in == "" {
		return ""
	}
	text := archiveHTMLTags.ReplaceAllString(in, " ")
	text = html.UnescapeString(text)
	return strings.Join(strings.Fields(text), " ")
}

func addrStrings(list []jmap.Address) []string {
	out := make([]string, 0, len(list))
	seen := map[string]bool{}
	for _, a := range list {
		email := strings.TrimSpace(strings.ToLower(a.Email))
		if email == "" || seen[email] {
			continue
		}
		seen[email] = true
		if name := strings.TrimSpace(a.Name); name != "" {
			out = append(out, name+" <"+email+">")
		} else {
			out = append(out, email)
		}
	}
	return out
}

func addrEmails(list []jmap.Address) []string {
	out := make([]string, 0, len(list))
	for _, a := range list {
		if e := strings.TrimSpace(strings.ToLower(a.Email)); e != "" {
			out = append(out, e)
		}
	}
	return out
}

func containsFold(list []string, target string) bool {
	for _, v := range list {
		if strings.EqualFold(v, target) {
			return true
		}
	}
	return false
}

func emailDomain(addr string) string {
	at := strings.LastIndex(addr, "@")
	if at < 0 || at == len(addr)-1 {
		return ""
	}
	return strings.ToLower(addr[at+1:])
}

func (s *Server) tenantDomains(tenantID string) map[string]bool {
	out := map[string]bool{}
	for _, d := range s.registry.ListDomains() {
		if s.registry.TenantOfDomain(d.Name) == tenantID {
			out[strings.ToLower(d.Name)] = true
			for _, alias := range d.Aliases {
				out[strings.ToLower(alias)] = true
			}
		}
	}
	return out
}

func (s *Server) classifyArchiveDirection(snap *jmap.ArchiveSnapshot, box jmap.Mailbox, account string, tenantDomains map[string]bool) string {
	fromEmails := append(addrEmails(snap.From), addrEmails(snap.Sender)...)
	senderIsUs := containsFold(fromEmails, account) || snap.Keywords["$sent"] || box.Role == "sent"
	if senderIsUs {
		rcpts := append(addrEmails(snap.To), addrEmails(snap.Cc)...)
		if len(rcpts) == 0 {
			return "outbound"
		}
		for _, r := range rcpts {
			if !tenantDomains[emailDomain(r)] {
				return "outbound"
			}
		}
		return "internal"
	}
	for _, f := range fromEmails {
		if tenantDomains[emailDomain(f)] {
			return "internal"
		}
	}
	return "inbound"
}

func decodeArchiveLabels(kw map[string]bool) []string {
	var out []string
	for k, v := range kw {
		if !v || !strings.HasPrefix(k, "label-") {
			continue
		}
		if b, err := hex.DecodeString(strings.TrimPrefix(k, "label-")); err == nil && len(b) > 0 {
			out = append(out, string(b))
		}
	}
	return out
}

func truncateText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	// 避免截断 UTF-8 多字节字符
	for max > 0 && s[max]&0xC0 == 0x80 {
		max--
	}
	return s[:max] + "…"
}

func (s *Server) archiveOneMessage(ctx context.Context, svc *jmap.MailService, t archiveTarget, box jmap.Mailbox, engineID string) error {
	snap, err := svc.GetArchiveSnapshot(ctx, engineID)
	if err != nil {
		return err
	}
	if snap.Draft {
		return nil
	}
	raw, err := svc.FetchRawMessage(ctx, snap.BlobID, s.archiveMaxBytes())
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	shaHex := hex.EncodeToString(sum[:])
	key := "archive/" + shaHex[:2] + "/" + shaHex + ".eml"
	if rc, err := s.archiveRaw.Open(ctx, key); err == nil {
		_ = rc.Close()
	} else if err := s.putArchiveRaw(ctx, key, raw, shaHex); err != nil {
		return err
	}
	received := parseJMAPTime(snap.ReceivedAt)
	if received.IsZero() {
		received = parseJMAPTime(snap.SentAt)
	}
	if received.IsZero() {
		received = time.Now().UTC()
	}
	body := snap.TextBody
	if strings.TrimSpace(body) == "" {
		body = stripHTMLText(snap.HTMLBody)
	}
	body = truncateText(body, 512<<10)
	from := addrStrings(snap.From)
	to := addrStrings(snap.To)
	cc := addrStrings(snap.Cc)
	labels := decodeArchiveLabels(snap.Keywords)
	direction := s.classifyArchiveDirection(snap, box, t.Address, s.tenantDomains(t.TenantID))
	parts := []string{snap.Subject, strings.Join(from, " "), strings.Join(to, " "), strings.Join(cc, " "), body,
		strings.Join(snap.Attachments, " "), snap.MessageID, strings.Join(labels, " ")}
	search := strings.ToLower(strings.Join(parts, "\n"))
	search = truncateText(search, 1<<20)
	size := snap.Size
	if size <= 0 {
		size = int64(len(raw))
	}
	rec := archive.Record{
		TenantID: t.TenantID, Account: t.Address, Direction: direction,
		MailboxRole: box.Role, MailboxName: box.Name, EngineMessageID: snap.ID,
		ThreadID: snap.ThreadID, RFCMessageID: snap.MessageID, Subject: snap.Subject,
		From: from, To: to, Cc: cc, Labels: labels, Attachments: snap.Attachments,
		BodyText: body, SearchText: search, ReceivedAt: received, ArchivedAt: time.Now().UTC(),
		Size: size, RawSize: int64(len(raw)), RawSHA256: shaHex, RawKey: key,
		HasAttachment: snap.HasAttachment || len(snap.Attachments) > 0,
	}
	_, err = s.archiveRepo.Ingest(ctx, rec)
	return err
}

func (s *Server) putArchiveRaw(ctx context.Context, key string, raw []byte, shaHex string) error {
	tmp, err := os.CreateTemp("", "immutera-archive-*.eml")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := s.archiveRaw.PutFile(ctx, key, tmpName, shaHex, "message/rfc822", int64(len(raw))); err != nil {
		cleanup()
		return fmt.Errorf("写入归档原文失败: %w", err)
	}
	return nil
}

// runArchiveRetention 按租户留存策略清理超期归档（法务保留的记录跳过）。
func (s *Server) runArchiveRetention(ctx context.Context) {
	now := time.Now().UTC()
	for _, tenant := range s.registry.ListTenants() {
		st, err := s.archiveRepo.GetSettings(ctx, tenant.ID, s.archiveRetentionDefault())
		if err != nil {
			log.Printf("[archive] 读取租户 %s 留存策略失败: %v", tenant.ID, err)
			continue
		}
		if st.LegalHold {
			continue
		}
		years := st.RetentionYears
		if years <= 0 {
			years = s.archiveRetentionDefault()
		}
		cutoff := now.AddDate(-years, 0, 0)
		deleted, keys, err := s.archiveRepo.PurgeExpired(ctx, tenant.ID, cutoff)
		if err != nil {
			log.Printf("[archive] 清理租户 %s 超期归档失败: %v", tenant.ID, err)
			continue
		}
		for _, key := range keys {
			if err := s.archiveRaw.Delete(ctx, key); err != nil {
				log.Printf("[archive] 删除归档原文 %s 失败: %v", key, err)
			}
		}
		if deleted > 0 {
			s.registry.AppendAudit(store.Audit{
				Actor: "system", Action: "archive.retention_purge", Target: tenant.ID, Result: "ok",
				Detail: fmt.Sprintf("按 %d 年留存策略清理超期归档 %d 封", years, deleted),
			})
		}
	}
}

// csvSafeCell 防止表格软件把以公式前缀开头的字段当作公式执行。
func csvSafeCell(v string) string {
	if v == "" {
		return v
	}
	switch v[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + v
	}
	return v
}

// ---------- HTTP 接口 ----------

func parseArchiveFilter(r *http.Request) (archive.Filter, error) {
	q := r.URL.Query()
	f := archive.Filter{
		TenantID:  strings.TrimSpace(q.Get("tenant_id")),
		Account:   strings.ToLower(strings.TrimSpace(q.Get("account"))),
		Direction: strings.ToLower(strings.TrimSpace(q.Get("direction"))),
		Query:     strings.TrimSpace(q.Get("query")),
		From:      strings.TrimSpace(q.Get("from")),
		To:        strings.TrimSpace(q.Get("to")),
	}
	// 兼容 q 与 query 两种参数名
	if f.Query == "" {
		f.Query = strings.TrimSpace(q.Get("q"))
	}
	if f.Direction != "" && f.Direction != "inbound" && f.Direction != "outbound" && f.Direction != "internal" {
		return f, errors.New("direction 仅支持 inbound / outbound / internal")
	}
	parseDay := func(raw string, endOfDay bool) (*time.Time, error) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return nil, nil
		}
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			if endOfDay {
				t = t.Add(time.Second)
			}
			return &t, nil
		}
		t, err := time.ParseInLocation("2006-01-02", raw, time.Local)
		if err != nil {
			return nil, fmt.Errorf("日期格式应为 YYYY-MM-DD 或 RFC3339：%s", raw)
		}
		if endOfDay {
			t = t.AddDate(0, 0, 1)
		}
		return &t, nil
	}
	since, err := parseDay(q.Get("since"), false)
	if err != nil {
		return f, err
	}
	until, err := parseDay(q.Get("until"), true)
	if err != nil {
		return f, err
	}
	f.Since, f.Until = since, until
	if v := strings.TrimSpace(q.Get("legal_hold")); v != "" {
		b := v == "1" || strings.EqualFold(v, "true")
		f.LegalHold = &b
	}
	if v := strings.TrimSpace(q.Get("has_attachment")); v != "" {
		b := v == "1" || strings.EqualFold(v, "true")
		f.HasAttachment = &b
	}
	if v := strings.TrimSpace(q.Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			f.Limit = n
		}
	}
	if v := strings.TrimSpace(q.Get("offset")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			f.Offset = n
		}
	}
	if f.Limit <= 0 {
		f.Limit = 50
	}
	if f.Limit > 500 {
		f.Limit = 500
	}
	return f, nil
}

func (s *Server) archiveFilterForScope(r *http.Request, sc archiveScope) (archive.Filter, error) {
	f, err := parseArchiveFilter(r)
	if err != nil {
		return f, err
	}
	if !sc.Super {
		f.TenantID = sc.TenantID
	}
	return f, nil
}

func (s *Server) handleArchiveStatus(w http.ResponseWriter, r *http.Request, actor string) {
	sc, ok := s.requireArchiveAccess(w, actor)
	if !ok {
		return
	}
	tenantFilter := sc.TenantID
	if sc.Super {
		tenantFilter = strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	}
	stats, err := s.archiveRepo.Stats(r.Context(), tenantFilter)
	if err != nil {
		apiError(w, err)
		return
	}
	settingsTenant := tenantFilter
	if settingsTenant == "" {
		settingsTenant = "default"
	}
	settings, err := s.archiveRepo.GetSettings(r.Context(), settingsTenant, s.archiveRetentionDefault())
	if err != nil {
		apiError(w, err)
		return
	}
	s.archiveStateMu.Lock()
	lastSync := s.archiveLastSync
	lastResult := s.archiveLastResult
	s.archiveStateMu.Unlock()
	accounts := s.archiveAccountStatuses(tenantFilter)
	covered := 0
	for _, a := range accounts {
		if a.State == "ok" {
			covered++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":          s.cfg.ArchiveEnabled,
		"backend":          s.archiveRepo.Backend(),
		"raw_storage":      s.archiveRaw.Backend(),
		"poll_seconds":     s.cfg.ArchivePollSeconds,
		"retention_years":  settings.RetentionYears,
		"legal_hold":       settings.LegalHold,
		"settings_tenant":  settingsTenant,
		"stats":            stats,
		"accounts":         accounts,
		"covered_accounts": covered,
		"last_sync_at":     lastSync,
		"last_result":      lastResult,
		"can_manage":       sc.CanWrite,
		"scope_super":      sc.Super,
	})
}

func (s *Server) handleArchiveSync(w http.ResponseWriter, r *http.Request, actor string) {
	sc, ok := s.requireArchiveAccess(w, actor)
	if !ok {
		return
	}
	if !sc.CanWrite {
		writeErr(w, http.StatusForbidden, "ARCHIVE_READONLY", "合规审计员为只读角色，不能触发归档同步")
		return
	}
	var body struct {
		TenantID string `json:"tenant_id"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			writeErr(w, http.StatusBadRequest, "BAD_JSON", "请求体格式不正确")
			return
		}
	}
	tenantID := sc.TenantID
	if sc.Super {
		tenantID = strings.TrimSpace(body.TenantID)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	summary := s.runArchiveSync(ctx, tenantID)
	writeJSON(w, http.StatusOK, summary)
}

func (s *Server) handleArchiveSearch(w http.ResponseWriter, r *http.Request, actor string) {
	sc, ok := s.requireArchiveAccess(w, actor)
	if !ok {
		return
	}
	f, err := s.archiveFilterForScope(r, sc)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_FILTER", err.Error())
		return
	}
	res, err := s.archiveRepo.Search(r.Context(), f)
	if err != nil {
		apiError(w, err)
		return
	}
	for i := range res.Items {
		res.Items[i].RawKey = ""
		res.Items[i].EngineMessageID = ""
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": res.Items, "total": res.Total, "limit": f.Limit, "offset": f.Offset,
	})
}

func (s *Server) archiveRecordForScope(w http.ResponseWriter, r *http.Request, sc archiveScope) (archive.Record, bool) {
	id := strings.TrimSpace(r.PathValue("id"))
	rec, found, err := s.archiveRepo.Get(r.Context(), id)
	if err != nil {
		apiError(w, err)
		return archive.Record{}, false
	}
	if !found || (!sc.Super && rec.TenantID != sc.TenantID) {
		writeErr(w, http.StatusNotFound, "ARCHIVE_NOT_FOUND", "归档邮件不存在")
		return archive.Record{}, false
	}
	return rec, true
}

func (s *Server) handleArchiveDetail(w http.ResponseWriter, r *http.Request, actor string) {
	sc, ok := s.requireArchiveAccess(w, actor)
	if !ok {
		return
	}
	rec, ok := s.archiveRecordForScope(w, r, sc)
	if !ok {
		return
	}
	rec.RawKey = ""
	rec.EngineMessageID = ""
	writeJSON(w, http.StatusOK, rec)
}

func (s *Server) handleArchiveRaw(w http.ResponseWriter, r *http.Request, actor string) {
	sc, ok := s.requireArchiveAccess(w, actor)
	if !ok {
		return
	}
	rec, ok := s.archiveRecordForScope(w, r, sc)
	if !ok {
		return
	}
	rc, err := s.archiveRaw.Open(r.Context(), rec.RawKey)
	if err != nil {
		writeErr(w, http.StatusNotFound, "ARCHIVE_RAW_MISSING", "归档原文不在存储中")
		return
	}
	defer rc.Close()
	name := "archive-" + rec.ID + ".eml"
	w.Header().Set("Content-Type", "message/rfc822")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = io.Copy(w, rc)
	s.registry.AppendAudit(store.Audit{
		Actor: sc.Actor, Action: "archive.download", Target: rec.ID, Result: "ok",
		Detail: rec.Account + " · " + rec.Subject,
	})
}

func (s *Server) handleArchiveHold(w http.ResponseWriter, r *http.Request, actor string) {
	sc, ok := s.requireArchiveAccess(w, actor)
	if !ok {
		return
	}
	if !sc.CanWrite {
		writeErr(w, http.StatusForbidden, "ARCHIVE_READONLY", "合规审计员为只读角色，不能修改法务保留")
		return
	}
	rec, ok := s.archiveRecordForScope(w, r, sc)
	if !ok {
		return
	}
	var in struct {
		Hold bool `json:"hold"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	updated, found, err := s.archiveRepo.SetLegalHold(r.Context(), rec.ID, in.Hold)
	if err != nil {
		apiError(w, err)
		return
	}
	if !found {
		writeErr(w, http.StatusNotFound, "ARCHIVE_NOT_FOUND", "归档邮件不存在")
		return
	}
	action := "archive.legal_hold_on"
	detail := "设置为法务保留，留存到期后也不会自动清理"
	if !in.Hold {
		action = "archive.legal_hold_off"
		detail = "取消法务保留"
	}
	s.registry.AppendAudit(store.Audit{Actor: sc.Actor, Action: action, Target: rec.ID, Result: "ok", Detail: detail + "：" + rec.Account + " · " + rec.Subject})
	updated.RawKey = ""
	updated.EngineMessageID = ""
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleArchiveSettingsGet(w http.ResponseWriter, r *http.Request, actor string) {
	sc, ok := s.requireArchiveAccess(w, actor)
	if !ok {
		return
	}
	tenantID := sc.TenantID
	if sc.Super {
		tenantID = strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	}
	if tenantID == "" {
		tenantID = "default"
	}
	st, err := s.archiveRepo.GetSettings(r.Context(), tenantID, s.archiveRetentionDefault())
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleArchiveSettingsSave(w http.ResponseWriter, r *http.Request, actor string) {
	sc, ok := s.requireArchiveAccess(w, actor)
	if !ok {
		return
	}
	if !sc.CanWrite {
		writeErr(w, http.StatusForbidden, "ARCHIVE_READONLY", "合规审计员为只读角色，不能修改留存策略")
		return
	}
	var in struct {
		TenantID       string `json:"tenant_id"`
		RetentionYears *int   `json:"retention_years"`
		LegalHold      *bool  `json:"legal_hold"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	tenantID := sc.TenantID
	if sc.Super {
		tenantID = strings.TrimSpace(in.TenantID)
		if tenantID == "" {
			tenantID = "default"
		}
	}
	cur, err := s.archiveRepo.GetSettings(r.Context(), tenantID, s.archiveRetentionDefault())
	if err != nil {
		apiError(w, err)
		return
	}
	if in.RetentionYears != nil {
		n := *in.RetentionYears
		if n < 1 || n > 10 {
			writeErr(w, http.StatusBadRequest, "INVALID_RETENTION", "留存年限需在 1–10 年之间（建议 3–10 年）")
			return
		}
		cur.RetentionYears = n
	}
	if in.LegalHold != nil {
		cur.LegalHold = *in.LegalHold
	}
	cur.TenantID = tenantID
	saved, err := s.archiveRepo.SetSettings(r.Context(), cur)
	if err != nil {
		apiError(w, err)
		return
	}
	s.registry.AppendAudit(store.Audit{
		Actor: sc.Actor, Action: "archive.settings", Target: tenantID, Result: "ok",
		Detail: fmt.Sprintf("留存 %d 年，全局法务保留=%v", saved.RetentionYears, saved.LegalHold),
	})
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleArchiveExport(w http.ResponseWriter, r *http.Request, actor string) {
	sc, ok := s.requireArchiveAccess(w, actor)
	if !ok {
		return
	}
	f, err := s.archiveFilterForScope(r, sc)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_FILTER", err.Error())
		return
	}
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "csv"
	}
	if format != "csv" && format != "mbox" && format != "json" {
		writeErr(w, http.StatusBadRequest, "INVALID_FORMAT", "导出格式仅支持 csv / mbox / json")
		return
	}
	limit := f.Limit
	if limit <= 0 || limit > maxArchiveExportRows {
		limit = maxArchiveExportRows
	}
	f.Limit = 200
	f.Offset = 0
	first, err := s.archiveRepo.Search(r.Context(), f)
	if err != nil {
		apiError(w, err)
		return
	}
	total := first.Total
	toExport := total
	if toExport > limit {
		toExport = limit
	}
	stamp := time.Now().Format("20060102-1504")
	ext := format
	if format == "mbox" {
		ext = "mbox"
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="archive-export-%s.%s"`, stamp, ext))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Archive-Export-Total", strconv.Itoa(total))
	w.Header().Set("X-Archive-Export-Count", strconv.Itoa(toExport))

	// 分页取齐需要导出的记录。
	records := make([]archive.Record, 0, minInt(toExport, 500))
	offset := 0
	for len(records) < toExport {
		f.Offset = offset
		page, err := s.archiveRepo.Search(r.Context(), f)
		if err != nil {
			log.Printf("[archive] 导出分页失败: %v", err)
			break
		}
		if len(page.Items) == 0 {
			break
		}
		for _, rec := range page.Items {
			if len(records) >= toExport {
				break
			}
			records = append(records, rec)
		}
		offset += len(page.Items)
		if offset >= page.Total {
			break
		}
	}

	switch format {
	case "csv":
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF})
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"id", "tenant_id", "account", "direction", "received_at", "archived_at",
			"subject", "from", "to", "cc", "size_bytes", "has_attachment", "legal_hold", "raw_sha256", "rfc_message_id"})
		for _, rec := range records {
			row := []string{rec.ID, rec.TenantID, rec.Account, rec.Direction,
				rec.ReceivedAt.Format(time.RFC3339), rec.ArchivedAt.Format(time.RFC3339),
				rec.Subject, strings.Join(rec.From, "; "), strings.Join(rec.To, "; "), strings.Join(rec.Cc, "; "),
				strconv.FormatInt(rec.Size, 10), strconv.FormatBool(rec.HasAttachment), strconv.FormatBool(rec.LegalHold),
				rec.RawSHA256, rec.RFCMessageID}
			for i := range row {
				row[i] = csvSafeCell(row[i])
			}
			_ = cw.Write(row)
		}
		cw.Flush()
	case "json":
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		for i := range records {
			records[i].RawKey = ""
			records[i].EngineMessageID = ""
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"exported_at": time.Now().UTC(), "total": total, "count": len(records), "items": records})
	case "mbox":
		w.Header().Set("Content-Type", "application/mbox")
		for _, rec := range records {
			rc, err := s.archiveRaw.Open(r.Context(), rec.RawKey)
			if err != nil {
				continue
			}
			raw, rerr := io.ReadAll(io.LimitReader(rc, s.archiveMaxBytes()+1))
			_ = rc.Close()
			if rerr != nil || len(raw) == 0 {
				continue
			}
			_, _ = fmt.Fprintf(w, "From MAILER-DAEMON %s\r\n", rec.ReceivedAt.Format(time.RFC1123Z))
			lines := bytes.Split(raw, []byte("\n"))
			for _, line := range lines {
				if bytes.HasPrefix(line, []byte("From ")) {
					line = append([]byte(">"), line...)
				}
				_, _ = w.Write(line)
				_, _ = w.Write([]byte("\n"))
			}
			_, _ = w.Write([]byte("\r\n"))
		}
	}
	s.registry.AppendAudit(store.Audit{
		Actor: sc.Actor, Action: "archive.export", Target: "archive", Result: "ok",
		Detail: fmt.Sprintf("格式=%s，导出=%d，命中总数=%d，关键词=%q", format, len(records), total, f.Query),
	})
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
