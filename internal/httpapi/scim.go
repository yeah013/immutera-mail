// SCIM 2.0 入站服务端：供飞书、企业微信、Okta、Azure AD 等目录服务推送 Users / Groups。
// 鉴权使用管理员在「目录同步」页生成的一次性 Bearer Token（登记簿只保存摘要）。
package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/jmap"
	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
	"gitee.com/l-zhiyuan/immutera-mail/internal/validate"
)

const (
	scimContentType   = "application/scim+json; charset=utf-8"
	scimSchemaUser    = "urn:ietf:params:scim:schemas:core:2.0:User"
	scimSchemaGroup   = "urn:ietf:params:scim:schemas:core:2.0:Group"
	scimSchemaEntUser = "urn:ietf:params:scim:schemas:extension:enterprise:2.0:User"
	scimSchemaList    = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	scimSchemaError   = "urn:ietf:params:scim:api:messages:2.0:Error"
	scimSchemaPatch   = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
	scimGroupExt      = "urn:immutera:mail:groupAddress"
)

func writeSCIM(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", scimContentType)
	w.WriteHeader(code)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func scimError(w http.ResponseWriter, code int, detail string) {
	writeSCIM(w, code, map[string]any{
		"schemas": []string{scimSchemaError},
		"detail":  detail,
		"status":  strconv.Itoa(code),
	})
}

// scimAuth 校验 Bearer Token；未启用或令牌不匹配时返回 SCIM 401。
func (s *Server) scimAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cfg := s.registry.GetDirectorySync()
		if !cfg.Enabled || cfg.TokenHash == "" {
			scimError(w, http.StatusUnauthorized, "SCIM 目录同步尚未启用，请先在管理台生成接入令牌")
			return
		}
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		if len(auth) < 7 || !strings.EqualFold(auth[:7], "bearer ") {
			scimError(w, http.StatusUnauthorized, "缺少 Bearer Token")
			return
		}
		token := strings.TrimSpace(auth[7:])
		got := scimTokenHash(token)
		if subtle.ConstantTimeCompare([]byte(got), []byte(cfg.TokenHash)) != 1 {
			scimError(w, http.StatusUnauthorized, "SCIM 接入令牌无效")
			return
		}
		next(w, r)
	}
}

func (s *Server) scimActorLabel() string {
	cfg := s.registry.GetDirectorySync()
	if cfg.TokenHint != "" {
		return "scim:" + cfg.TokenHint
	}
	return "scim"
}

func scimDecode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
	if err := dec.Decode(v); err != nil {
		scimError(w, http.StatusBadRequest, "JSON 请求体解析失败")
		return false
	}
	return true
}

func scimString(m map[string]any, key string) (string, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return "", false
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t), true
	case bool:
		return strconv.FormatBool(t), true
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64), true
	}
	return "", false
}

func scimBool(m map[string]any, key string) (bool, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return false, false
	}
	switch t := v.(type) {
	case bool:
		return t, true
	case string:
		b, err := parseCSVBool(t)
		if err == nil {
			return b, true
		}
	}
	return false, false
}

func scimMap(m map[string]any, key string) (map[string]any, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return nil, false
	}
	out, ok := v.(map[string]any)
	return out, ok
}

func scimSlice(m map[string]any, key string) ([]any, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return nil, false
	}
	out, ok := v.([]any)
	return out, ok
}

/* ---------------- 发现端点 ---------------- */

func (s *Server) handleSCIMServiceProviderConfig(w http.ResponseWriter, r *http.Request) {
	writeSCIM(w, http.StatusOK, map[string]any{
		"schemas":        []string{"urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"},
		"patch":          map[string]any{"supported": true},
		"bulk":           map[string]any{"supported": false, "maxOperations": 0, "maxPayloadSize": 0},
		"filter":         map[string]any{"supported": true, "maxResults": 200},
		"changePassword": map[string]any{"supported": true},
		"sort":           map[string]any{"supported": false},
		"etag":           map[string]any{"supported": false},
		"authenticationSchemes": []any{
			map[string]any{
				"type": "oauthbearer", "name": "OAuth Bearer Token", "primary": true,
				"description": "在管理台「目录同步」生成的 SCIM Bearer Token",
				"specUri":     "http://www.rfc-editor.org/rfc/rfc6750",
			},
		},
		"meta": map[string]any{
			"resourceType": "ServiceProviderConfig",
			"location":     "/scim/v2/ServiceProviderConfig",
		},
	})
}

func (s *Server) handleSCIMResourceTypes(w http.ResponseWriter, r *http.Request) {
	res := []map[string]any{
		{
			"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:ResourceType"},
			"id":      "User", "name": "User", "endpoint": "/Users", "description": "邮箱账号",
			"schema": scimSchemaUser,
			"meta":   map[string]any{"resourceType": "ResourceType", "location": "/scim/v2/ResourceTypes/User"},
		},
		{
			"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:ResourceType"},
			"id":      "Group", "name": "Group", "endpoint": "/Groups", "description": "部门 / 动态邮件组",
			"schema": scimSchemaGroup,
			"meta":   map[string]any{"resourceType": "ResourceType", "location": "/scim/v2/ResourceTypes/Group"},
		},
	}
	writeSCIM(w, http.StatusOK, map[string]any{
		"schemas":      []string{scimSchemaList},
		"totalResults": len(res), "startIndex": 1, "itemsPerPage": len(res), "Resources": res,
	})
}

