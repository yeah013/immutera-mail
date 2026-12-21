// 第 4 阶段：邮件加密与认证（S/MIME / OpenPGP 密钥托管、签名加密外发、收信解密验签）。
package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/jmap"
	"gitee.com/l-zhiyuan/immutera-mail/internal/mailcrypto"
	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
	"gitee.com/l-zhiyuan/immutera-mail/internal/validate"
	pgp "github.com/ProtonMail/go-crypto/openpgp"
)

var validCryptoModes = map[string]bool{
	"off": true, "smime_sign": true, "smime_encrypt": true, "smime_sign_encrypt": true,
	"pgp_sign": true, "pgp_encrypt": true, "pgp_sign_encrypt": true,
}

func parseCryptoMode(mode string) (protocol string, sign, encrypt bool, err error) {
	m := strings.ToLower(strings.TrimSpace(mode))
	if m == "" || m == "off" {
		return "", false, false, nil
	}
	switch m {
	case "smime_sign":
		return "smime", true, false, nil
	case "smime_encrypt":
		return "smime", false, true, nil
	case "smime_sign_encrypt":
		return "smime", true, true, nil
	case "pgp_sign":
		return "pgp", true, false, nil
	case "pgp_encrypt":
		return "pgp", false, true, nil
	case "pgp_sign_encrypt":
		return "pgp", true, true, nil
	}
	return "", false, false, fmt.Errorf("不支持的加密方式：%s", mode)
}

func (s *Server) canManageCryptoAddress(actor, addr string) bool {
	actor = strings.ToLower(strings.TrimSpace(actor))
	addr = strings.ToLower(strings.TrimSpace(addr))
	if actor == "" || addr == "" {
		return false
	}
	if actor == addr {
		return true
	}
	if !s.canAdmin(actor) {
		return false
	}
	if s.adminScope(actor).Super || s.canManageAddress(actor, addr) {
		return true
	}
	if sh, ok := s.registry.GetSharedMailbox(addr); ok {
		sc := s.adminScope(actor)
		return sc.Super || (sc.TenantID != "" && sh.TenantID == sc.TenantID)
	}
	return false
}

func cryptoIdentityView(id store.CryptoIdentity) map[string]any {
	out := map[string]any{
		"address": id.Address, "tenant_id": id.TenantID, "default_mode": id.DefaultMode,
		"updated_at": id.UpdatedAt,
	}
	if id.SMIME != nil {
		info := id.SMIME.Info
		info.HasPrivateKey = id.SMIME.PrivateKeyEnc != ""
		out["smime"] = map[string]any{
			"info": info, "has_private_key": id.SMIME.PrivateKeyEnc != "", "updated_at": id.SMIME.UpdatedAt,
		}
	}
	if id.PGP != nil {
		info := id.PGP.Info
		info.HasPrivateKey = id.PGP.PrivateKeyEnc != ""
		out["pgp"] = map[string]any{
			"info": info, "has_private_key": id.PGP.PrivateKeyEnc != "", "public_armor": id.PGP.PublicArmor,
			"updated_at": id.PGP.UpdatedAt,
		}
	}
	return out
}

func (s *Server) handleCryptoOverview(w http.ResponseWriter, r *http.Request, actor string) {
	sc := s.adminScope(actor)
	if !sc.Super && sc.TenantID == "" {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", "仅管理员可以查看加密与认证配置")
		return
	}
	tid := ""
	if !sc.Super {
		tid = sc.TenantID
	}
	ids := s.registry.ListCryptoIdentities(tid)
	views := make([]map[string]any, 0, len(ids))
	smimeReady, pgpReady := 0, 0
	for _, id := range ids {
		if id.SMIME != nil && id.SMIME.PrivateKeyEnc != "" {
			smimeReady++
		}
		if id.PGP != nil && id.PGP.PrivateKeyEnc != "" {
			pgpReady++
		}
		views = append(views, cryptoIdentityView(id))
	}
	accounts := make([]map[string]any, 0)
	for _, a := range s.registry.ListAccounts("") {
		if tid != "" && s.registry.TenantOfAddress(a.Address) != tid {
			continue
		}
		accounts = append(accounts, map[string]any{
			"address": a.Address, "display_name": a.DisplayName, "domain": a.Domain, "disabled": a.Disabled,
		})
	}
	sort.Slice(accounts, func(i, j int) bool { return accounts[i]["address"].(string) < accounts[j]["address"].(string) })
	contacts := s.registry.ListCryptoContacts(tid)
	writeJSON(w, http.StatusOK, map[string]any{
		"tenant_id": tid, "identities": views, "contacts": contacts,
		"accounts": accounts, "modes": validCryptoModes,
		"stats": map[string]any{"identities": len(ids), "smime_ready": smimeReady, "pgp_ready": pgpReady, "contacts": len(contacts)},
		"transport": map[string]any{
			"force_https": s.cfg.ForceHTTPS, "mta_sts_mode": s.cfg.MTASTSMode,
			"mta_sts_mx": s.cfg.MTASTSMX, "mta_sts_max_age": s.cfg.MTASTSMaxAge,
		},
	})
}

