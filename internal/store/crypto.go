package store

import (
	"sort"
	"strings"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/mailcrypto"
)

// SMIMEKeyRecord 是账号自己的 S/MIME 证书与私钥托管记录；私钥为网关 AES-GCM 密文。
type SMIMEKeyRecord struct {
	CertPEM       string               `json:"cert_pem"`
	PrivateKeyEnc string               `json:"private_key_enc,omitempty"`
	Info          mailcrypto.SMIMEInfo `json:"info"`
	UpdatedAt     time.Time            `json:"updated_at,omitempty"`
}

// PGPKeyRecord 是账号自己的 OpenPGP 公私钥托管记录；私钥为网关 AES-GCM 密文。
type PGPKeyRecord struct {
	PublicArmor   string             `json:"public_armor"`
	PrivateKeyEnc string             `json:"private_key_enc,omitempty"`
	Info          mailcrypto.PGPInfo `json:"info"`
	UpdatedAt     time.Time          `json:"updated_at,omitempty"`
}

// CryptoIdentity 是某个邮箱账号的加密身份与默认发送策略。
type CryptoIdentity struct {
	Address     string          `json:"address"`
	TenantID    string          `json:"tenant_id,omitempty"`
	SMIME       *SMIMEKeyRecord `json:"smime,omitempty"`
	PGP         *PGPKeyRecord   `json:"pgp,omitempty"`
	DefaultMode string          `json:"default_mode,omitempty"` // off | smime_sign | smime_encrypt | smime_sign_encrypt | pgp_sign | pgp_encrypt | pgp_sign_encrypt
	UpdatedAt   time.Time       `json:"updated_at,omitempty"`
}

// CryptoContact 是通讯录级别的收件人公钥/证书（用于给尚未配置账号身份的外部收件人加密）。
type CryptoContact struct {
	Email     string                `json:"email"`
	TenantID  string                `json:"tenant_id,omitempty"`
	Protocol  string                `json:"protocol"` // smime | pgp
	Material  string                `json:"material"` // PEM 证书或 PGP ASCII armor 公钥
	SMIMEInfo *mailcrypto.SMIMEInfo `json:"smime_info,omitempty"`
	PGPInfo   *mailcrypto.PGPInfo   `json:"pgp_info,omitempty"`
	UpdatedAt time.Time             `json:"updated_at,omitempty"`
	UpdatedBy string                `json:"updated_by,omitempty"`
}

func cloneCryptoIdentity(in CryptoIdentity) CryptoIdentity {
	out := in
	out.Address = strings.ToLower(strings.TrimSpace(out.Address))
	if in.SMIME != nil {
		cp := *in.SMIME
		if in.SMIME.Info.EmailAddresses != nil {
			cp.Info.EmailAddresses = append([]string(nil), in.SMIME.Info.EmailAddresses...)
		}
		out.SMIME = &cp
	}
	if in.PGP != nil {
		cp := *in.PGP
		if in.PGP.Info.Identities != nil {
			cp.Info.Identities = append([]string(nil), in.PGP.Info.Identities...)
		}
		out.PGP = &cp
	}
	return out
}

func cloneCryptoContact(in CryptoContact) CryptoContact {
	out := in
	out.Email = strings.ToLower(strings.TrimSpace(out.Email))
	out.Protocol = strings.ToLower(strings.TrimSpace(out.Protocol))
	if in.SMIMEInfo != nil {
		cp := *in.SMIMEInfo
		cp.EmailAddresses = append([]string(nil), in.SMIMEInfo.EmailAddresses...)
		out.SMIMEInfo = &cp
	}
	if in.PGPInfo != nil {
		cp := *in.PGPInfo
		cp.Identities = append([]string(nil), in.PGPInfo.Identities...)
		out.PGPInfo = &cp
	}
	return out
}

// GetCryptoIdentity 返回账号加密身份副本。
func (r *Registry) GetCryptoIdentity(address string) (CryptoIdentity, bool) {
	addr := strings.ToLower(strings.TrimSpace(address))
	r.mu.RLock()
	defer r.mu.RUnlock()
	if id, ok := r.cryptoIdentities[addr]; ok && id != nil {
		return cloneCryptoIdentity(*id), true
	}
	return CryptoIdentity{Address: addr}, false
}