func (s *Server) handleSCIMSchemas(w http.ResponseWriter, r *http.Request) {
	schemas := []map[string]any{
		{
			"id": scimSchemaUser, "name": "User", "description": "SCIM 2.0 User",
			"attributes": []any{}, "meta": map[string]any{"resourceType": "Schema", "location": "/scim/v2/Schemas/" + scimSchemaUser},
		},
		{
			"id": scimSchemaGroup, "name": "Group", "description": "SCIM 2.0 Group",
			"attributes": []any{}, "meta": map[string]any{"resourceType": "Schema", "location": "/scim/v2/Schemas/" + scimSchemaGroup},
		},
	}
	writeSCIM(w, http.StatusOK, map[string]any{
		"schemas":      []string{scimSchemaList},
		"totalResults": len(schemas), "startIndex": 1, "itemsPerPage": len(schemas), "Resources": schemas,
	})
}

/* ---------------- 通用查询参数与过滤 ---------------- */

type scimPage struct {
	start int
	count int
}

func parseSCIMPage(w http.ResponseWriter, r *http.Request) (scimPage, bool) {
	start, count := 1, 100
	if v := r.URL.Query().Get("startIndex"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			scimError(w, http.StatusBadRequest, "startIndex 参数不合法")
			return scimPage{}, false
		}
		start = n
	}
	if v := r.URL.Query().Get("count"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			scimError(w, http.StatusBadRequest, "count 参数不合法")
			return scimPage{}, false
		}
		if n > 200 {
			n = 200
		}
		count = n
	}
	return scimPage{start: start, count: count}, true
}

func parseSCIMEqFilter(w http.ResponseWriter, filter string) (attr, value string, has bool, ok bool) {
	filter = strings.TrimSpace(filter)
	if filter == "" {
		return "", "", false, true
	}
	lower := strings.ToLower(filter)
	i := strings.Index(lower, " eq ")
	if i < 0 {
		scimError(w, http.StatusBadRequest, "仅支持简单的 eq 过滤表达式")
		return "", "", false, false
	}
	attr = strings.TrimSpace(filter[:i])
	rhs := strings.TrimSpace(filter[i+4:])
	if len(rhs) < 2 || rhs[0] != '"' || rhs[len(rhs)-1] != '"' {
		scimError(w, http.StatusBadRequest, "过滤值需要用双引号包裹")
		return "", "", false, false
	}
	value = strings.ReplaceAll(rhs[1:len(rhs)-1], `\"`, `"`)
	return attr, value, true, true
}

func scimPaginate[T any](w http.ResponseWriter, r *http.Request, items []T) {
	page, ok := parseSCIMPage(w, r)
	if !ok {
		return
	}
	total := len(items)
	from := page.start - 1
	if from > total {
		from = total
	}
	to := from + page.count
	if to > total {
		to = total
	}
	pageItems := items[from:to]
	if pageItems == nil {
		pageItems = []T{}
	}
	writeSCIM(w, http.StatusOK, map[string]any{
		"schemas":      []string{scimSchemaList},
		"totalResults": total, "startIndex": page.start, "itemsPerPage": len(pageItems),
		"Resources": pageItems,
	})
}

/* ---------------- SCIM Users ---------------- */

func (s *Server) scimUserResource(a store.Account) map[string]any {
	dept := a.Department
	ext := map[string]any{}
	if dept != "" {
		ext["department"] = dept
	}
	res := map[string]any{
		"schemas":         []string{scimSchemaUser},
		"id":              a.Address,
		"userName":        a.Address,
		"displayName":     a.DisplayName,
		"name":            map[string]any{"formatted": a.DisplayName},
		"emails":          []any{map[string]any{"value": a.Address, "type": "work", "primary": true}},
		"active":          !a.Disabled,
		scimSchemaEntUser: ext,
		"meta": map[string]any{
			"resourceType": "User",
			"created":      a.CreatedAt.UTC().Format(time.RFC3339),
			"lastModified": a.UpdatedAt.UTC().Format(time.RFC3339),
			"location":     "/scim/v2/Users/" + url.PathEscape(a.Address),
		},
	}
	if strings.TrimSpace(a.ExternalID) != "" {
		res["externalId"] = a.ExternalID
	}
	return res
}

func (s *Server) findAccountBySCIMID(id string) (store.Account, bool) {
	id = strings.TrimSpace(id)
	if decoded, err := url.PathUnescape(id); err == nil {
		id = decoded
	}
	if a, ok := s.registry.GetAccount(id); ok {
		return a, true
	}
	for _, a := range s.registry.ListAccounts("") {
		if a.ExternalID != "" && strings.EqualFold(a.ExternalID, id) {
			return a, true
		}
	}
	return store.Account{}, false
}