func (s *Server) handleCryptoMe(w http.ResponseWriter, r *http.Request, actor string) {
	id, have := s.registry.GetCryptoIdentity(actor)
	view := cryptoIdentityView(id)
	view["ready"] = map[string]any{
		"smime_sign": have && id.SMIME != nil && id.SMIME.PrivateKeyEnc != "",
		"pgp_sign":   have && id.PGP != nil && id.PGP.PrivateKeyEnc != "",
	}
	view["protocols"] = map[string]any{
		"smime": id.SMIME != nil, "pgp": id.PGP != nil,
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) saveCryptoIdentityFor(w http.ResponseWriter, actor, address string, mutate func(*store.CryptoIdentity) error) bool {
	addr := strings.ToLower(strings.TrimSpace(address))
	if _, err := validate.Address(addr); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "邮箱地址格式不正确")
		return false
	}
	if !s.canManageCryptoAddress(actor, addr) {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", "无权管理该账号的加密身份")
		return false
	}
	id, _ := s.registry.GetCryptoIdentity(addr)
	if id.Address == "" {
		id.Address = addr
		id.TenantID = s.registry.TenantOfAddress(addr)
	}
	if err := mutate(&id); err != nil {
		writeErr(w, http.StatusBadRequest, "CRYPTO_INVALID", err.Error())
		return false
	}
	if id.SMIME == nil && id.PGP == nil && (id.DefaultMode == "" || id.DefaultMode == "off") {
		s.registry.DeleteCryptoIdentity(addr)
	} else {
		s.registry.SaveCryptoIdentity(id)
	}
	return true
}

// addressMatchesSMIME 确认证书 SAN 中包含目标邮箱；不匹配时拒绝绑定。
func addressMatchesSMIME(cert *mailcrypto.SMIMEInfo, email string) bool {
	email = strings.ToLower(strings.TrimSpace(email))
	if len(cert.EmailAddresses) == 0 {
		return cert.Email != "" && strings.EqualFold(cert.Email, email)
	}
	for _, e := range cert.EmailAddresses {
		if strings.EqualFold(strings.TrimSpace(e), email) {
			return true
		}
	}
	return false
}

func pgpInfoMatchesEmail(info *mailcrypto.PGPInfo, email string) bool {
	email = strings.ToLower(strings.TrimSpace(email))
	if info == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(info.Email), email) {
		return true
	}
	for _, id := range info.Identities {
		if strings.Contains(strings.ToLower(id), "<"+email+">") {
			return true
		}
	}
	return false
}

