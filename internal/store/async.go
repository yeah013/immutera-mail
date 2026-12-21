package store

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sort"
)

type persistJob struct {
	seq   uint64
	state persistedState
}

func cloneStringSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	return append([]string(nil), in...)
}

// snapshotLocked 在写锁内复制一份完全独立的状态快照；调用方必须持有写锁。
// 这里只做结构体与切片复制，不做 JSON 序列化与 IO，耗时远小于同步落盘。
func (r *Registry) snapshotLocked() persistedState {
	st := persistedState{
		Audit:             append([]Audit(nil), r.audit...),
		LoginEvents:       append([]LoginEvent(nil), r.loginEvents...),
		DirectorySync:     r.directory,
		RevokedBefore:     make(map[string]int64, len(r.revokedBefore)),
		SendCounts:        make(map[string]sendCounter, len(r.sendCounts)),
		Signatures:        make(map[string]SignatureConfig, len(r.signatures)),
		SieveRules:        make(map[string][]SieveRule, len(r.sieveRules)),
		Vacations:         make(map[string]VacationConfig, len(r.vacations)),
		DLPPolicies:       make(map[string]*DLPPolicy, len(r.dlpPolicies)),
		Tenants:           make([]Tenant, 0, len(r.tenants)),
		Domains:           make([]Domain, 0, len(r.domains)),
		Accounts:          make([]Account, 0, len(r.accounts)),
		SharedMailboxes:   make([]SharedMailbox, 0, len(r.sharedMailboxes)),
		Departments:       make([]Department, 0, len(r.departments)),
		CloudAttachments:  make([]CloudAttachment, 0, len(r.cloud)),
		Templates:         make([]MailTemplate, 0, len(r.templates)),
		Webhooks:          make([]Webhook, 0, len(r.webhooks)),
		PushSubscriptions: make([]PushSubscription, 0, len(r.pushSubs)),
		PushAccounts:      make([]PushAccount, 0, len(r.pushAccounts)),
		AccountSecurity:   make([]AccountSecurity, 0, len(r.security)),
		DLPApprovals:      make([]DLPApproval, 0, len(r.dlpApprovals)),
		CryptoIdentities:  make([]CryptoIdentity, 0, len(r.cryptoIdentities)),
		CryptoContacts:    make([]CryptoContact, 0, len(r.cryptoContacts)),
	}
	for k, v := range r.revokedBefore {
		st.RevokedBefore[k] = v
	}
	for k, v := range r.sendCounts {
		st.SendCounts[k] = v
	}
	for k, v := range r.signatures {
		st.Signatures[k] = v
	}
	for k, rules := range r.sieveRules {
		if rules != nil {
			st.SieveRules[k] = append([]SieveRule(nil), rules...)
		}
	}
	for k, v := range r.vacations {
		st.Vacations[k] = v
	}
	for k, pol := range r.dlpPolicies {
		if pol == nil {
			continue
		}
		cp := cloneDLPPolicy(*pol)
		st.DLPPolicies[k] = &cp
	}
	for _, t := range r.tenants {
		st.Tenants = append(st.Tenants, *t)
	}
	for _, d := range r.domains {
		cp := *d
		cp.Aliases = cloneStringSlice(d.Aliases)
		st.Domains = append(st.Domains, cp)
	}
	for _, a := range r.accounts {
		cp := *a
		cp.Aliases = cloneStringSlice(a.Aliases)
		st.Accounts = append(st.Accounts, cp)
	}
	for _, m := range r.sharedMailboxes {
		cp := *m
		cp.Members = append([]SharedMember(nil), m.Members...)
		st.SharedMailboxes = append(st.SharedMailboxes, cp)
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
		cp := *w
		cp.Deliveries = append([]WebhookDelivery(nil), w.Deliveries...)
		st.Webhooks = append(st.Webhooks, cp)
	}
	for _, ps := range r.pushSubs {
		st.PushSubscriptions = append(st.PushSubscriptions, *ps)
	}
	for _, pa := range r.pushAccounts {
		st.PushAccounts = append(st.PushAccounts, pa)
	}
	for _, sec := range r.security {
		cp := *sec
		cp.MFARecoveryHashes = cloneStringSlice(sec.MFARecoveryHashes)
		st.AccountSecurity = append(st.AccountSecurity, cp)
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
	return st
}

func (r *Registry) startPersistWorker() {
	if !r.asyncPersist || r.persistCh == nil {
		return
	}
	go r.persistLoop(r.revision)
}

// enqueueSnapshotLocked 把最新快照放入容量 1 的队列；worker 忙时只保留最新一份，天然合并突发写入。
func (r *Registry) enqueueSnapshotLocked(st persistedState) {
	r.persistMu.Lock()
	r.persistSeq++
	seq := r.persistSeq
	r.persistMu.Unlock()
	job := persistJob{seq: seq, state: st}
	select {
	case r.persistCh <- job:
	default:
		select {
		case <-r.persistCh:
		default:
		}
		select {
		case r.persistCh <- job:
		default:
			log.Printf("[store] 异步持久化队列繁忙，快照序号 %d 等待后续合并写入", seq)
		}
	}
}

func (r *Registry) persistLoop(dbRevision int64) {
	for job := range r.persistCh {
		// 连续写入时合并为最新快照，避免重复序列化与落盘。
		for {
			select {
			case next := <-r.persistCh:
				job = next
				continue
			default:
			}
			break
		}
		r.persistSnapshot(job.state, &dbRevision)
		r.persistMu.Lock()
		if job.seq > r.persistedSeq {
			r.persistedSeq = job.seq
		}
		r.persistCond.Broadcast()
		r.persistMu.Unlock()
	}
}

// Flush 等待所有已入队的异步快照完成落盘，用于优雅停机或关键操作后确认持久化。
func (r *Registry) Flush() {
	if !r.asyncPersist {
		return
	}
	r.persistMu.Lock()
	for r.persistedSeq < r.persistSeq {
		r.persistCond.Wait()
	}
	r.persistMu.Unlock()
}

// persistSnapshot 将快照序列化并写入数据库或状态文件；不持有 Registry 写锁。
func (r *Registry) persistSnapshot(st persistedState, revision *int64) {
	raw, err := json.Marshal(st)
	if err != nil {
		log.Printf("[store] 序列化状态失败: %v", err)
		return
	}
	if r.db != nil {
		if err := r.saveDB(raw, *revision); err == nil {
			*revision++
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
