// 企业目录同步：CSV 批量导入 + SCIM 2.0 入站配置。
// 账号仍以登记簿 + 引擎账号为权威；目录同步只负责批量创建/更新账号与部门归属。
package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/jmap"
	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
	"gitee.com/l-zhiyuan/immutera-mail/internal/validate"
)

/* ---------------- 公共：目录用户写入 ---------------- */

// dirUserData 是目录同步（CSV / SCIM）写入账号的统一字段集合。
// 使用指针区分“未提供该字段”和“明确清空/设为 0”。
type dirUserData struct {
	Address        string
	DisplayName    *string
	Department     *string
	ExternalID     *string
	Password       string
	Disabled       *bool
	Aliases        *[]string
	DailySendLimit *int
	MaxRecipients  *int
}

type dirUserResult struct {
	Address             string   `json:"address"`
	Action              string   `json:"action"` // create / update / failed
	Status              string   `json:"status"` // ok / would_ok / failed
	Error               string   `json:"error,omitempty"`
	InitialPassword     string   `json:"initial_password,omitempty"`
	AffectedDepartments []string `json:"-"`
}

func (r dirUserResult) failed() bool { return r.Status == "failed" }

// scimTokenHash 计算 SCIM 接入令牌的 SHA-256 十六进制摘要。
func scimTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func generateSCIMToken() (string, string, string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", "", err
	}
	token := "ims_" + base64.RawURLEncoding.EncodeToString(buf)
	hint := token
	if len(hint) > 6 {
		hint = hint[len(hint)-6:]
	}
	return token, scimTokenHash(token), hint, nil
}

// ensureDirectoryDepartment 按名称取部门；不存在时自动创建（供目录同步使用）。
func (s *Server) ensureDirectoryDepartment(name string) (store.Department, error) {
	name, err := validateDepartmentName(name)
	if err != nil {
		return store.Department{}, err
	}
	if d, ok := s.registry.GetDepartment(name); ok {
		return d, nil
	}
	return s.registry.UpsertDepartment(store.Department{
		Name:        name,
		Description: "由目录同步自动创建",
	})
}

// applyDirectoryUser 校验并写入一个目录用户；dryRun=true 时只校验并返回拟执行动作。
// directoryTenantQuotaError 校验目录创建账号是否受租户停用状态与账号/存储配额限制。
func (s *Server) directoryTenantQuotaError(addr string, addStorage int64) string {
	tid := s.registry.TenantOfActor(addr)
	t, ok := s.registry.GetTenant(tid)
	if !ok {
		return "所属组织不存在"
	}
	if t.Status != "" && t.Status != "active" {
		return "所属组织已停用，无法新增账号"
	}
	u := s.registry.TenantUsage(tid)
	if t.MaxAccounts > 0 && u.Accounts+u.SharedMailboxes >= t.MaxAccounts {
		return "已达到组织的账号数量上限，无法新增账号"
	}
	if t.MaxStorageBytes > 0 && addStorage > 0 && u.StorageBytes+addStorage > t.MaxStorageBytes {
		return "已达到组织的存储总配额上限，无法新增账号"
	}
	return ""
}