func (s *Server) handleCryptoSMIMEPut(w http.ResponseWriter, r *http.Request, actor string) {
	addr := strings.ToLower(strings.TrimSpace(r.PathValue("address")))
	var in struct {
		CertPEM       string `json:"cert_pem"`
		PrivateKeyPEM string `json:"private_key_pem"`
		Password      string `json:"password"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_JSON", "请求体格式不正确")
		return
	}
	if strings.TrimSpace(in.CertPEM) == "" || strings.TrimSpace(in.PrivateKeyPEM) == "" {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "请同时提供证书与私钥 PEM")
		return
	}
	res, err := mailcrypto.ParseSMIME(in.CertPEM, in.PrivateKeyPEM, in.Password)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "CRYPTO_INVALID", err.Error())
		return
	}
	if !addressMatchesSMIME(&res.Info, addr) {
		writeErr(w, http.StatusBadRequest, "CRYPTO_INVALID", "证书中的邮箱地址与账号 "+addr+" 不一致")
		return
	}
	if res.Info.Expired {
		writeErr(w, http.StatusBadRequest, "CRYPTO_INVALID", "证书已过期，不能作为发信签名证书")
		return
	}
	enc, err := s.encryptSecret(res.PrivatePEM)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "CRYPTO_STORE_FAILED", "私钥托管加密失败")
		return
	}
	ok := s.saveCryptoIdentityFor(w, actor, addr, func(id *store.CryptoIdentity) error {
		id.SMIME = &store.SMIMEKeyRecord{CertPEM: res.CertPEM, PrivateKeyEnc: enc, Info: res.Info, UpdatedAt: time.Now().UTC()}
		return nil
	})
	if !ok {
		return
	}
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "crypto.smime_update", Target: addr, Result: "ok", Detail: "来源=上传；证书=" + res.Info.Fingerprint[:16] + "；到期=" + res.Info.NotAfter.Format("2006-01-02")})
	id, _ := s.registry.GetCryptoIdentity(addr)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "identity": cryptoIdentityView(id)})
}

func (s *Server) handleCryptoSMIMEGenerate(w http.ResponseWriter, r *http.Request, actor string) {
	addr := strings.ToLower(strings.TrimSpace(r.PathValue("address")))
	var in struct {
		CommonName string `json:"common_name"`
		ValidDays  int    `json:"valid_days"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in)
	}
	if strings.TrimSpace(in.CommonName) == "" {
		if acct, ok := s.registry.GetAccount(addr); ok && acct.DisplayName != "" {
			in.CommonName = acct.DisplayName
		} else {
			in.CommonName = addr
		}
	}
	res, err := mailcrypto.GenerateSMIME(in.CommonName, addr, in.ValidDays)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "CRYPTO_INVALID", err.Error())
		return
	}
	enc, err := s.encryptSecret(res.PrivatePEM)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "CRYPTO_STORE_FAILED", "私钥托管加密失败")
		return
	}
	ok := s.saveCryptoIdentityFor(w, actor, addr, func(id *store.CryptoIdentity) error {
		id.SMIME = &store.SMIMEKeyRecord{CertPEM: res.CertPEM, PrivateKeyEnc: enc, Info: res.Info, UpdatedAt: time.Now().UTC()}
		return nil
	})
	if !ok {
		return
	}
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "crypto.smime_generate", Target: addr, Result: "ok", Detail: "自签证书；到期=" + res.Info.NotAfter.Format("2006-01-02")})
	id, _ := s.registry.GetCryptoIdentity(addr)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "identity": cryptoIdentityView(id), "message": "已生成自签名 S/MIME 证书；对接外部客户时建议替换为受信任 CA 签发的证书"})
}

func (s *Server) handleCryptoSMIMEDelete(w http.ResponseWriter, r *http.Request, actor string) {
	addr := strings.ToLower(strings.TrimSpace(r.PathValue("address")))
	ok := s.saveCryptoIdentityFor(w, actor, addr, func(id *store.CryptoIdentity) error {
		id.SMIME = nil
		if strings.HasPrefix(id.DefaultMode, "smime_") {
			id.DefaultMode = "off"
		}
		return nil
	})
	if !ok {
		return
	}
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "crypto.smime_delete", Target: addr, Result: "ok"})
	id, _ := s.registry.GetCryptoIdentity(addr)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "identity": cryptoIdentityView(id)})
}