// scimUserDataFromAttrs 把 SCIM 属性映射为 dirUserData。
// full=true 用于 POST/PUT（缺省字段按清空或保持处理），full=false 用于 PATCH（只更新出现的字段）。
func (s *Server) scimUserDataFromAttrs(m map[string]any, full bool) (dirUserData, error) {
	cfg := s.registry.GetDirectorySync()
	var out dirUserData
	userName, _ := scimString(m, "userName")
	if userName == "" {
		if emails, ok := scimSlice(m, "emails"); ok && len(emails) > 0 {
			if em, ok := emails[0].(map[string]any); ok {
				userName, _ = scimString(em, "value")
			}
		}
	}
	if userName == "" {
		return out, errors.New("缺少 userName 或 emails[0].value")
	}
	if !strings.Contains(userName, "@") {
		if cfg.DefaultDomain == "" {
			return out, errors.New("userName 不是完整邮箱地址，且未配置默认域名")
		}
		userName += "@" + cfg.DefaultDomain
	}
	addr, err := validate.Address(userName)
	if err != nil {
		return out, err
	}
	out.Address = addr

	display := ""
	hasDisplay := false
	if v, ok := scimString(m, "displayName"); ok && v != "" {
		display, hasDisplay = v, true
	}
	if name, ok := scimMap(m, "name"); ok {
		if v, ok := scimString(name, "formatted"); ok && v != "" {
			display, hasDisplay = v, true
		} else if display == "" {
			given, _ := scimString(name, "givenName")
			family, _ := scimString(name, "familyName")
			combo := strings.TrimSpace(given + family)
			if combo == "" {
				combo = strings.TrimSpace(family + given)
			}
			if combo != "" {
				display, hasDisplay = combo, true
			}
		}
	}
	if hasDisplay {
		out.DisplayName = &display
	} else if full {
		empty := ""
		out.DisplayName = &empty
	}
	if v, ok := scimString(m, "externalId"); ok {
		out.ExternalID = &v
	} else if full {
		empty := ""
		out.ExternalID = &empty
	}
	if active, ok := scimBool(m, "active"); ok {
		disabled := !active
		out.Disabled = &disabled
	}
	if pwd, ok := scimString(m, "password"); ok && pwd != "" {
		out.Password = pwd
	}
	// 部门：企业扩展或顶层 department 字段；兼容 SCIM 常见写法。
	hasDept := false
	dept := ""
	if ext, ok := scimMap(m, scimSchemaEntUser); ok {
		if v, ok := scimString(ext, "department"); ok {
			dept, hasDept = v, true
		} else if full {
			hasDept = true
		}
	}
	if v, ok := scimString(m, "department"); ok {
		dept, hasDept = v, true
	}
	if hasDept {
		out.Department = &dept
	}
	return out, nil
}

func (s *Server) handleSCIMUserList(w http.ResponseWriter, r *http.Request) {
	attr, value, has, ok := parseSCIMEqFilter(w, r.URL.Query().Get("filter"))
	if !ok {
		return
	}
	accounts := s.registry.ListAccounts("")
	matched := make([]store.Account, 0, len(accounts))
	for _, a := range accounts {
		if has && !scimUserMatches(a, attr, value) {
			continue
		}
		matched = append(matched, a)
	}
	resources := make([]map[string]any, 0, len(matched))
	for _, a := range matched {
		resources = append(resources, s.scimUserResource(a))
	}
	scimPaginate(w, r, resources)
}

func scimUserMatches(a store.Account, attr, value string) bool {
	switch strings.ToLower(strings.TrimSpace(attr)) {
	case "username", "userName", "emails.value", "email":
		return strings.EqualFold(a.Address, value)
	case "externalid", "externalId":
		return a.ExternalID != "" && strings.EqualFold(a.ExternalID, value)
	case "id":
		return strings.EqualFold(a.Address, value)
	}
	return false
}

func (s *Server) handleSCIMUserCreate(w http.ResponseWriter, r *http.Request) {
	var m map[string]any
	if !scimDecode(w, r, &m) {
		return
	}
	in, err := s.scimUserDataFromAttrs(m, true)
	if err != nil {
		scimError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, exists := s.registry.GetAccount(in.Address); exists {
		scimError(w, http.StatusConflict, "userName 已存在："+in.Address)
		return
	}
	if _, exists := s.registry.GetSharedMailbox(in.Address); exists {
		scimError(w, http.StatusConflict, "该地址已是共享邮箱："+in.Address)
		return
	}
	actor := s.scimActorLabel()
	res := s.applyDirectoryUser(r.Context(), actor, "SCIM 创建", in, false)
	if res.failed() {
		s.registry.AppendAudit(store.Audit{Actor: actor, Action: "scim.user.create", Target: res.Address, Result: "failed", Detail: res.Error})
		scimError(w, http.StatusBadRequest, res.Error)
		return
	}
	s.syncDirs(r.Context(), res.AffectedDepartments)
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "scim.user.create", Target: res.Address, Result: "ok", Detail: "SCIM 创建账号"})
	s.registry.RecordDirectorySync("scim:user.create", res.Address)
	account, _ := s.registry.GetAccount(res.Address)
	writeSCIM(w, http.StatusCreated, s.scimUserResource(account))
}

func (s *Server) handleSCIMUserGet(w http.ResponseWriter, r *http.Request) {
	a, ok := s.findAccountBySCIMID(r.PathValue("id"))
	if !ok {
		scimError(w, http.StatusNotFound, "用户不存在")
		return
	}
	writeSCIM(w, http.StatusOK, s.scimUserResource(a))
}

