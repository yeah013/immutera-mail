package store

import (
	"encoding/json"
	"errors"
	"fmt"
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
// 调用方持有 Registry 写锁，因而只有一个生产者；队列满时丢弃尚未被 worker 取走的旧快照后再入队。
func (r *Registry) enqueueSnapshotLocked(st persistedState) {
	r.persistMu.Lock()
	r.persistSeq++
	seq := r.persistSeq
	r.persistMu.Unlock()
	job := persistJob{seq: seq, state: st}
	select {
	case r.persistCh <- job:
		return
	default:
	}
	select {
	case <-r.persistCh:
	default:
	}
	r.persistCh <- job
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
		err := r.persistSnapshot(job.state, &dbRevision)
		r.persistMu.Lock()
		r.persistErr = err
		if job.seq > r.persistedSeq {
			r.persistedSeq = job.seq
		}
		r.persistCond.Broadcast()
		r.persistMu.Unlock()
	}
}

// Flush 等待所有已入队的异步快照完成落盘，并返回最后一次落盘失败原因（成功则为 nil）。
func (r *Registry) Flush() error {
	if !r.asyncPersist {
		return nil
	}
	r.persistMu.Lock()
	for r.persistedSeq < r.persistSeq {
		r.persistCond.Wait()
	}
	err := r.persistErr
	r.persistMu.Unlock()
	return err
}

// writeFileAtomic 写临时文件并 fsync，再原子替换目标文件，最后同步目录项，避免掉电后出现半截快照。
func writeFileAtomic(path string, raw []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return err
		}
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// persistSnapshot 将快照序列化并写入数据库或状态文件；不持有 Registry 写锁。
// 数据库版本冲突时读取当前 revision 重试一次；数据库失败时回退写状态文件，只有数据库与文件都失败才返回错误。
func (r *Registry) persistSnapshot(st persistedState, revision *int64) error {
	raw, err := json.Marshal(st)
	if err != nil {
		log.Printf("[store] 序列化状态失败: %v", err)
		return fmt.Errorf("marshal snapshot: %w", err)
	}
	var dbErr error
	if r.db != nil {
		if err := r.saveDB(raw, *revision); err == nil {
			*revision++
			return nil
		} else if errors.Is(err, errSnapshotConflict) {
			// 乐观锁冲突：通常是启动时数据库不可用导致本地 revision=0，或数据库快照版本已前进；读取当前版本重试一次。
			if _, curRev, _, ok, lerr := r.loadDB(); lerr == nil && ok {
				if err2 := r.saveDB(raw, curRev); err2 == nil {
					*revision = curRev + 1
					log.Printf("[store] PostgreSQL 快照版本冲突，已按当前 revision=%d 重试成功", curRev)
					return nil
				} else {
					dbErr = err2
				}
			} else if lerr != nil {
				dbErr = lerr
			} else {
				dbErr = err
			}
			log.Printf("[store] PostgreSQL 快照写入失败，回退状态文件: %v", dbErr)
		} else {
			dbErr = err
			log.Printf("[store] 写入 PostgreSQL 失败，回退状态文件: %v", err)
		}
	}
	if r.path == "" {
		if dbErr != nil {
			return dbErr
		}
		return nil
	}
	if err := writeFileAtomic(r.path, raw, 0o600); err != nil {
		log.Printf("[store] 写入状态文件失败: %v", err)
		if dbErr != nil {
			return fmt.Errorf("postgres: %v; file: %w", dbErr, err)
		}
		return err
	}
	return nil
}