func (s *Server) handleCryptoPGPPut(w http.ResponseWriter, r *http.Request, actor string) {
	addr := strings.ToLower(strings.TrimSpace(r.PathValue("address")))
	var in struct {
		PublicKey  string `json:"public_key"`
		PrivateKey string `json:"private_key"`
		Passphrase string `json:"passphrase"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_JSON", "请求体格式不正确")
		return
	}
	if strings.TrimSpace(in.PrivateKey) == "" {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "请提供 PGP 私钥（ASCII armor）")
		return
	}
	ident, err := mailcrypto.ParsePGPPrivate(in.PrivateKey, in.PublicKey, in.Passphrase)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "CRYPTO_INVALID", err.Error())
		return
	}
	if !pgpInfoMatchesEmail(&ident.Info, addr) {
		writeErr(w, http.StatusBadRequest, "CRYPTO_INVALID", "PGP 密钥中的邮箱与账号 "+addr+" 不一致")
		return
	}
	enc, err := s.encryptSecret(ident.PrivateArmor)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "CRYPTO_STORE_FAILED", "私钥托管加密失败")
		return
	}
	ok := s.saveCryptoIdentityFor(w, actor, addr, func(id *store.CryptoIdentity) error {
		id.PGP = &store.PGPKeyRecord{PublicArmor: ident.PublicArmor, PrivateKeyEnc: enc, Info: ident.Info, UpdatedAt: time.Now().UTC()}
		return nil
	})
	if !ok {
		return
	}
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "crypto.pgp_update", Target: addr, Result: "ok", Detail: "KeyID=" + ident.Info.KeyID})
	id, _ := s.registry.GetCryptoIdentity(addr)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "identity": cryptoIdentityView(id)})
}

func (s *Server) handleCryptoPGPGenerate(w http.ResponseWriter, r *http.Request, actor string) {
	addr := strings.ToLower(strings.TrimSpace(r.PathValue("address")))
	var in struct {
		Name      string `json:"name"`
		ValidDays int    `json:"valid_days"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in)
	}
	if strings.TrimSpace(in.Name) == "" {
		if acct, ok := s.registry.GetAccount(addr); ok && acct.DisplayName != "" {
			in.Name = acct.DisplayName
		} else {
			in.Name = addr
		}
	}
	ident, err := mailcrypto.GeneratePGP(in.Name, addr, in.ValidDays)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "CRYPTO_INVALID", err.Error())
		return
	}
	enc, err := s.encryptSecret(ident.PrivateArmor)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "CRYPTO_STORE_FAILED", "私钥托管加密失败")
		return
	}
	ok := s.saveCryptoIdentityFor(w, actor, addr, func(id *store.CryptoIdentity) error {
		id.PGP = &store.PGPKeyRecord{PublicArmor: ident.PublicArmor, PrivateKeyEnc: enc, Info: ident.Info, UpdatedAt: time.Now().UTC()}
		return nil
	})
	if !ok {
		return
	}
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "crypto.pgp_generate", Target: addr, Result: "ok", Detail: "KeyID=" + ident.Info.KeyID})
	id, _ := s.registry.GetCryptoIdentity(addr)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "identity": cryptoIdentityView(id), "message": "已生成 OpenPGP 密钥对（RSA 2048）"})
}

func (s *Server) handleCryptoPGPDelete(w http.ResponseWriter, r *http.Request, actor string) {
	addr := strings.ToLower(strings.TrimSpace(r.PathValue("address")))
	ok := s.saveCryptoIdentityFor(w, actor, addr, func(id *store.CryptoIdentity) error {
		id.PGP = nil
		if strings.HasPrefix(id.DefaultMode, "pgp_") {
			id.DefaultMode = "off"
		}
		return nil
	})
	if !ok {
		return
	}
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "crypto.pgp_delete", Target: addr, Result: "ok"})
	id, _ := s.registry.GetCryptoIdentity(addr)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "identity": cryptoIdentityView(id)})
}

