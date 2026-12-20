package store

import (
	"path/filepath"
	"testing"
)

func TestSharedMailboxPersistAndRoles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.json")
	r := New(100, path)
	if _, err := r.UpsertDomain(Domain{Name: "example.com", State: StateSynced}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.UpsertAccount(Account{Address: "alice@example.com", State: StateSynced}); err != nil {
		t.Fatal(err)
	}
	smb, err := r.UpsertSharedMailbox(SharedMailbox{
		Address: "sales@example.com", DisplayName: "销售团队", Secret: "enc",
		Members: []SharedMember{{Address: "alice@example.com", Role: "send"}, {Address: "alice@example.com", Role: "readonly"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(smb.Members) != 1 || smb.Members[0].Role != "send" {
		t.Fatalf("成员去重失败: %+v", smb.Members)
	}
	if role, ok := r.SharedRole("sales@example.com", "alice@example.com"); !ok || role != "send" {
		t.Fatalf("角色查询异常: %q %v", role, ok)
	}
	if _, ok := r.SharedRole("sales@example.com", "bob@example.com"); ok {
		t.Fatal("非成员不应有角色")
	}
	if err := r.DeleteDomain("example.com"); err != ErrHasAccounts {
		t.Fatalf("共享邮箱存在时不应允许删除域名: %v", err)
	}
	// 重新加载确认持久化
	r2 := New(100, path)
	got, ok := r2.GetSharedMailbox("sales@example.com")
	if !ok || got.Secret != "enc" || len(got.Members) != 1 {
		t.Fatalf("共享邮箱未持久化: %+v", got)
	}
	r2.RemoveSharedMember("alice@example.com")
	got, _ = r2.GetSharedMailbox("sales@example.com")
	if len(got.Members) != 0 {
		t.Fatalf("成员移除失败: %+v", got.Members)
	}
}

func TestDepartmentMembersAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.json")
	r := New(100, path)
	_, _ = r.UpsertDomain(Domain{Name: "example.com", State: StateSynced})
	_, _ = r.UpsertDepartment(Department{Name: "研发部", Description: "产品研发", GroupAddress: "dev@example.com"})
	_, _ = r.UpsertAccount(Account{Address: "a@example.com", Department: "研发部", State: StateSynced})
	_, _ = r.UpsertAccount(Account{Address: "b@example.com", Department: "研发部", State: StateSynced, Disabled: true})
	_, _ = r.UpsertAccount(Account{Address: "c@example.com", Department: "研发部", State: StateSynced, ForwardTo: "a@example.com"})
	_, _ = r.UpsertAccount(Account{Address: "d@example.com", Department: "研发部", State: StatePending})
	_, _ = r.UpsertAccount(Account{Address: "e@example.com", Department: "市场部", State: StateSynced})
	members := r.DepartmentMembers("研发部")
	if len(members) != 1 || members[0] != "a@example.com" {
		t.Fatalf("活跃成员过滤异常: %v", members)
	}
	if all := r.AccountsInDepartment("研发部"); len(all) != 4 {
		t.Fatalf("部门账号计数异常: %d", len(all))
	}
	r2 := New(100, path)
	d, ok := r2.GetDepartment("研发部")
	if !ok || d.GroupAddress != "dev@example.com" || d.Description != "产品研发" {
		t.Fatalf("部门未持久化: %+v", d)
	}
	a, _ := r2.GetAccount("a@example.com")
	if a.Department != "研发部" {
		t.Fatalf("账号部门未持久化: %+v", a)
	}
	if err := r2.DeleteDepartment("研发部"); err != nil {
		t.Fatal(err)
	}
	if _, ok := r2.GetDepartment("研发部"); ok {
		t.Fatal("部门删除失败")
	}
}