func (s *Server) applyDirectoryUser(ctx context.Context, actor, source string, in dirUserData, dryRun bool) dirUserResult {
	res := dirUserResult{Address: strings.TrimSpace(in.Address)}
	addr, err := validate.Address(in.Address)
	if err != nil {
		res.Action, res.Status, res.Error = "failed", "failed", err.Error()
		return res
	}
	res.Address = addr
	if at := strings.LastIndex(addr, "@"); at > 0 {
		if _, ok := s.registry.GetDomain(addr[at+1:]); !ok {
			res.Action, res.Status, res.Error = "failed", "failed", "所属域名尚未登记："+addr[at+1:]
			return res
		}
	}
	cur, exists := s.registry.GetAccount(addr)
	if !exists {
		if _, shared := s.registry.GetSharedMailbox(addr); shared {
			res.Action, res.Status, res.Error = "failed", "failed", "该地址已是共享邮箱，不能作为普通账号同步"
			return res
		}
	}
	res.Action = "update"
	if !exists {
		res.Action = "create"
	}

	// ---- 先做完全部字段校验，避免校验失败时产生半成品 ----
	target := store.Account{
		Address: addr, DisplayName: cur.DisplayName, QuotaBytes: cur.QuotaBytes,
		Disabled: cur.Disabled, Aliases: cur.Aliases, DailySendLimit: cur.DailySendLimit,
		MaxRecipients: cur.MaxRecipients, ForwardTo: cur.ForwardTo, ForwardRuleID: cur.ForwardRuleID,
		Department: cur.Department, ExternalID: cur.ExternalID, State: cur.State,
	}
	if !exists {
		target.QuotaBytes = defaultQuota
		target.State = store.StatePending
	}
	if in.DisplayName != nil {
		name, err := validate.DisplayName(*in.DisplayName)
		if err != nil {
			res.Action, res.Status, res.Error = "failed", "failed", err.Error()
			return res
		}
		target.DisplayName = name
	}
	if target.DisplayName == "" {
		target.DisplayName = addr
	}
	if in.ExternalID != nil {
		target.ExternalID = strings.TrimSpace(*in.ExternalID)
	}
	oldDept := cur.Department
	deptChanged := false
	if in.Department != nil {
		raw := strings.TrimSpace(*in.Department)
		if raw == "" {
			if target.Department != "" {
				deptChanged = true
			}
			target.Department = ""
		} else {
			name, err := validateDepartmentName(raw)
			if err != nil {
				res.Action, res.Status, res.Error = "failed", "failed", err.Error()
				return res
			}
			if !strings.EqualFold(name, target.Department) {
				deptChanged = true
			}
			target.Department = name
		}
	}
	if in.Aliases != nil {
		clean, err := s.normalizeAliases(addr, *in.Aliases)
		if err != nil {
			res.Action, res.Status, res.Error = "failed", "failed", err.Error()
			return res
		}
		target.Aliases = clean
	}
	if in.DailySendLimit != nil {
		n := *in.DailySendLimit
		if n < 0 || n > 100000 {
			res.Action, res.Status, res.Error = "failed", "failed", "单日外发上限需在 0–100000 之间"
			return res
		}
		target.DailySendLimit = n
	}
	if in.MaxRecipients != nil {
		n := *in.MaxRecipients
		if n < 0 || n > 1000 {
			res.Action, res.Status, res.Error = "failed", "failed", "单封收件人上限需在 0–1000 之间"
			return res
		}
		target.MaxRecipients = n
	}
	if in.Disabled != nil {
		target.Disabled = *in.Disabled
	}
	pwd := strings.TrimSpace(in.Password)
	if pwd != "" {
		if err := validate.Password(pwd); err != nil {
			res.Action, res.Status, res.Error = "failed", "failed", err.Error()
			return res
		}
	}
	if !exists && pwd == "" && !dryRun {
		generated, err := randomStrongPassword()
		if err != nil {
			res.Action, res.Status, res.Error = "failed", "failed", "密码生成失败"
			return res
		}
		pwd = generated
		res.InitialPassword = generated
	}
	if !exists {
		if msg := s.directoryTenantQuotaError(addr, target.QuotaBytes); msg != "" {
			res.Action, res.Status, res.Error = "failed", "failed", msg
			return res
		}
	}
	if dryRun {
		res.Status = "would_ok"
		if oldDept != target.Department && oldDept != "" {
			res.AffectedDepartments = append(res.AffectedDepartments, oldDept)
		}
		if target.Department != "" {
			res.AffectedDepartments = append(res.AffectedDepartments, target.Department)
		}
		return res
	}

	// ---- 部门自动创建（仅真正执行时） ----
	if target.Department != "" {
		if _, err := s.ensureDirectoryDepartment(target.Department); err != nil {
			res.Action, res.Status, res.Error = "failed", "failed", err.Error()
			return res
		}
	}

	if !exists {
		if err := s.admin.CreateAccount(ctx, addr, target.DisplayName, pwd, target.QuotaBytes); err != nil {
			target.State, target.LastError = store.StateFailed, describe(err)
			_, _ = s.registry.UpsertAccount(target)
			res.Action, res.Status, res.Error = "failed", "failed", describe(err)
			return res
		}
		if err := s.storeGatewayCredentials(addr, pwd); err != nil {
			log.Printf("[directory] 登记网关凭据失败 %s: %v", addr, err)
		}
		if target.Disabled {
			if err := s.admin.UpdateAccount(ctx, addr, map[string]any{"permissions": disabledAccountPermissions()}); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
				target.State, target.LastError = store.StateFailed, describe(err)
				_, _ = s.registry.UpsertAccount(target)
				res.Action, res.Status, res.Error = "failed", "failed", describe(err)
				return res
			}
		}
		if len(target.Aliases) > 0 {
			if err := s.admin.SetAccountAliases(ctx, addr, target.Aliases); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
				target.State, target.LastError = store.StateFailed, describe(err)
				_, _ = s.registry.UpsertAccount(target)
				res.Action, res.Status, res.Error = "failed", "failed", describe(err)
				return res
			}
		}
		if target.DailySendLimit > 0 {
			if err := s.admin.SyncAccountThrottle(ctx, addr, target.DailySendLimit); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
				target.State, target.LastError = store.StateFailed, describe(err)
				_, _ = s.registry.UpsertAccount(target)
				res.Action, res.Status, res.Error = "failed", "failed", describe(err)
				return res
			}
		}
		target.State, target.LastError = store.StateSynced, ""
		if _, err := s.registry.UpsertAccount(target); err != nil {
			res.Action, res.Status, res.Error = "failed", "failed", describe(err)
			return res
		}
	} else {
		// 更新账号：按字段差异推送引擎，尽量保持幂等。
		patch := map[string]any{}
		if in.DisplayName != nil {
			patch["description"] = target.DisplayName
		}
		if in.Disabled != nil && target.Disabled != cur.Disabled {
			if target.Disabled {
				patch["permissions"] = disabledAccountPermissions()
			} else {
				if cur.ForwardTo != "" {
					if err := s.admin.DeleteForwardRules(ctx, addr); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
						target.State, target.LastError = store.StateFailed, describe(err)
						_, _ = s.registry.UpsertAccount(target)
						res.Action, res.Status, res.Error = "failed", "failed", describe(err)
						return res
					}
					target.ForwardTo, target.ForwardRuleID = "", ""
				}
				patch["permissions"] = map[string]any{"@type": "Inherit"}
			}
		}
		if len(patch) > 0 {
			if err := s.admin.UpdateAccount(ctx, addr, patch); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
				target.State, target.LastError = store.StateFailed, describe(err)
				_, _ = s.registry.UpsertAccount(target)
				res.Action, res.Status, res.Error = "failed", "failed", describe(err)
				return res
			}
		}
		if in.Aliases != nil {
			if err := s.admin.SetAccountAliases(ctx, addr, target.Aliases); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
				target.State, target.LastError = store.StateFailed, describe(err)
				_, _ = s.registry.UpsertAccount(target)
				res.Action, res.Status, res.Error = "failed", "failed", describe(err)
				return res
			}
		}
		if in.DailySendLimit != nil && target.DailySendLimit != cur.DailySendLimit {
			if err := s.admin.SyncAccountThrottle(ctx, addr, target.DailySendLimit); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
				target.State, target.LastError = store.StateFailed, describe(err)
				_, _ = s.registry.UpsertAccount(target)
				res.Action, res.Status, res.Error = "failed", "failed", describe(err)
				return res
			}
		}
		if pwd != "" {
			if err := s.admin.SetAccountPassword(ctx, addr, pwd); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
				target.State, target.LastError = store.StateFailed, describe(err)
				_, _ = s.registry.UpsertAccount(target)
				res.Action, res.Status, res.Error = "failed", "failed", describe(err)
				return res
			}
			if err := s.storeGatewayCredentials(addr, pwd); err != nil {
				log.Printf("[directory] 登记网关凭据失败 %s: %v", addr, err)
			}
			if sec, ok := s.registry.GetAccountSecurity(addr); ok && sec.EngineSecret != "" {
				s.syncEngineSecretConsumers(addr, sec.EngineSecret)
			}
			s.registry.RevokeSessions(addr)
			s.creds.Delete(addr)
		}
		if in.Disabled != nil && target.Disabled {
			s.registry.RevokeSessions(addr)
			s.creds.Delete(addr)
		}
		target.State, target.LastError = store.StateSynced, ""
		if _, err := s.registry.UpsertAccount(target); err != nil {
			res.Action, res.Status, res.Error = "failed", "failed", describe(err)
			return res
		}
	}

	res.Status = "ok"
	if oldDept != "" && !strings.EqualFold(oldDept, target.Department) {
		res.AffectedDepartments = append(res.AffectedDepartments, oldDept)
	}
	if target.Department != "" && (deptChanged || oldDept == "" || !strings.EqualFold(oldDept, target.Department)) {
		res.AffectedDepartments = append(res.AffectedDepartments, target.Department)
	}
	return res
}