func (s *Server) handleCryptoPreferencesPut(w http.ResponseWriter, r *http.Request, actor string) {
	addr := strings.ToLower(strings.TrimSpace(r.PathValue("address")))
	var in struct {
		DefaultMode string `json:"default_mode"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_JSON", "请求体格式不正确")
		return
	}
	mode := strings.ToLower(strings.TrimSpace(in.DefaultMode))
	if !validCryptoModes[mode] {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "default_mode 取值不合法")
		return
	}
	ok := s.saveCryptoIdentityFor(w, actor, addr, func(id *store.CryptoIdentity) error {
		if mode != "off" && strings.HasPrefix(mode, "smime_") && (id.SMIME == nil || id.SMIME.PrivateKeyEnc == "") {
			return errors.New("尚未配置 S/MIME 证书与私钥，不能设为默认加密方式")
		}
		if mode != "off" && strings.HasPrefix(mode, "pgp_") && (id.PGP == nil || id.PGP.PrivateKeyEnc == "") {
			return errors.New("尚未配置 PGP 私钥，不能设为默认加密方式")
		}
		id.DefaultMode = mode
		return nil
	})
	if !ok {
		return
	}
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "crypto.preference", Target: addr, Result: "ok", Detail: "默认加密方式=" + mode})
	id, _ := s.registry.GetCryptoIdentity(addr)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "identity": cryptoIdentityView(id)})
}

func (s *Server) handleCryptoContactPut(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.canAdmin(actor) {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", "仅管理员可以维护联系人公钥/证书")
		return
	}
	sc := s.adminScope(actor)
	var in struct {
		Email    string `json:"email"`
		TenantID string `json:"tenant_id"`
		Protocol string `json:"protocol"`
		Material string `json:"material"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_JSON", "请求体格式不正确")
		return
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if _, err := validate.Address(email); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "联系人邮箱格式不正确")
		return
	}
	proto := strings.ToLower(strings.TrimSpace(in.Protocol))
	tid := strings.TrimSpace(sc.TenantID)
	if sc.Super {
		tid = strings.TrimSpace(in.TenantID)
		if tid == "" {
			tid = "default"
		}
	}
	contact := store.CryptoContact{Email: email, TenantID: tid, Protocol: proto, Material: strings.TrimSpace(in.Material), UpdatedBy: actor}
	switch proto {
	case "smime":
		_, info, err := mailcrypto.ParseSMIMECertificate(in.Material)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "CRYPTO_INVALID", err.Error())
			return
		}
		if !addressMatchesSMIME(&info, email) {
			writeErr(w, http.StatusBadRequest, "CRYPTO_INVALID", "证书中的邮箱与联系人地址不一致")
			return
		}
		if info.Expired {
			writeErr(w, http.StatusBadRequest, "CRYPTO_INVALID", "证书已过期")
			return
		}
		contact.SMIMEInfo = &info
	case "pgp":
		_, info, err := mailcrypto.ParsePGPPublic(in.Material)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "CRYPTO_INVALID", err.Error())
			return
		}
		if !pgpInfoMatchesEmail(&info, email) {
			writeErr(w, http.StatusBadRequest, "CRYPTO_INVALID", "PGP 公钥中的邮箱与联系人地址不一致")
			return
		}
		contact.PGPInfo = &info
	default:
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "protocol 仅支持 smime 或 pgp")
		return
	}
	saved := s.registry.SaveCryptoContact(contact)
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "crypto.contact_update", Target: email, Result: "ok", Detail: "协议=" + proto})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "contact": saved})
}