// SaveCryptoIdentity 保存账号加密身份（upsert）。
func (r *Registry) SaveCryptoIdentity(id CryptoIdentity) CryptoIdentity {
	id.Address = strings.ToLower(strings.TrimSpace(id.Address))
	id.TenantID = normalizeTenantID(id.TenantID)
	id.UpdatedAt = time.Now().UTC()
	if id.SMIME == nil && id.PGP == nil && (id.DefaultMode == "" || id.DefaultMode == "off") {
		r.mu.Lock()
		delete(r.cryptoIdentities, id.Address)
		r.saveLocked()
		r.mu.Unlock()
		return id
	}
	cp := cloneCryptoIdentity(id)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cryptoIdentities[cp.Address] = &cp
	r.saveLocked()
	return cloneCryptoIdentity(cp)
}

// DeleteCryptoIdentity 删除账号的加密集身份记录。
func (r *Registry) DeleteCryptoIdentity(address string) {
	addr := strings.ToLower(strings.TrimSpace(address))
	r.mu.Lock()
	delete(r.cryptoIdentities, addr)
	r.saveLocked()
	r.mu.Unlock()
}

// ListCryptoIdentities 列出全部账号加密身份（按地址排序）。
func (r *Registry) ListCryptoIdentities(tenantID string) []CryptoIdentity {
	r.mu.RLock()
	defer r.mu.RUnlock()
	tid := strings.TrimSpace(tenantID)
	out := make([]CryptoIdentity, 0, len(r.cryptoIdentities))
	for _, id := range r.cryptoIdentities {
		if id == nil {
			continue
		}
		if tid != "" && tid != "all" && id.TenantID != normalizeTenantID(tid) {
			continue
		}
		out = append(out, cloneCryptoIdentity(*id))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	return out
}

func cryptoContactKey(tenantID, email string) string {
	return normalizeTenantID(tenantID) + "\x00" + strings.ToLower(strings.TrimSpace(email))
}

// GetCryptoContact 读取指定租户通讯录收件人公钥/证书，防止跨租户替换公钥。
func (r *Registry) GetCryptoContact(tenantID, email string) (CryptoContact, bool) {
	key := cryptoContactKey(tenantID, email)
	r.mu.RLock()
	defer r.mu.RUnlock()
	if c, ok := r.cryptoContacts[key]; ok && c != nil {
		return cloneCryptoContact(*c), true
	}
	return CryptoContact{}, false
}

// SaveCryptoContact 保存通讯录公钥/证书（按租户隔离）。
func (r *Registry) SaveCryptoContact(c CryptoContact) CryptoContact {
	c.Email = strings.ToLower(strings.TrimSpace(c.Email))
	c.TenantID = normalizeTenantID(c.TenantID)
	c.Protocol = strings.ToLower(strings.TrimSpace(c.Protocol))
	c.UpdatedAt = time.Now().UTC()
	cp := cloneCryptoContact(c)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cryptoContacts[cryptoContactKey(cp.TenantID, cp.Email)] = &cp
	r.saveLocked()
	return cloneCryptoContact(cp)
}

// DeleteCryptoContact 删除指定租户通讯录公钥/证书。
func (r *Registry) DeleteCryptoContact(tenantID, email string) {
	key := cryptoContactKey(tenantID, email)
	r.mu.Lock()
	delete(r.cryptoContacts, key)
	r.saveLocked()
	r.mu.Unlock()
}

// ListCryptoContacts 列出通讯录公钥/证书（按邮箱排序）；tenantID 为空或 all 时返回全部。
func (r *Registry) ListCryptoContacts(tenantID string) []CryptoContact {
	tid := strings.TrimSpace(tenantID)
	if tid != "" && tid != "all" {
		tid = normalizeTenantID(tid)
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]CryptoContact, 0, len(r.cryptoContacts))
	for _, c := range r.cryptoContacts {
		if c == nil {
			continue
		}
		if tid != "" && tid != "all" && normalizeTenantID(c.TenantID) != tid {
			continue
		}
		out = append(out, cloneCryptoContact(*c))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Email < out[j].Email })
	return out
}
