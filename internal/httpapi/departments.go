// 部门模型与动态邮件组：账号归属部门，网关把部门活跃成员同步到引擎 x:MailingList。
package httpapi

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode"

	"gitee.com/l-zhiyuan/immutera-mail/internal/jmap"
	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
	"gitee.com/l-zhiyuan/immutera-mail/internal/validate"
)

type departmentCreateReq struct {
	Name         string `json:"name"`
	Description  string `json:"description"`
	GroupAddress string `json:"group_address"`
}

type departmentPatchReq struct {
	Description  *string `json:"description"`
	GroupAddress *string `json:"group_address"`
}

type departmentView struct {
	Name         string    `json:"name"`
	Description  string    `json:"description,omitempty"`
	GroupAddress string    `json:"group_address,omitempty"`
	Members      []string  `json:"members"`
	MemberCount  int       `json:"member_count"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

func (s *Server) departmentViewOf(d store.Department) departmentView {
	members := s.registry.DepartmentMembers(d.Name)
	if members == nil {
		members = []string{}
	}
	return departmentView{
		Name: d.Name, Description: d.Description, GroupAddress: d.GroupAddress,
		Members: members, MemberCount: len(members), CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
	}
}

func (s *Server) departmentByGroupAddress(addr string) (store.Department, bool) {
	addr = strings.ToLower(strings.TrimSpace(addr))
	if addr == "" {
		return store.Department{}, false
	}
	for _, d := range s.registry.ListDepartments() {
		if strings.EqualFold(d.GroupAddress, addr) {
			return d, true
		}
	}
	return store.Department{}, false
}

// validateDepartmentName 校验部门名：1–40 个字符，不允许控制字符。
func validateDepartmentName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", &validate.FieldError{Field: "name", Message: "部门名称不能为空"}
	}
	if len([]rune(name)) > 40 {
		return "", &validate.FieldError{Field: "name", Message: "部门名称不能超过 40 个字符"}
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", &validate.FieldError{Field: "name", Message: "部门名称不能包含控制字符"}
		}
	}
	return name, nil
}

func (s *Server) validateDepartmentDescription(raw string) (string, error) {
	desc := strings.TrimSpace(raw)
	if len([]rune(desc)) > 200 {
		return "", &validate.FieldError{Field: "description", Message: "部门说明不能超过 200 个字符"}
	}
	return desc, nil
}

// validateDepartmentGroupAddress 校验动态组地址：可留空；非空时必须是已登记域名下的地址，
// 且不能与普通账号、共享邮箱或其他部门的动态组冲突。
func (s *Server) validateDepartmentGroupAddress(raw, selfDept string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", nil
	}
	addr, err := validate.Address(v)
	if err != nil {
		return "", &validate.FieldError{Field: "group_address", Message: err.Error()}
	}
	at := strings.LastIndex(addr, "@")
	if _, ok := s.registry.GetDomain(addr[at+1:]); !ok {
		return "", &validate.FieldError{Field: "group_address", Message: "动态组所属域名尚未登记：" + addr[at+1:]}
	}
	if _, ok := s.registry.GetAccount(addr); ok {
		return "", &validate.FieldError{Field: "group_address", Message: "该地址已是普通邮箱账号，不能用作动态组：" + addr}
	}
	if _, ok := s.registry.GetSharedMailbox(addr); ok {
		return "", &validate.FieldError{Field: "group_address", Message: "该地址已是共享邮箱，不能用作动态组：" + addr}
	}
	if d, ok := s.departmentByGroupAddress(addr); ok && !strings.EqualFold(d.Name, selfDept) {
		return "", &validate.FieldError{Field: "group_address", Message: "该地址已被部门「" + d.Name + "」的动态组占用：" + addr}
	}
	return addr, nil
}

// departmentGroupDescription 生成动态组在引擎里的说明文字。
func departmentGroupDescription(d store.Department) string {
	desc := "部门动态组 · " + d.Name
	if strings.TrimSpace(d.Description) != "" {
		desc += " · " + strings.TrimSpace(d.Description)
	}
	r := []rune(desc)
	if len(r) > 200 {
		desc = string(r[:200])
	}
	return desc
}

// syncDepartmentGroup 把部门当前活跃成员同步为引擎里的 MailingList（存在则更新，不存在则创建）。
func (s *Server) syncDepartmentGroup(ctx context.Context, deptName string) error {
	dept, ok := s.registry.GetDepartment(deptName)
	if !ok || strings.TrimSpace(dept.GroupAddress) == "" {
		return nil
	}
	members := s.registry.DepartmentMembers(dept.Name)
	desc := departmentGroupDescription(dept)
	lists, err := s.admin.ListMailingLists(ctx)
	if err != nil {
		return err
	}
	for _, l := range lists {
		if strings.EqualFold(l.Address, dept.GroupAddress) {
			return s.admin.UpdateMailingList(ctx, l.ID, desc, members)
		}
	}
	_, err = s.admin.CreateMailingList(ctx, dept.GroupAddress, desc, members)
	return err
}

// syncDepartmentBestEffort 供账号变更等主流程调用；同步失败只记日志，界面可手动重试。
func (s *Server) syncDepartmentBestEffort(ctx context.Context, deptName string) {
	if strings.TrimSpace(deptName) == "" {
		return
	}
	if err := s.syncDepartmentGroup(ctx, deptName); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
		log.Printf("[department] 同步动态组失败 dept=%s: %v", deptName, err)
	}
}

// destroyMailingListByAddress 按地址查找并删除引擎邮件列表；不存在时视为成功。
func (s *Server) destroyMailingListByAddress(ctx context.Context, addr string) error {
	if strings.TrimSpace(addr) == "" {
		return nil
	}
	lists, err := s.admin.ListMailingLists(ctx)
	if err != nil {
		return err
	}
	for _, l := range lists {
		if strings.EqualFold(l.Address, addr) {
			return s.admin.DestroyMailingList(ctx, l.ID)
		}
	}
	return nil
}

// handleDepartmentList 返回部门列表、动态组地址与当前活跃成员。
func (s *Server) handleDepartmentList(w http.ResponseWriter, r *http.Request, actor string) {
	depts := s.registry.ListDepartments()
	views := make([]departmentView, 0, len(depts))
	for _, d := range depts {
		views = append(views, s.departmentViewOf(d))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": views, "count": len(views)})
}

// handleDepartmentCreate 新建部门；如设置了动态组地址，立即把当前成员同步到引擎。
func (s *Server) handleDepartmentCreate(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.requireAdmin(w, actor) {
		return
	}
	var in departmentCreateReq
	if !decodeJSON(w, r, &in) {
		return
	}
	name, err := validateDepartmentName(in.Name)
	if err != nil {
		apiError(w, err)
		return
	}
	if _, ok := s.registry.GetDepartment(name); ok {
		writeErr(w, http.StatusConflict, "ALREADY_EXISTS", "同名部门已存在："+name)
		return
	}
	desc, err := s.validateDepartmentDescription(in.Description)
	if err != nil {
		apiError(w, err)
		return
	}
	group, err := s.validateDepartmentGroupAddress(in.GroupAddress, name)
	if err != nil {
		apiError(w, err)
		return
	}
	saved, err := s.registry.UpsertDepartment(store.Department{Name: name, Description: desc, GroupAddress: group})
	if err != nil {
		apiError(w, err)
		return
	}
	if saved.GroupAddress != "" {
		if err := s.syncDepartmentGroup(r.Context(), saved.Name); err != nil {
			_ = s.registry.DeleteDepartment(saved.Name)
			s.registry.AppendAudit(store.Audit{
				Actor: actor, Action: "department.create", Target: saved.Name, Result: "failed", Detail: describe(err),
			})
			apiError(w, err)
			return
		}
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "department.create", Target: saved.Name, Result: "ok",
		Detail: "动态组=" + orDash(saved.GroupAddress),
	})
	writeJSON(w, http.StatusCreated, s.departmentViewOf(saved))
}

// handleDepartmentPatch 修改部门说明或动态组地址；动态组地址变化时清理旧组并同步新组。
func (s *Server) handleDepartmentPatch(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.requireAdmin(w, actor) {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	cur, ok := s.registry.GetDepartment(name)
	if !ok {
		apiError(w, store.ErrNotFound)
		return
	}
	var in departmentPatchReq
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Description != nil {
		desc, err := s.validateDepartmentDescription(*in.Description)
		if err != nil {
			apiError(w, err)
			return
		}
		cur.Description = desc
	}
	oldGroup := cur.GroupAddress
	newGroup := oldGroup
	if in.GroupAddress != nil {
		group, err := s.validateDepartmentGroupAddress(*in.GroupAddress, cur.Name)
		if err != nil {
			apiError(w, err)
			return
		}
		newGroup = group
		cur.GroupAddress = group
	}
	saved, err := s.registry.UpsertDepartment(cur)
	if err != nil {
		apiError(w, err)
		return
	}
	changed := oldGroup != newGroup
	if changed {
		if oldGroup != "" {
			if err := s.destroyMailingListByAddress(r.Context(), oldGroup); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
				log.Printf("[department] 清理旧动态组失败 %s: %v", oldGroup, err)
			}
		}
		if saved.GroupAddress != "" {
			if err := s.syncDepartmentGroup(r.Context(), saved.Name); err != nil {
				s.registry.AppendAudit(store.Audit{
					Actor: actor, Action: "department.update", Target: saved.Name, Result: "failed", Detail: describe(err),
				})
				apiError(w, err)
				return
			}
		}
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "department.update", Target: saved.Name, Result: "ok",
		Detail: "动态组=" + orDash(saved.GroupAddress),
	})
	writeJSON(w, http.StatusOK, s.departmentViewOf(saved))
}

// handleDepartmentDelete 删除部门：要求部门下没有账号（含停用/交接中），并清理托管的动态组。
func (s *Server) handleDepartmentDelete(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.requireAdmin(w, actor) {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	cur, ok := s.registry.GetDepartment(name)
	if !ok {
		apiError(w, store.ErrNotFound)
		return
	}
	accounts := s.registry.AccountsInDepartment(cur.Name)
	if len(accounts) > 0 {
		writeErr(w, http.StatusConflict, "DEPARTMENT_HAS_MEMBERS",
			"该部门仍有 "+itoa(len(accounts))+" 个账号（含停用或离职交接中），请先调整成员的所属部门")
		return
	}
	if cur.GroupAddress != "" {
		if err := s.destroyMailingListByAddress(r.Context(), cur.GroupAddress); err != nil && !errors.Is(err, jmap.ErrNoEngine) {
			apiError(w, err)
			return
		}
	}
	if err := s.registry.DeleteDepartment(cur.Name); err != nil {
		apiError(w, err)
		return
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "department.delete", Target: cur.Name, Result: "ok",
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "name": cur.Name})
}

// handleDepartmentSyncAll 手动重新同步全部部门的动态组，返回修复与失败计数。
func (s *Server) handleDepartmentSyncAll(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.requireAdmin(w, actor) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	synced, failed := 0, 0
	failures := make([]map[string]string, 0, 8)
	for _, d := range s.registry.ListDepartments() {
		if strings.TrimSpace(d.GroupAddress) == "" {
			continue
		}
		if err := s.syncDepartmentGroup(ctx, d.Name); err != nil {
			failed++
			if len(failures) < 8 {
				failures = append(failures, map[string]string{"name": d.Name, "group_address": d.GroupAddress, "reason": describe(err)})
			}
			continue
		}
		synced++
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "department.sync", Target: "all", Result: "ok",
		Detail: "synced=" + itoa(synced) + " failed=" + itoa(failed),
	})
	writeJSON(w, http.StatusOK, map[string]any{"synced": synced, "failed": failed, "failures": failures})
}

func orDash(v string) string {
	if strings.TrimSpace(v) == "" {
		return "未设置"
	}
	return v
}