func (s *Server) handleCryptoContactDelete(w http.ResponseWriter, r *http.Request, actor string) {
	if !s.canAdmin(actor) {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", "仅管理员可以删除联系人公钥/证书")
		return
	}
	email := strings.ToLower(strings.TrimSpace(r.PathValue("email")))
	sc := s.adminScope(actor)
	tid := strings.TrimSpace(sc.TenantID)
	if sc.Super {
		tid = strings.TrimSpace(r.URL.Query().Get("tenant_id"))
		if tid == "" {
			tid = "default"
		}
	}
	s.registry.DeleteCryptoContact(tid, email)
	s.registry.AppendAudit(store.Audit{Actor: actor, Action: "crypto.contact_delete", Target: email, Result: "ok"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------- 加密材料加载 ----------

func (s *Server) loadSMIMEIdentity(addr string) (*mailcrypto.SMIMEIdentity, error) {
	id, ok := s.registry.GetCryptoIdentity(addr)
	if !ok || id.SMIME == nil || strings.TrimSpace(id.SMIME.PrivateKeyEnc) == "" {
		return nil, fmt.Errorf("账号 %s 尚未配置 S/MIME 证书与私钥", addr)
	}
	keyPEM, err := s.decryptSecret(id.SMIME.PrivateKeyEnc)
	if err != nil {
		return nil, fmt.Errorf("S/MIME 私钥托管密文无法解密：%v", err)
	}
	ident, err := mailcrypto.LoadSMIMEIdentity(id.SMIME.CertPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("S/MIME 身份加载失败：%v", err)
	}
	return ident, nil
}

func (s *Server) loadPGPIdentity(addr string) (*mailcrypto.PGPIdentity, error) {
	id, ok := s.registry.GetCryptoIdentity(addr)
	if !ok || id.PGP == nil || strings.TrimSpace(id.PGP.PrivateKeyEnc) == "" {
		return nil, fmt.Errorf("账号 %s 尚未配置 PGP 私钥", addr)
	}
	privArmor, err := s.decryptSecret(id.PGP.PrivateKeyEnc)
	if err != nil {
		return nil, fmt.Errorf("PGP 私钥托管密文无法解密：%v", err)
	}
	ident, err := mailcrypto.ParsePGPPrivate(privArmor, id.PGP.PublicArmor, "")
	if err != nil {
		return nil, fmt.Errorf("PGP 身份加载失败：%v", err)
	}
	return ident, nil
}

func (s *Server) lookupSMIMECert(tenantID, email string) (*x509.Certificate, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	var pemText string
	if id, ok := s.registry.GetCryptoIdentity(email); ok && id.SMIME != nil {
		pemText = id.SMIME.CertPEM
	} else if c, ok := s.registry.GetCryptoContact(tenantID, email); ok && c.Protocol == "smime" {
		pemText = c.Material
	}
	if strings.TrimSpace(pemText) == "" {
		return nil, fmt.Errorf("收件人 %s 尚未登记 S/MIME 证书", email)
	}
	cert, info, err := mailcrypto.ParseSMIMECertificate(pemText)
	if err != nil {
		return nil, fmt.Errorf("收件人 %s 的 S/MIME 证书无效：%v", email, err)
	}
	if info.Expired {
		return nil, fmt.Errorf("收件人 %s 的 S/MIME 证书已过期", email)
	}
	return cert, nil
}

func (s *Server) lookupPGPEntity(tenantID, email string) (*pgp.Entity, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	var armorText string
	if id, ok := s.registry.GetCryptoIdentity(email); ok && id.PGP != nil {
		armorText = id.PGP.PublicArmor
	} else if c, ok := s.registry.GetCryptoContact(tenantID, email); ok && c.Protocol == "pgp" {
		armorText = c.Material
	}
	if strings.TrimSpace(armorText) == "" {
		return nil, fmt.Errorf("收件人 %s 尚未登记 PGP 公钥", email)
	}
	ent, info, err := mailcrypto.ParsePGPPublic(armorText)
	if err != nil {
		return nil, fmt.Errorf("收件人 %s 的 PGP 公钥无效：%v", email, err)
	}
	if info.Expired {
		return nil, fmt.Errorf("收件人 %s 的 PGP 公钥已过期", email)
	}
	return ent, nil
}

func (s *Server) readAttachmentForRaw(ctx context.Context, svc *jmap.MailService, blobID, name, typ string) ([]byte, error) {
	resp, err := svc.DownloadBlob(ctx, blobID, name, typ)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("附件 %s 读取失败（HTTP %d）", name, resp.StatusCode)
	}
	const maxAtt = 25 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAtt+1))
	if err != nil {
		return nil, fmt.Errorf("附件 %s 读取失败：%v", name, err)
	}
	if int64(len(data)) > maxAtt {
		return nil, fmt.Errorf("加密邮件附件 %s 超过 25 MB 上限", name)
	}
	return data, nil
}

func (s *Server) displayNameFor(mailbox string) string {
	if acct, ok := s.registry.GetAccount(mailbox); ok && strings.TrimSpace(acct.DisplayName) != "" {
		return acct.DisplayName
	}
	return ""
}

func randomMessageID(mailbox string) string {
	domain := "immutera.local"
	if i := strings.LastIndex(mailbox, "@"); i >= 0 && i+1 < len(mailbox) {
		domain = mailbox[i+1:]
	}
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("<%d@%s>", time.Now().UnixNano(), domain)
	}
	return "<" + hex.EncodeToString(b) + "@" + domain + ">"
}