func disabledAccountPermissions() map[string]any {
	return map[string]any{
		"@type":              "Merge",
		"enabledPermissions": map[string]any{},
		"disabledPermissions": map[string]any{
			"authenticate":          true,
			"authenticateWithAlias": true,
			"emailSend":             true,
			"emailReceive":          true,
		},
	}
}

/* ---------------- CSV 批量导入 ---------------- */

type directoryImportReq struct {
	CSV           string `json:"csv"`
	DryRun        bool   `json:"dry_run"`
	DefaultDomain string `json:"default_domain"`
}

func decodeDirectoryImport(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_JSON", "请求体格式不正确或 CSV 超过 512 KB")
		return false
	}
	return true
}

func normalizeCSVHeader(cell string) string {
	v := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(cell, "\ufeff")))
	switch v {
	case "address", "email", "mail", "邮箱", "邮箱地址":
		return "address"
	case "display_name", "displayname", "name", "姓名", "显示名":
		return "display_name"
	case "department", "dept", "部门", "所属部门":
		return "department"
	case "password", "passwd", "密码", "初始密码":
		return "password"
	case "disabled", "停用", "是否停用":
		return "disabled"
	case "aliases", "alias", "别名":
		return "aliases"
	case "daily_send_limit", "daily_limit", "每日上限", "单日外发上限":
		return "daily_send_limit"
	case "max_recipients", "收件人上限", "单封收件人上限":
		return "max_recipients"
	case "external_id", "externalid", "工号", "外部标识":
		return "external_id"
	}
	return ""
}