func (s *Server) handleSCIMUserPut(w http.ResponseWriter, r *http.Request) {
	cur, ok := s.findAccountBySCIMID(r.PathValue("id"))
	if !ok {
		scimError(w, http.StatusNotFound, "用户不存在")
		return
	}
	var m map[string]any
	if !scimDecode(w, r, &m) {
		return
	}
	in, err := s.scimUserDataFromAttrs(m, true)
	if err != nil {
		scimError(w, http.StatusBadRequest, err.Error())
		return
	}
	// PUT 不允许变更主地址（SCIM id）；如传入的 userName 指向别人则拒绝。
	if !strings.EqualFold(in.Address, cur.Address) {
		scimError(w, http.StatusBadRequest, "不支持通过 PUT 修改 userName / 邮箱地址")
		return
	}
	actor := s.scimActorLabel()
	res := s.applyDirectoryUser(r.Context(), actor, "SCIM 更新", in, false)
	if res.failed() {
		s.registry.AppendAudit(store.Audit{Actor: actor, Action: "scim.user.update", Target: cur.Address, Result: "failed", Detail: res.Error})
		scimError(w, http.StatusBadRequest, res.Error)
		return
	}
	s.syncDirs(r.Context(), res.AffectedDepartments)
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "scim.user.update", Target: cur.Address, Result: "ok", Detail: "SCIM PUT 替换属性"})
	s.registry.RecordDirectorySync("scim:user.update", cur.Address)
	account, _ := s.registry.GetAccount(cur.Address)
	writeSCIM(w, http.StatusOK, s.scimUserResource(account))
}

type scimPatchReq struct {
	Schemas    []string      `json:"schemas"`
	Operations []scimPatchOp `json:"Operations"`
}

type scimPatchOp struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value"`
}

func (s *Server) scimApplyUserPatch(in *dirUserData, ops []scimPatchOp) error {
	applyValue := func(path string, value any) error {
		p := strings.ToLower(strings.TrimSpace(path))
		p = strings.TrimPrefix(p, strings.ToLower(scimSchemaEntUser)+":")
		switch p {
		case "active":
			if b, ok := value.(bool); ok {
				d := !b
				in.Disabled = &d
				return nil
			}
			if str, ok := value.(string); ok {
				b, err := parseCSVBool(str)
				if err != nil {
					return errors.New("active 值不合法")
				}
				d := !b
				in.Disabled = &d
				return nil
			}
			return errors.New("active 值不合法")
		case "displayname", "name.formatted":
			if str, ok := value.(string); ok {
				in.DisplayName = &str
			}
			return nil
		case "name.givenname", "name.familyname":
			if str, ok := value.(string); ok {
				if in.DisplayName == nil {
					in.DisplayName = &str
				} else {
					combined := strings.TrimSpace(*in.DisplayName + " " + str)
					in.DisplayName = &combined
				}
			}
			return nil
		case "externalid":
			if str, ok := value.(string); ok {
				in.ExternalID = &str
			}
			return nil
		case "department":
			if str, ok := value.(string); ok {
				in.Department = &str
			}
			return nil
		case "password":
			if str, ok := value.(string); ok && str != "" {
				in.Password = str
			}
			return nil
		case "username", "emails", "emails.value":
			// 不支持通过 PATCH 修改主邮箱地址；忽略不报错，兼容上游发送整套属性。
			return nil
		default:
			// 未知属性（title、phoneNumbers 等）忽略，避免阻止目录同步。
			return nil
		}
	}
	for _, op := range ops {
		kind := strings.ToLower(strings.TrimSpace(op.Op))
		path := strings.TrimSpace(op.Path)
		if path == "" {
			if obj, ok := op.Value.(map[string]any); ok {
				if kind == "add" || kind == "replace" {
					for k, v := range obj {
						if k == scimSchemaEntUser {
							if ext, ok := v.(map[string]any); ok {
								for ek, ev := range ext {
									if err := applyValue(ek, ev); err != nil {
										return err
									}
								}
							}
							continue
						}
						if err := applyValue(k, v); err != nil {
							return err
						}
					}
				}
				continue
			}
			continue
		}
		switch kind {
		case "replace", "add":
			if err := applyValue(path, op.Value); err != nil {
				return err
			}
		case "remove":
			if strings.EqualFold(path, "department") {
				empty := ""
				in.Department = &empty
			}
		default:
			return fmt.Errorf("不支持的 PATCH 操作：%s", op.Op)
		}
	}
	return nil
}

func (s *Server) handleSCIMUserPatch(w http.ResponseWriter, r *http.Request) {
	cur, ok := s.findAccountBySCIMID(r.PathValue("id"))
	if !ok {
		scimError(w, http.StatusNotFound, "用户不存在")
		return
	}
	var req scimPatchReq
	if !scimDecode(w, r, &req) {
		return
	}
	in := dirUserData{Address: cur.Address}
	if err := s.scimApplyUserPatch(&in, req.Operations); err != nil {
		scimError(w, http.StatusBadRequest, err.Error())
		return
	}
	actor := s.scimActorLabel()
	res := s.applyDirectoryUser(r.Context(), actor, "SCIM PATCH", in, false)
	if res.failed() {
		s.registry.AppendAudit(store.Audit{Actor: actor, Action: "scim.user.update", Target: cur.Address, Result: "failed", Detail: res.Error})
		scimError(w, http.StatusBadRequest, res.Error)
		return
	}
	s.syncDirs(r.Context(), res.AffectedDepartments)
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "scim.user.update", Target: cur.Address, Result: "ok", Detail: "SCIM PATCH 更新属性"})
	s.registry.RecordDirectorySync("scim:user.patch", cur.Address)
	account, _ := s.registry.GetAccount(cur.Address)
	writeSCIM(w, http.StatusOK, s.scimUserResource(account))
}