// buildCryptoRaw 按发送模式组装签名/加密后的 RFC822 原文。
func (s *Server) buildCryptoRaw(ctx context.Context, svc *jmap.MailService, mailbox, actor string, out jmap.Outgoing, mode string) ([]byte, error) {
	proto, sign, encrypt, err := parseCryptoMode(mode)
	if err != nil {
		return nil, err
	}
	if proto == "" {
		return nil, errors.New("未指定加密方式")
	}
	opts := mailcrypto.Options{Protocol: proto, Sign: sign, Encrypt: encrypt}
	tenantID := s.registry.TenantOfAddress(actor)
	switch proto {
	case "smime":
		if sign {
			ident, err := s.loadSMIMEIdentity(mailbox)
			if err != nil {
				return nil, err
			}
			opts.SMIMESigner = ident
		}
		if encrypt {
			seen := map[string]bool{}
			recipients := append(append(append([]string{}, out.To...), out.Cc...), out.Bcc...)
			for _, addr := range recipients {
				email := strings.ToLower(strings.TrimSpace(addr))
				if email == "" || seen[email] {
					continue
				}
				seen[email] = true
				cert, err := s.lookupSMIMECert(tenantID, email)
				if err != nil {
					return nil, err
				}
				opts.SMIMERecipients = append(opts.SMIMERecipients, cert)
			}
		}
	case "pgp":
		if sign {
			ident, err := s.loadPGPIdentity(mailbox)
			if err != nil {
				return nil, err
			}
			opts.PGPSigner = ident
		}
		if encrypt {
			seen := map[string]bool{}
			recipients := append(append(append([]string{}, out.To...), out.Cc...), out.Bcc...)
			for _, addr := range recipients {
				email := strings.ToLower(strings.TrimSpace(addr))
				if email == "" || seen[email] {
					continue
				}
				seen[email] = true
				ent, err := s.lookupPGPEntity(tenantID, email)
				if err != nil {
					return nil, err
				}
				opts.PGPRecipients = append(opts.PGPRecipients, ent)
			}
		}
	}
	msg := mailcrypto.Message{
		From: mailbox, FromName: s.displayNameFor(mailbox), Sender: out.Sender, SharedActor: out.SharedActor,
		To: out.To, Cc: out.Cc, Subject: out.Subject, Text: out.Text,
		Date: time.Now(), MessageID: randomMessageID(mailbox),
	}
	for _, att := range out.Attachments {
		if strings.TrimSpace(att.BlobID) == "" {
			continue
		}
		data, err := s.readAttachmentForRaw(ctx, svc, att.BlobID, att.Name, att.Type)
		if err != nil {
			return nil, err
		}
		msg.Attachments = append(msg.Attachments, mailcrypto.Attachment{Name: att.Name, Type: att.Type, Data: data})
	}
	raw, err := mailcrypto.Compose(msg, opts)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

// handleMailDecrypt 解密并验签当前邮箱里的一封邮件。
func (s *Server) handleMailDecrypt(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "邮件标识缺失")
		return
	}
	snap, err := acc.svc.GetArchiveSnapshot(r.Context(), id)
	if err != nil {
		apiError(w, err)
		return
	}
	if strings.TrimSpace(snap.BlobID) == "" {
		writeErr(w, http.StatusBadRequest, "CRYPTO_FAILED", "该邮件没有可读取的原文")
		return
	}
	raw, err := acc.svc.FetchRawMessage(r.Context(), snap.BlobID, 64<<20)
	if err != nil {
		apiError(w, err)
		return
	}
	identityAddr := acc.mailbox
	smimeIdent, smimeErr := s.loadSMIMEIdentity(identityAddr)
	pgpIdent, pgpErr := s.loadPGPIdentity(identityAddr)
	if smimeErr != nil && pgpErr != nil && identityAddr != actor {
		if v, err := s.loadSMIMEIdentity(actor); err == nil {
			smimeIdent = v
		}
		if v, err := s.loadPGPIdentity(actor); err == nil {
			pgpIdent = v
		}
	}
	// 收集所有已登记公钥用于验证签名发送者。
	var others pgp.EntityList
	seen := map[string]bool{}
	addPub := func(armor string) {
		if strings.TrimSpace(armor) == "" {
			return
		}
		el, err := pgp.ReadArmoredKeyRing(strings.NewReader(armor + "\n"))
		if err == nil && len(el) > 0 {
			fp := fmt.Sprintf("%x", el[0].PrimaryKey.Fingerprint)
			if !seen[fp] {
				seen[fp] = true
				others = append(others, el[0])
			}
		}
	}
	for _, idt := range s.registry.ListCryptoIdentities("") {
		if idt.PGP != nil {
			addPub(idt.PGP.PublicArmor)
		}
	}
	for _, c := range s.registry.ListCryptoContacts(s.registry.TenantOfAddress(actor)) {
		if c.Protocol == "pgp" {
			addPub(c.Material)
		}
	}
	res, err := mailcrypto.DecryptAndVerify(raw, smimeIdent, pgpIdent, others)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "DECRYPT_FAILED", err.Error())
		return
	}
	s.registry.AppendAudit(store.Audit{
		Actor: actor, Action: "crypto.decrypt", Target: id, Result: "ok",
		Detail: fmt.Sprintf("协议=%s；加密=%v；签名=%v；状态=%s", res.Protocol, res.Encrypted, res.Signed, res.SignatureStatus),
	})
	writeJSON(w, http.StatusOK, res)
}