func parseCSVBool(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "y", "on", "停用", "是", "disabled":
		return true, nil
	case "0", "false", "no", "n", "off", "正常", "否", "enabled", "":
		return false, nil
	}
	return false, errors.New("布尔值格式不正确（可用 true/false、1/0、停用/正常）")
}

func parseImportCSV(text, defaultDomain string) ([]dirUserData, error) {
	text = strings.TrimSpace(strings.TrimPrefix(text, "\ufeff"))
	if text == "" {
		return nil, errors.New("CSV 内容为空")
	}
	r := csv.NewReader(strings.NewReader(text))
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true
	rows, err := r.ReadAll()
	if err != nil {
		return nil, errors.New("CSV 解析失败：" + err.Error())
	}
	if len(rows) == 0 {
		return nil, errors.New("CSV 内容为空")
	}
	if len(rows) > 501 {
		return nil, errors.New("单次最多导入 500 行")
	}
	// 判断首行是否为表头：出现任一已知列名且不是邮箱地址。
	headerRow := false
	for _, cell := range rows[0] {
		if normalizeCSVHeader(cell) != "" {
			headerRow = true
			break
		}
	}
	header := []string{"address", "display_name", "department", "password"}
	start := 0
	if headerRow {
		header = make([]string, len(rows[0]))
		seenAddr := false
		for i, cell := range rows[0] {
			h := normalizeCSVHeader(cell)
			if h == "address" {
				seenAddr = true
			}
			header[i] = h
		}
		if !seenAddr {
			return nil, errors.New("CSV 表头缺少 address（邮箱地址）列")
		}
		start = 1
	}
	col := func(name string) int {
		for i, h := range header {
			if h == name {
				return i
			}
		}
		return -1
	}
	cellAt := func(row []string, i int) string {
		if i < 0 || i >= len(row) {
			return ""
		}
		return strings.TrimSpace(row[i])
	}
	out := make([]dirUserData, 0, len(rows)-start)
	for line := start; line < len(rows); line++ {
		row := rows[line]
		allEmpty := true
		for _, c := range row {
			if strings.TrimSpace(c) != "" {
				allEmpty = false
				break
			}
		}
		if allEmpty {
			continue
		}
		addr := cellAt(row, col("address"))
		if addr != "" && !strings.Contains(addr, "@") && strings.TrimSpace(defaultDomain) != "" {
			addr += "@" + strings.ToLower(strings.TrimSpace(defaultDomain))
		}
		item := dirUserData{Address: addr}
		if i := col("display_name"); i >= 0 {
			v := cellAt(row, i)
			item.DisplayName = &v
		}
		if i := col("department"); i >= 0 {
			v := cellAt(row, i)
			item.Department = &v
		}
		if i := col("external_id"); i >= 0 {
			v := cellAt(row, i)
			item.ExternalID = &v
		}
		if i := col("password"); i >= 0 {
			item.Password = cellAt(row, i)
		}
		if i := col("aliases"); i >= 0 {
			raw := cellAt(row, i)
			list := []string{}
			if raw != "" {
				for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == '|' || r == ';' || r == '；' || r == ',' }) {
					if v := strings.TrimSpace(part); v != "" {
						list = append(list, v)
					}
				}
			}
			item.Aliases = &list
		}
		if i := col("disabled"); i >= 0 {
			if raw := cellAt(row, i); raw != "" {
				b, err := parseCSVBool(raw)
				if err != nil {
					return nil, errors.New("第 " + strconv.Itoa(line+1) + " 行 disabled 字段：" + err.Error())
				}
				item.Disabled = &b
			}
		}
		if i := col("daily_send_limit"); i >= 0 {
			if raw := cellAt(row, i); raw != "" {
				n, err := strconv.Atoi(raw)
				if err != nil {
					return nil, errors.New("第 " + strconv.Itoa(line+1) + " 行 daily_send_limit 不是整数")
				}
				item.DailySendLimit = &n
			}
		}
		if i := col("max_recipients"); i >= 0 {
			if raw := cellAt(row, i); raw != "" {
				n, err := strconv.Atoi(raw)
				if err != nil {
					return nil, errors.New("第 " + strconv.Itoa(line+1) + " 行 max_recipients 不是整数")
				}
				item.MaxRecipients = &n
			}
		}
		out = append(out, item)
	}
	return out, nil
}