// handleSCIMUserDelete 软删除：停用账号并保留邮件，符合 SCIM 生命周期交接习惯。
func (s *Server) handleSCIMUserDelete(w http.ResponseWriter, r *http.Request) {
	cur, ok := s.findAccountBySCIMID(r.PathValue("id"))
	if !ok {
		scimError(w, http.StatusNotFound, "用户不存在")
		return
	}
	disabled := true
	actor := s.scimActorLabel()
	res := s.applyDirectoryUser(r.Context(), actor, "SCIM 停用", dirUserData{Address: cur.Address, Disabled: &disabled}, false)
	if res.failed() {
		s.registry.AppendAudit(store.Audit{Actor: actor, Action: "scim.user.delete", Target: cur.Address, Result: "failed", Detail: res.Error})
		scimError(w, http.StatusInternalServerError, res.Error)
		return
	}
	s.syncDirs(r.Context(), res.AffectedDepartments)
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "scim.user.delete", Target: cur.Address, Result: "ok", Detail: "SCIM 删除：已停用账号并保留历史邮件"})
	s.registry.RecordDirectorySync("scim:user.delete", cur.Address)
	w.WriteHeader(http.StatusNoContent)
}

/* ---------------- SCIM Groups ---------------- */

type scimGroupMember struct {
	Value   string `json:"value"`
	Display string `json:"display,omitempty"`
	Type    string `json:"type,omitempty"`
	Ref     string `json:"$ref,omitempty"`
}

func (s *Server) scimGroupResource(d store.Department) map[string]any {
	accounts := s.registry.AccountsInDepartment(d.Name)
	members := make([]map[string]any, 0, len(accounts))
	for _, a := range accounts {
		members = append(members, map[string]any{
			"value": a.Address, "display": a.DisplayName, "type": "User",
			"$ref": "/scim/v2/Users/" + url.PathEscape(a.Address),
		})
	}
	res := map[string]any{
		"schemas":     []string{scimSchemaGroup},
		"id":          d.Name,
		"displayName": d.Name,
		"members":     members,
		scimGroupExt:  map[string]any{"groupAddress": d.GroupAddress},
		"meta": map[string]any{
			"resourceType": "Group",
			"created":      d.CreatedAt.UTC().Format(time.RFC3339),
			"lastModified": d.UpdatedAt.UTC().Format(time.RFC3339),
			"location":     "/scim/v2/Groups/" + url.PathEscape(d.Name),
		},
	}
	if d.ExternalID != "" {
		res["externalId"] = d.ExternalID
	}
	return res
}

func (s *Server) findDepartmentBySCIMID(id string) (store.Department, bool) {
	id = strings.TrimSpace(id)
	if decoded, err := url.PathUnescape(id); err == nil {
		id = decoded
	}
	if d, ok := s.registry.GetDepartment(id); ok {
		return d, true
	}
	for _, d := range s.registry.ListDepartments() {
		if d.ExternalID != "" && strings.EqualFold(d.ExternalID, id) {
			return d, true
		}
	}
	return store.Department{}, false
}

func (s *Server) handleSCIMGroupList(w http.ResponseWriter, r *http.Request) {
	attr, value, has, ok := parseSCIMEqFilter(w, r.URL.Query().Get("filter"))
	if !ok {
		return
	}
	depts := s.registry.ListDepartments()
	resources := make([]map[string]any, 0, len(depts))
	for _, d := range depts {
		if has {
			switch strings.ToLower(strings.TrimSpace(attr)) {
			case "displayname":
				if !strings.EqualFold(d.Name, value) {
					continue
				}
			case "externalid":
				if d.ExternalID == "" || !strings.EqualFold(d.ExternalID, value) {
					continue
				}
			case "id":
				if !strings.EqualFold(d.Name, value) {
					continue
				}
			default:
				scimError(w, http.StatusBadRequest, "不支持的 Group 过滤属性")
				return
			}
		}
		resources = append(resources, s.scimGroupResource(d))
	}
	scimPaginate(w, r, resources)
}

func parseSCIMGroupMembers(m map[string]any) ([]string, bool) {
	raw, ok := scimSlice(m, "members")
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		switch t := item.(type) {
		case map[string]any:
			if v, ok := scimString(t, "value"); ok && v != "" {
				out = append(out, v)
			}
		case string:
			if strings.TrimSpace(t) != "" {
				out = append(out, strings.TrimSpace(t))
			}
		}
	}
	return out, true
}

func parseSCIMGroupAttrs(m map[string]any) (displayName, externalID, groupAddr string, hasExt, hasAddr bool) {
	displayName, _ = scimString(m, "displayName")
	if v, ok := scimString(m, "externalId"); ok {
		externalID, hasExt = v, true
	}
	if ext, ok := scimMap(m, scimGroupExt); ok {
		if v, ok := scimString(ext, "groupAddress"); ok {
			groupAddr, hasAddr = v, true
		} else {
			hasAddr = true
		}
	}
	if v, ok := scimString(m, "groupAddress"); ok {
		groupAddr, hasAddr = v, true
	}
	return
}