// handleDirectoryImport 解析 CSV 并批量创建/更新账号。
func (s *Server) handleDirectoryImport(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.requireAdmin(w, actor) {
		return
	}
	var in directoryImportReq
	if !decodeDirectoryImport(w, r, &in) {
		return
	}
	defaultDomain := strings.ToLower(strings.TrimSpace(in.DefaultDomain))
	if defaultDomain == "" {
		defaultDomain = s.registry.GetDirectorySync().DefaultDomain
	}
	if defaultDomain != "" {
		if _, ok := s.registry.GetDomain(defaultDomain); !ok {
			apiError(w, store.ErrDomainMissing)
			return
		}
	}
	items, err := parseImportCSV(in.CSV, defaultDomain)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	results := make([]dirUserResult, 0, len(items))
	counts := map[string]int{"created": 0, "updated": 0, "failed": 0}
	affected := map[string]bool{}
	for _, item := range items {
		if strings.TrimSpace(item.Address) == "" {
			results = append(results, dirUserResult{Action: "failed", Status: "failed", Error: "缺少邮箱地址"})
			counts["failed"]++
			continue
		}
		res := s.applyDirectoryUser(ctx, actor, "CSV 导入", item, in.DryRun)
		results = append(results, res)
		if res.failed() {
			counts["failed"]++
		} else if res.Action == "create" {
			counts["created"]++
		} else {
			counts["updated"]++
		}
		for _, d := range res.AffectedDepartments {
			if strings.TrimSpace(d) != "" {
				affected[d] = true
			}
		}
	}
	syncedDepts := make([]string, 0, len(affected))
	if !in.DryRun {
		for dept := range affected {
			s.syncDepartmentBestEffort(ctx, dept)
			syncedDepts = append(syncedDepts, dept)
		}
		detail := "创建 " + itoa(counts["created"]) + "，更新 " + itoa(counts["updated"]) + "，失败 " + itoa(counts["failed"])
		if counts["failed"] > 0 {
			detail += "；部门动态组同步 " + itoa(len(syncedDepts)) + " 个"
		}
		s.registry.AppendAudit(store.Audit{
			Actor: actor, Action: "directory.import", Target: "csv", Result: "ok", Detail: detail,
		})
		s.registry.RecordDirectorySync("csv", detail)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dry_run": in.DryRun, "total": len(results),
		"created": counts["created"], "updated": counts["updated"], "failed": counts["failed"],
		"items": results, "departments_synced": syncedDepts,
	})
}