func (s *Server) resolveSCIMGroupMembers(ids []string) ([]string, error) {
	out := make([]string, 0, len(ids))
	seen := map[string]bool{}
	for _, raw := range ids {
		var acct store.Account
		var ok bool
		if _, err := validate.Address(raw); err == nil {
			acct, ok = s.registry.GetAccount(raw)
		}
		if !ok {
			for _, a := range s.registry.ListAccounts("") {
				if a.ExternalID != "" && strings.EqualFold(a.ExternalID, raw) {
					acct, ok = a, true
					break
				}
			}
		}
		if !ok {
			return nil, fmt.Errorf("组成员不存在：%s", raw)
		}
		if !seen[acct.Address] {
			seen[acct.Address] = true
			out = append(out, acct.Address)
		}
	}
	return out, nil
}

// setDepartmentMembers 把部门成员精确同步为指定地址列表，返回受影响的部门名。
func (s *Server) setDepartmentMembers(deptName string, memberAddrs []string) []string {
	newSet := make(map[string]bool, len(memberAddrs))
	for _, a := range memberAddrs {
		newSet[strings.ToLower(strings.TrimSpace(a))] = true
	}
	affected := map[string]bool{deptName: true}
	old := s.registry.AccountsInDepartment(deptName)
	oldSet := map[string]bool{}
	for _, a := range old {
		oldSet[a.Address] = true
		if !newSet[a.Address] {
			cur := a
			cur.Department = ""
			_, _ = s.registry.UpsertAccount(cur)
			affected[deptName] = true
		}
	}
	for addr := range newSet {
		cur, ok := s.registry.GetAccount(addr)
		if !ok {
			continue
		}
		if !strings.EqualFold(cur.Department, deptName) {
			if cur.Department != "" {
				affected[cur.Department] = true
			}
			cur.Department = deptName
			_, _ = s.registry.UpsertAccount(cur)
			affected[deptName] = true
		}
	}
	out := make([]string, 0, len(affected))
	for d := range affected {
		if strings.TrimSpace(d) != "" {
			out = append(out, d)
		}
	}
	return out
}

func (s *Server) syncDirs(ctx context.Context, depts []string) {
	seen := map[string]bool{}
	for _, d := range depts {
		key := strings.ToLower(strings.TrimSpace(d))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		s.syncDepartmentBestEffort(ctx, d)
	}
}

func (s *Server) handleSCIMGroupCreate(w http.ResponseWriter, r *http.Request) {
	var m map[string]any
	if !scimDecode(w, r, &m) {
		return
	}
	display, externalID, groupAddr, _, hasAddr := parseSCIMGroupAttrs(m)
	name, err := validateDepartmentName(display)
	if err != nil {
		scimError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, exists := s.registry.GetDepartment(name); exists {
		scimError(w, http.StatusConflict, "同名组/部门已存在："+name)
		return
	}
	var memberIDs []string
	if ids, ok := parseSCIMGroupMembers(m); ok {
		memberIDs = ids
	}
	addrs, err := s.resolveSCIMGroupMembers(memberIDs)
	if err != nil {
		scimError(w, http.StatusBadRequest, err.Error())
		return
	}
	if hasAddr && groupAddr != "" {
		groupAddr, err = s.validateDepartmentGroupAddress(groupAddr, name)
		if err != nil {
			scimError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	saved, err := s.registry.UpsertDepartment(store.Department{
		Name: name, Description: "由 SCIM 目录同步创建", GroupAddress: groupAddr, ExternalID: externalID,
	})
	if err != nil {
		scimError(w, http.StatusBadRequest, err.Error())
		return
	}
	affected := s.setDepartmentMembers(saved.Name, addrs)
	if saved.GroupAddress != "" {
		if err := s.syncDepartmentGroup(r.Context(), saved.Name); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
			// 回滚成员归属与部门登记。
			s.setDepartmentMembers(saved.Name, nil)
			_ = s.registry.DeleteDepartment(saved.Name)
			scimError(w, http.StatusBadGateway, "动态邮件组同步失败："+describe(err))
			return
		}
	}
	s.syncDirs(r.Context(), affected)
	actor := s.scimActorLabel()
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "scim.group.create", Target: saved.Name, Result: "ok", Detail: "成员 " + itoa(len(addrs)) + " 人"})
	s.registry.RecordDirectorySync("scim:group.create", saved.Name)
	writeSCIM(w, http.StatusCreated, s.scimGroupResource(saved))
}

func (s *Server) handleSCIMGroupGet(w http.ResponseWriter, r *http.Request) {
	d, ok := s.findDepartmentBySCIMID(r.PathValue("id"))
	if !ok {
		scimError(w, http.StatusNotFound, "组/部门不存在")
		return
	}
	writeSCIM(w, http.StatusOK, s.scimGroupResource(d))
}

// updateSCIMGroup 更新部门属性与成员，供 PUT/PATCH 共用。
func (s *Server) updateSCIMGroup(w http.ResponseWriter, r *http.Request, cur store.Department, newName, externalID, groupAddr string, setExt, setAddr, setMembers bool, memberIDs []string) {
	if newName == "" {
		newName = cur.Name
	}
	name, err := validateDepartmentName(newName)
	if err != nil {
		scimError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !strings.EqualFold(name, cur.Name) {
		if _, exists := s.registry.GetDepartment(name); exists {
			scimError(w, http.StatusConflict, "目标组/部门名称已存在："+name)
			return
		}
	}
	targetExt := cur.ExternalID
	if setExt {
		targetExt = externalID
	}
	targetAddr := cur.GroupAddress
	if setAddr {
		targetAddr, err = s.validateDepartmentGroupAddress(groupAddr, cur.Name)
		if err != nil {
			scimError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if setMembers {
		if _, err := s.resolveSCIMGroupMembers(memberIDs); err != nil {
			scimError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	deptName := cur.Name
	if !strings.EqualFold(name, cur.Name) {
		// 部门改名：同步迁移账号归属；任一步失败都回滚，避免留下新旧两个部门或半迁移成员。
		if _, exists := s.registry.GetDepartment(name); exists {
			scimError(w, http.StatusConflict, "目标部门名称已存在")
			return
		}
		if _, err := s.registry.UpsertDepartment(store.Department{
			Name: name, Description: cur.Description, GroupAddress: targetAddr, ExternalID: targetExt,
		}); err != nil {
			scimError(w, http.StatusBadRequest, err.Error())
			return
		}
		migrated := make([]store.Account, 0)
		rollback := func() {
			for _, old := range migrated {
				_, _ = s.registry.UpsertAccount(old)
			}
			_ = s.registry.DeleteDepartment(name)
		}
		for _, a := range s.registry.AccountsInDepartment(cur.Name) {
			old := a
			a.Department = name
			if _, err := s.registry.UpsertAccount(a); err != nil {
				rollback()
				scimError(w, http.StatusInternalServerError, "迁移部门成员失败："+describe(err))
				return
			}
			migrated = append(migrated, old)
		}
		if err := s.registry.DeleteDepartment(cur.Name); err != nil {
			rollback()
			scimError(w, http.StatusInternalServerError, "删除旧部门失败："+describe(err))
			return
		}
		deptName = name
	} else {
		if _, err := s.registry.UpsertDepartment(store.Department{
			Name: name, Description: cur.Description, GroupAddress: targetAddr, ExternalID: targetExt,
		}); err != nil {
			scimError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	oldAddr := cur.GroupAddress
	affected := []string{deptName}
	if setMembers {
		addrs, _ := s.resolveSCIMGroupMembers(memberIDs)
		affected = append(affected, s.setDepartmentMembers(deptName, addrs)...)
	}
	if setAddr && oldAddr != "" && !strings.EqualFold(oldAddr, targetAddr) {
		if err := s.destroyMailingListByAddress(r.Context(), oldAddr); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
			scimError(w, http.StatusBadGateway, "清理旧动态邮件组失败："+describe(err))
			return
		}
	}
	if targetAddr != "" {
		if err := s.syncDepartmentGroup(r.Context(), deptName); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
			scimError(w, http.StatusBadGateway, "动态邮件组同步失败："+describe(err))
			return
		}
	}
	s.syncDirs(r.Context(), affected)
	saved, _ := s.registry.GetDepartment(deptName)
	actor := s.scimActorLabel()
	action := "scim.group.update"
	detail := "更新组属性"
	if setMembers {
		detail = "成员 " + itoa(len(s.registry.AccountsInDepartment(deptName))) + " 人"
	}
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: action, Target: deptName, Result: "ok", Detail: detail})
	s.registry.RecordDirectorySync("scim:group.update", deptName)
	writeSCIM(w, http.StatusOK, s.scimGroupResource(saved))
}

func (s *Server) handleSCIMGroupPut(w http.ResponseWriter, r *http.Request) {
	cur, ok := s.findDepartmentBySCIMID(r.PathValue("id"))
	if !ok {
		scimError(w, http.StatusNotFound, "组/部门不存在")
		return
	}
	var m map[string]any
	if !scimDecode(w, r, &m) {
		return
	}
	display, externalID, groupAddr, _, hasAddr := parseSCIMGroupAttrs(m)
	if strings.TrimSpace(display) == "" {
		scimError(w, http.StatusBadRequest, "displayName 不能为空")
		return
	}
	memberIDs, _ := parseSCIMGroupMembers(m)
	s.updateSCIMGroup(w, r, cur, display, externalID, groupAddr, true, hasAddr, true, memberIDs)
}

func (s *Server) handleSCIMGroupPatch(w http.ResponseWriter, r *http.Request) {
	cur, ok := s.findDepartmentBySCIMID(r.PathValue("id"))
	if !ok {
		scimError(w, http.StatusNotFound, "组/部门不存在")
		return
	}
	var req scimPatchReq
	if !scimDecode(w, r, &req) {
		return
	}
	newName := cur.Name
	externalID := cur.ExternalID
	groupAddr := cur.GroupAddress
	hasExt, hasAddr, hasMembers := false, false, false
	memberSet := map[string]bool{}
	for _, a := range s.registry.AccountsInDepartment(cur.Name) {
		memberSet[a.Address] = true
	}
	resolveMember := func(raw string) (string, error) {
		addrs, err := s.resolveSCIMGroupMembers([]string{raw})
		if err != nil {
			return "", err
		}
		return addrs[0], nil
	}
	for _, op := range req.Operations {
		kind := strings.ToLower(strings.TrimSpace(op.Op))
		path := strings.TrimSpace(op.Path)
		applyAttr := func(p string, val any) error {
			lp := strings.ToLower(strings.TrimPrefix(p, scimGroupExt+":"))
			switch lp {
			case "displayname":
				if str, ok := val.(string); ok {
					newName = str
				}
				return nil
			case "externalid":
				if str, ok := val.(string); ok {
					externalID = str
					hasExt = true
				}
				return nil
			case "groupaddress", "group_address":
				if str, ok := val.(string); ok {
					groupAddr = str
					hasAddr = true
				}
				return nil
			case "members":
				if list, ok := val.([]any); ok {
					memberSet = map[string]bool{}
					for _, item := range list {
						raw := ""
						switch t := item.(type) {
						case map[string]any:
							raw, _ = scimString(t, "value")
						case string:
							raw = strings.TrimSpace(t)
						}
						if raw == "" {
							continue
						}
						addr, err := resolveMember(raw)
						if err != nil {
							return err
						}
						memberSet[addr] = true
					}
					hasMembers = true
				}
				return nil
			}
			return nil
		}
		if path == "" {
			if obj, ok := op.Value.(map[string]any); ok {
				for k, v := range obj {
					if k == scimGroupExt {
						if ext, ok := v.(map[string]any); ok {
							for ek, ev := range ext {
								if err := applyAttr(ek, ev); err != nil {
									scimError(w, http.StatusBadRequest, err.Error())
									return
								}
							}
						}
						continue
					}
					if err := applyAttr(k, v); err != nil {
						scimError(w, http.StatusBadRequest, err.Error())
						return
					}
				}
			}
			continue
		}
		if strings.HasPrefix(strings.ToLower(path), "members[") {
			// 形如 members[value eq "user@example.com"] 的移除操作。
			if kind == "remove" {
				start := strings.Index(path, `"`)
				end := strings.LastIndex(path, `"`)
				if start >= 0 && end > start {
					raw := path[start+1 : end]
					addr, err := resolveMember(raw)
					if err != nil {
						scimError(w, http.StatusBadRequest, err.Error())
						return
					}
					delete(memberSet, addr)
					hasMembers = true
				}
			}
			continue
		}
		switch strings.ToLower(path) {
		case "members":
			switch kind {
			case "replace", "add", "remove":
				list, ok := op.Value.([]any)
				if !ok {
					scimError(w, http.StatusBadRequest, "members 的值必须是数组")
					return
				}
				if kind == "replace" {
					memberSet = map[string]bool{}
				}
				for _, item := range list {
					raw := ""
					switch t := item.(type) {
					case map[string]any:
						raw, _ = scimString(t, "value")
					case string:
						raw = strings.TrimSpace(t)
					}
					if raw == "" {
						continue
					}
					addr, err := resolveMember(raw)
					if err != nil {
						scimError(w, http.StatusBadRequest, err.Error())
						return
					}
					if kind == "remove" {
						delete(memberSet, addr)
					} else {
						memberSet[addr] = true
					}
				}
				hasMembers = true
			default:
				scimError(w, http.StatusBadRequest, "不支持的 PATCH 操作："+op.Op)
				return
			}
		default:
			if kind == "replace" || kind == "add" {
				if err := applyAttr(path, op.Value); err != nil {
					scimError(w, http.StatusBadRequest, err.Error())
					return
				}
			} else if kind == "remove" && strings.EqualFold(path, scimGroupExt+":groupAddress") {
				groupAddr = ""
				hasAddr = true
			} else {
				// 未知属性忽略。
			}
		}
	}
	memberIDs := make([]string, 0, len(memberSet))
	for a := range memberSet {
		memberIDs = append(memberIDs, a)
	}
	s.updateSCIMGroup(w, r, cur, newName, externalID, groupAddr, hasExt, hasAddr, hasMembers, memberIDs)
}

func (s *Server) handleSCIMGroupDelete(w http.ResponseWriter, r *http.Request) {
	cur, ok := s.findDepartmentBySCIMID(r.PathValue("id"))
	if !ok {
		scimError(w, http.StatusNotFound, "组/部门不存在")
		return
	}
	// 先删引擎侧动态邮件组，失败时本地部门与成员保持不变，避免只清空成员留下半成品。
	if cur.GroupAddress != "" {
		if err := s.destroyMailingListByAddress(r.Context(), cur.GroupAddress); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
			scimError(w, http.StatusBadGateway, "删除动态邮件组失败："+describe(err))
			return
		}
	}
	affected := s.setDepartmentMembers(cur.Name, nil)
	if err := s.registry.DeleteDepartment(cur.Name); err != nil {
		scimError(w, http.StatusInternalServerError, describe(err))
		return
	}
	s.syncDirs(r.Context(), affected)
	actor := s.scimActorLabel()
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "scim.group.delete", Target: cur.Name, Result: "ok", Detail: "删除部门组并解除成员归属"})
	s.registry.RecordDirectorySync("scim:group.delete", cur.Name)
	w.WriteHeader(http.StatusNoContent)
}