/* ---------------- SCIM 配置管理 ---------------- */

func (s *Server) scimConfigView(d store.DirectorySync) map[string]any {
	return map[string]any{
		"enabled":          d.Enabled && d.TokenHash != "",
		"token_hint":       d.TokenHint,
		"default_domain":   d.DefaultDomain,
		"last_sync_at":     d.LastSyncAt,
		"last_sync_target": d.LastSyncTarget,
		"last_sync_result": d.LastSyncResult,
		"updated_at":       d.UpdatedAt,
		"endpoint":         "/scim/v2",
	}
}

func (s *Server) handleDirectorySCIMConfig(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.requireAdmin(w, actor) {
		return
	}
	writeJSON(w, http.StatusOK, s.scimConfigView(s.registry.GetDirectorySync()))
}

type scimTokenCreateReq struct {
	DefaultDomain string `json:"default_domain"`
}

// handleDirectorySCIMTokenCreate 生成或轮换 SCIM 接入令牌，明文令牌只在本次响应返回。
func (s *Server) handleDirectorySCIMTokenCreate(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.requireAdmin(w, actor) {
		return
	}
	var in scimTokenCreateReq
	if !decodeJSON(w, r, &in) {
		return
	}
	domain := strings.ToLower(strings.TrimSpace(in.DefaultDomain))
	if domain != "" {
		if _, ok := s.registry.GetDomain(domain); !ok {
			apiError(w, store.ErrDomainMissing)
			return
		}
	}
	token, hash, hint, err := generateSCIMToken()
	if err != nil {
		apiError(w, err)
		return
	}
	cur := s.registry.GetDirectorySync()
	cur.Enabled = true
	cur.TokenHash = hash
	cur.TokenHint = hint
	if in.DefaultDomain != "" {
		cur.DefaultDomain = domain
	}
	saved := s.registry.SetDirectorySync(cur)
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "directory.scim_token", Target: "scim", Result: "ok",
		Detail: "生成 SCIM 接入令牌（尾号 " + hint + "），默认域名=" + orDash(saved.DefaultDomain),
	})
	view := s.scimConfigView(saved)
	view["token"] = token
	writeJSON(w, http.StatusOK, view)
}

type scimConfigPatchReq struct {
	Enabled       *bool   `json:"enabled"`
	DefaultDomain *string `json:"default_domain"`
}

func (s *Server) handleDirectorySCIMPatch(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.requireAdmin(w, actor) {
		return
	}
	var in scimConfigPatchReq
	if !decodeJSON(w, r, &in) {
		return
	}
	cur := s.registry.GetDirectorySync()
	if in.DefaultDomain != nil {
		domain := strings.ToLower(strings.TrimSpace(*in.DefaultDomain))
		if domain != "" {
			if _, ok := s.registry.GetDomain(domain); !ok {
				apiError(w, store.ErrDomainMissing)
				return
			}
		}
		cur.DefaultDomain = domain
	}
	if in.Enabled != nil {
		if *in.Enabled && cur.TokenHash == "" {
			writeErr(w, http.StatusConflict, "SCIM_TOKEN_MISSING", "请先生成 SCIM 接入令牌")
			return
		}
		cur.Enabled = *in.Enabled
	}
	saved := s.registry.SetDirectorySync(cur)
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "directory.scim_config", Target: "scim", Result: "ok",
		Detail: "启用=" + strconv.FormatBool(saved.Enabled && saved.TokenHash != "") + "，默认域名=" + orDash(saved.DefaultDomain),
	})
	writeJSON(w, http.StatusOK, s.scimConfigView(saved))
}

// handleDirectorySCIMRevoke 撤销 SCIM 令牌并停用接入。
func (s *Server) handleDirectorySCIMRevoke(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.requireAdmin(w, actor) {
		return
	}
	cur := s.registry.GetDirectorySync()
	cur.Enabled = false
	cur.TokenHash = ""
	cur.TokenHint = ""
	saved := s.registry.SetDirectorySync(cur)
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "directory.scim_revoke", Target: "scim", Result: "ok", Detail: "撤销 SCIM 接入令牌并停用目录同步",
	})
	writeJSON(w, http.StatusOK, s.scimConfigView(saved))
}
