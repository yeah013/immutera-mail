// Package mailcrypto 实现 S/MIME 与 OpenPGP 邮件的密钥解析、生成、签名、加密、解密与验签。
// 它只处理 MIME 与密码学，不依赖网关登记簿或 JMAP 客户端。
package mailcrypto

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"mime"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"time"

	pgp "github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
	"github.com/smallstep/pkcs7"
)

func init() {
	// smallstep/pkcs7 v0.1.1 默认使用 DESCBC（56 位）；在进程启动时固定升级为 AES-256-CBC。
	pkcs7.ContentEncryptionAlgorithm = pkcs7.EncryptionAlgorithmAES256CBC
}

// SMIMEInfo 是证书可展示的元数据（不含私钥）。
type SMIMEInfo struct {
	Email          string    `json:"email"`
	CommonName     string    `json:"common_name"`
	Issuer         string    `json:"issuer"`
	Serial         string    `json:"serial"`
	NotBefore      time.Time `json:"not_before"`
	NotAfter       time.Time `json:"not_after"`
	Fingerprint    string    `json:"fingerprint"`
	DaysLeft       int       `json:"days_left"`
	Expired        bool      `json:"expired"`
	HasPrivateKey  bool      `json:"has_private_key"`
	KeyAlgorithm   string    `json:"key_algorithm"`
	SignatureAlgo  string    `json:"signature_algorithm"`
	EmailAddresses []string  `json:"email_addresses,omitempty"`
}

// PGPInfo 是 OpenPGP 密钥可展示的元数据。
type PGPInfo struct {
	Email         string    `json:"email"`
	Name          string    `json:"name"`
	KeyID         string    `json:"key_id"`
	Fingerprint   string    `json:"fingerprint"`
	Algorithm     string    `json:"algorithm"`
	CreatedAt     time.Time `json:"created_at"`
	Expired       bool      `json:"expired"`
	HasPrivateKey bool      `json:"has_private_key"`
	Identities    []string  `json:"identities,omitempty"`
}

// SMIMEIdentity 是加载私钥后的 S/MIME 身份。
type SMIMEIdentity struct {
	Cert    *x509.Certificate
	Key     crypto.PrivateKey
	CertPEM string
	Info    SMIMEInfo
}

// PGPIdentity 是加载私钥后的 OpenPGP 身份。
type PGPIdentity struct {
	Entity       *pgp.Entity
	PublicArmor  string
	PrivateArmor string
	Info         PGPInfo
}

// Attachment 是已读取到内存的附件内容。
type Attachment struct {
	Name string
	Type string
	Data []byte
}

// Message 是组装基础 MIME 所需的字段。
type Message struct {
	From        string
	FromName    string
	Sender      string
	SharedActor string
	To          []string
	Cc          []string
	Subject     string
	Text        string
	Date        time.Time
	MessageID   string
	Attachments []Attachment
}

// Options 控制签名与加密方式。
type Options struct {
	Protocol        string // smime | pgp
	Sign            bool
	Encrypt         bool
	SMIMESigner     *SMIMEIdentity
	SMIMERecipients []*x509.Certificate
	PGPSigner       *PGPIdentity
	PGPRecipients   []*pgp.Entity
}

// SMIMEParseResult 是上传材料解析结果。
type SMIMEParseResult struct {
	Cert       *x509.Certificate
	Key        crypto.PrivateKey
	CertPEM    string
	PrivatePEM string
	Info       SMIMEInfo
}

// ---------- S/MIME ----------

func smimeInfoFromCert(cert *x509.Certificate, hasPrivate bool) SMIMEInfo {
	certSum := sha256.Sum256(cert.Raw)
	info := SMIMEInfo{
		CommonName:     cert.Subject.CommonName,
		Issuer:         cert.Issuer.String(),
		Serial:         cert.SerialNumber.Text(16),
		NotBefore:      cert.NotBefore,
		NotAfter:       cert.NotAfter,
		Fingerprint:    hex.EncodeToString(certSum[:]),
		DaysLeft:       int(time.Until(cert.NotAfter).Hours() / 24),
		Expired:        time.Now().After(cert.NotAfter),
		HasPrivateKey:  hasPrivate,
		KeyAlgorithm:   cert.PublicKeyAlgorithm.String(),
		SignatureAlgo:  cert.SignatureAlgorithm.String(),
		EmailAddresses: append([]string(nil), cert.EmailAddresses...),
	}
	if len(info.EmailAddresses) > 0 {
		info.Email = strings.ToLower(info.EmailAddresses[0])
	}
	if cert.Subject.CommonName != "" && strings.Contains(cert.Subject.CommonName, "@") && info.Email == "" {
		info.Email = strings.ToLower(cert.Subject.CommonName)
	}
	return info
}

func parsePrivateKeyPEM(keyPEM, password string) (crypto.PrivateKey, string, error) {
	rest := []byte(strings.TrimSpace(keyPEM))
	for len(rest) > 0 {
		block, r := pem.Decode(rest)
		if block == nil {
			break
		}
		rest = r
		der := block.Bytes
		if strings.Contains(block.Type, "ENCRYPTED PRIVATE KEY") {
			return nil, "", errors.New("暂不支持带口令加密的 PKCS#8 私钥，请先解密或导出传统 PEM 私钥")
		}
		if x509.IsEncryptedPEMBlock(block) { //nolint:staticcheck // 兼容传统加密 PEM 私钥
			if password == "" {
				return nil, "", errors.New("私钥已加密，请填写私钥口令")
			}
			dec, err := x509.DecryptPEMBlock(block, []byte(password)) //nolint:staticcheck
			if err != nil {
				return nil, "", errors.New("私钥口令不正确")
			}
			der = dec
		}
		plainDER := string(pem.EncodeToMemory(&pem.Block{Type: block.Type, Bytes: der}))
		if k, err := x509.ParsePKCS8PrivateKey(der); err == nil {
			return k, plainDER, nil
		}
		if k, err := x509.ParsePKCS1PrivateKey(der); err == nil {
			return k, plainDER, nil
		}
		if k, err := x509.ParseECPrivateKey(der); err == nil {
			return k, plainDER, nil
		}
	}
	return nil, "", errors.New("未找到可用的 PEM 私钥")
}

// ParseSMIME 解析证书与私钥（PEM），验证两者公钥匹配。
func ParseSMIME(certPEM, keyPEM, password string) (*SMIMEParseResult, error) {
	rest := []byte(strings.TrimSpace(certPEM))
	var cert *x509.Certificate
	var certBlock *pem.Block
	for len(rest) > 0 {
		block, r := pem.Decode(rest)
		if block == nil {
			break
		}
		rest = r
		if block.Type == "CERTIFICATE" || block.Type == "X509 CERTIFICATE" {
			c, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				return nil, fmt.Errorf("证书解析失败：%v", err)
			}
			cert = c
			certBlock = block
			break
		}
	}
	if cert == nil {
		return nil, errors.New("未找到 PEM 证书（需要 BEGIN CERTIFICATE 块）")
	}
	key, privPEM, err := parsePrivateKeyPEM(keyPEM, password)
	if err != nil {
		return nil, err
	}
	if !publicKeysEqual(cert.PublicKey, key) {
		return nil, errors.New("证书与私钥不匹配")
	}
	return &SMIMEParseResult{
		Cert: cert, Key: key, CertPEM: string(pem.EncodeToMemory(certBlock)), PrivatePEM: privPEM,
		Info: smimeInfoFromCert(cert, true),
	}, nil
}

func publicKeysEqual(pub crypto.PublicKey, priv crypto.PrivateKey) bool {
	if signer, ok := priv.(crypto.Signer); ok {
		return publicKeyEqual(pub, signer.Public())
	}
	if dec, ok := priv.(crypto.Decrypter); ok {
		if signer, ok2 := dec.(crypto.Signer); ok2 {
			return publicKeyEqual(pub, signer.Public())
		}
	}
	return false
}

func publicKeyEqual(a, b crypto.PublicKey) bool {
	if e, ok := a.(equaler); ok {
		return e.Equal(b)
	}
	return fmt.Sprint(a) == fmt.Sprint(b)
}

type equaler interface{ Equal(crypto.PublicKey) bool }

// GenerateSMIME 生成自签名的 S/MIME 证书与 RSA 2048 私钥。
func GenerateSMIME(commonName, email string, validDays int) (*SMIMEParseResult, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return nil, errors.New("缺少邮箱地址")
	}
	if strings.TrimSpace(commonName) == "" {
		commonName = email
	}
	if validDays <= 0 || validDays > 3650 {
		validDays = 730
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: bigRandSerial(),
		Subject: pkix.Name{
			CommonName:         commonName,
			Organization:       []string{"Immutera Mail"},
			OrganizationalUnit: []string{"S/MIME"},
		},
		EmailAddresses:        []string{email},
		NotBefore:             time.Now().Add(-10 * time.Minute),
		NotAfter:              time.Now().Add(time.Duration(validDays) * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment | x509.KeyUsageKeyAgreement | x509.KeyUsageDataEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  false,
		SubjectKeyId:          randomBytes(20),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}))
	return ParseSMIME(certPEM, keyPEM, "")
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("mailcrypto: crypto/rand unavailable: " + err.Error())
	}
	return b
}

func bigRandSerial() *big.Int {
	b := randomBytes(16)
	b[0] &= 0x7f
	return new(big.Int).SetBytes(b)
}

// LoadSMIMEIdentity 从存储的证书与明文私钥 PEM 构造签名/解密身份。
func LoadSMIMEIdentity(certPEM, keyPEM string) (*SMIMEIdentity, error) {
	res, err := ParseSMIME(certPEM, keyPEM, "")
	if err != nil {
		return nil, err
	}
	return &SMIMEIdentity{Cert: res.Cert, Key: res.Key, CertPEM: res.CertPEM, Info: res.Info}, nil
}

// ParseSMIMECertificate 解析收件人证书（可包含多个证书，取第一个为叶证书）。
func ParseSMIMECertificate(certPEM string) (*x509.Certificate, SMIMEInfo, error) {
	rest := []byte(strings.TrimSpace(certPEM))
	for len(rest) > 0 {
		block, r := pem.Decode(rest)
		if block == nil {
			break
		}
		rest = r
		if block.Type == "CERTIFICATE" || block.Type == "X509 CERTIFICATE" {
			c, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				return nil, SMIMEInfo{}, fmt.Errorf("证书解析失败：%v", err)
			}
			return c, smimeInfoFromCert(c, false), nil
		}
	}
	return nil, SMIMEInfo{}, errors.New("未找到 PEM 证书")
}

// ---------- OpenPGP ----------

func pgpInfoFromEntity(e *pgp.Entity, hasPrivate bool) PGPInfo {
	info := PGPInfo{
		Fingerprint:   strings.ToUpper(hex.EncodeToString(e.PrimaryKey.Fingerprint)),
		KeyID:         fmt.Sprintf("%016X", e.PrimaryKey.KeyId),
		Algorithm:     pgpAlgoName(int(e.PrimaryKey.PubKeyAlgo)),
		CreatedAt:     e.PrimaryKey.CreationTime,
		HasPrivateKey: hasPrivate,
	}
	if e.PrivateKey != nil || hasPrivate {
		info.HasPrivateKey = true
	}
	for id := range e.Identities {
		info.Identities = append(info.Identities, id)
		if parsed, err := mail.ParseAddress(id); err == nil {
			if info.Name == "" {
				info.Name = parsed.Name
			}
			if info.Email == "" {
				info.Email = strings.ToLower(parsed.Address)
			}
		} else if strings.Contains(id, "<") && strings.Contains(id, ">") {
			start := strings.LastIndex(id, "<")
			end := strings.LastIndex(id, ">")
			if end > start+1 {
				info.Email = strings.ToLower(strings.TrimSpace(id[start+1 : end]))
			}
			info.Name = strings.TrimSpace(id[:start])
		}
	}
	if info.Email == "" {
		if prim := e.PrimaryIdentity(); prim != nil {
			if parsed, err := mail.ParseAddress(prim.Name); err == nil {
				info.Email = strings.ToLower(parsed.Address)
				if info.Name == "" {
					info.Name = parsed.Name
				}
			}

		}
	}
	return info
}

func pgpAlgoName(a int) string {
	switch a {
	case 1:
		return "RSA"
	case 17:
		return "DSA"
	case 18:
		return "ECDH"
	case 19:
		return "ECDSA"
	case 22:
		return "EdDSA"
	}
	return fmt.Sprintf("algorithm-%d", a)
}

// ParsePGPPublic 解析 ASCII armor 公钥。
func ParsePGPPublic(armorText string) (*pgp.Entity, PGPInfo, error) {
	el, err := pgp.ReadArmoredKeyRing(strings.NewReader(strings.TrimSpace(armorText) + "\n"))
	if err != nil || len(el) == 0 {
		if err == nil {
			err = errors.New("未找到公钥")
		}
		return nil, PGPInfo{}, fmt.Errorf("PGP 公钥解析失败：%v", err)
	}
	return el[0], pgpInfoFromEntity(el[0], el[0].PrivateKey != nil), nil
}

// ParsePGPPrivate 解析私钥（可选口令），解密后返回可使用实体与未加密的 armor 文本供网关加密托管。
func ParsePGPPrivate(privateArmor, publicArmor, passphrase string) (*PGPIdentity, error) {
	privText := strings.TrimSpace(privateArmor) + "\n"
	el, err := pgp.ReadArmoredKeyRing(strings.NewReader(privText))
	if err != nil || len(el) == 0 {
		if err == nil {
			err = errors.New("未找到私钥")
		}
		return nil, fmt.Errorf("PGP 私钥解析失败：%v", err)
	}
	e := el[0]
	if e.PrivateKey == nil {
		return nil, errors.New("上传内容不包含私钥")
	}
	if e.PrivateKey.Encrypted {
		if passphrase == "" {
			return nil, errors.New("PGP 私钥已加密，请填写私钥口令")
		}
		if err := e.DecryptPrivateKeys([]byte(passphrase)); err != nil {
			return nil, errors.New("PGP 私钥口令不正确")
		}
	}
	var pubBuf bytes.Buffer
	if err := e.Serialize(&pubBuf); err != nil {
		return nil, fmt.Errorf("导出公钥失败：%v", err)
	}
	var privBuf bytes.Buffer
	if err := e.SerializePrivateWithoutSigning(&privBuf, nil); err != nil {
		return nil, fmt.Errorf("导出私钥失败：%v", err)
	}
	pubArmor := armorArmor(pubBuf.Bytes(), "PGP PUBLIC KEY BLOCK")
	privArmor := armorArmor(privBuf.Bytes(), "PGP PRIVATE KEY BLOCK")
	if strings.TrimSpace(publicArmor) != "" {
		// 若同时提供公钥，校验与私钥同一把
		pubEl, err := pgp.ReadArmoredKeyRing(strings.NewReader(strings.TrimSpace(publicArmor) + "\n"))
		if err != nil || len(pubEl) == 0 || pubEl[0].PrimaryKey.KeyId != e.PrimaryKey.KeyId {
			return nil, errors.New("公钥与私钥不匹配")
		}
		pubArmor = strings.TrimSpace(publicArmor) + "\n"
	}
	return &PGPIdentity{Entity: e, PublicArmor: pubArmor, PrivateArmor: privArmor, Info: pgpInfoFromEntity(e, true)}, nil
}

func armorArmor(data []byte, blockType string) string {
	var buf bytes.Buffer
	w, err := armor.Encode(&buf, blockType, nil)
	if err != nil {
		return ""
	}
	_, _ = w.Write(data)
	_ = w.Close()
	return buf.String()
}

// GeneratePGP 生成新的 OpenPGP 密钥对（默认 RSA 2048，含加密子钥）。
func GeneratePGP(name, email string, validDays int) (*PGPIdentity, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return nil, errors.New("缺少邮箱地址")
	}
	if strings.TrimSpace(name) == "" {
		name = email
	}
	cfg := &packet.Config{RSABits: 2048, DefaultHash: crypto.SHA256}
	e, err := pgp.NewEntity(name, "Immutera Mail", email, cfg)
	if err != nil {
		return nil, err
	}
	// NewEntity 会创建签名主钥；若未生成加密子钥，则补齐一个。
	now := time.Now()
	if _, ok := e.EncryptionKey(now); !ok {
		if err := e.AddEncryptionSubkey(cfg); err != nil {
			return nil, err
		}
	}
	var pubBuf, privBuf bytes.Buffer
	if err := e.Serialize(&pubBuf); err != nil {
		return nil, err
	}
	if err := e.SerializePrivateWithoutSigning(&privBuf, nil); err != nil {
		return nil, err
	}
	return &PGPIdentity{
		Entity:       e,
		PublicArmor:  armorArmor(pubBuf.Bytes(), "PGP PUBLIC KEY BLOCK"),
		PrivateArmor: armorArmor(privBuf.Bytes(), "PGP PRIVATE KEY BLOCK"),
		Info:         pgpInfoFromEntity(e, true),
	}, nil
}

// ---------- MIME 组装 ----------

func randomBoundary(prefix string) string {
	b := randomBytes(12)
	return prefix + hex.EncodeToString(b)
}

func base64Lines(data []byte) string {
	s := base64.StdEncoding.EncodeToString(data)
	var out strings.Builder
	for len(s) > 76 {
		out.WriteString(s[:76])
		out.WriteString("\r\n")
		s = s[76:]
	}
	out.WriteString(s)
	return out.String()
}

func buildPlainEntity(m Message) ([]byte, error) {
	textPart := "Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n" + base64Lines([]byte(m.Text)) + "\r\n"
	if len(m.Attachments) == 0 {
		return []byte(textPart), nil
	}
	boundary := randomBoundary("=_im_mix_")
	var b bytes.Buffer
	b.WriteString("Content-Type: multipart/mixed; boundary=\"" + boundary + "\"\r\n\r\n")
	b.WriteString("--" + boundary + "\r\n")
	b.WriteString(textPart)
	for _, att := range m.Attachments {
		typ := strings.TrimSpace(att.Type)
		if typ == "" {
			typ = "application/octet-stream"
		}
		name := att.Name
		if name == "" {
			name = "attachment.bin"
		}
		b.WriteString("--" + boundary + "\r\n")
		b.WriteString("Content-Type: " + typ + "; name=\"" + escapeHeaderParam(name) + "\"\r\n")
		b.WriteString("Content-Disposition: attachment; filename=\"" + escapeHeaderParam(name) + "\"\r\n")
		b.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
		b.WriteString(base64Lines(att.Data))
		b.WriteString("\r\n")
	}
	b.WriteString("--" + boundary + "--\r\n")
	return b.Bytes(), nil
}

func escapeHeaderParam(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "\"", "\\\"")
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", "")
	return s
}

func buildOuterHeaders(m Message) []byte {
	var b bytes.Buffer
	from := mail.Address{Name: m.FromName, Address: m.From}
	b.WriteString("From: " + from.String() + "\r\n")
	if strings.TrimSpace(m.Sender) != "" {
		b.WriteString("Sender: " + strings.TrimSpace(m.Sender) + "\r\n")
	}
	if strings.TrimSpace(m.SharedActor) != "" {
		b.WriteString("X-Immutera-Shared-Actor: " + strings.TrimSpace(m.SharedActor) + "\r\n")
	}
	if len(m.To) > 0 {
		b.WriteString("To: " + strings.Join(m.To, ", ") + "\r\n")
	}
	if len(m.Cc) > 0 {
		b.WriteString("Cc: " + strings.Join(m.Cc, ", ") + "\r\n")
	}
	subj := m.Subject
	if subj != "" && !isASCII(subj) {
		subj = mime.QEncoding.Encode("utf-8", subj)
	}
	b.WriteString("Subject: " + subj + "\r\n")
	d := m.Date
	if d.IsZero() {
		d = time.Now()
	}
	b.WriteString("Date: " + d.Format(time.RFC1123Z) + "\r\n")
	if m.MessageID != "" {
		b.WriteString("Message-ID: " + m.MessageID + "\r\n")
	}
	b.WriteString("MIME-Version: 1.0\r\n")
	return b.Bytes()
}

func isASCII(s string) bool {
	for _, r := range s {
		if r > 127 || r == '\r' || r == '\n' {
			return false
		}
	}
	return true
}

func encodeWord(s string) string {
	if isASCII(s) {
		return s
	}
	return mime.QEncoding.Encode("utf-8", s)
}

func buildSignedSMIMEEntity(inner []byte, signer *SMIMEIdentity) ([]byte, error) {
	sd, err := pkcs7.NewSignedData(inner)
	if err != nil {
		return nil, fmt.Errorf("创建 S/MIME 签名失败：%v", err)
	}
	sd.SetDigestAlgorithm(asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 1})
	if err := sd.AddSigner(signer.Cert, signer.Key, pkcs7.SignerInfoConfig{}); err != nil {
		return nil, fmt.Errorf("添加 S/MIME 签名者失败：%v", err)
	}
	sd.Detach()
	sig, err := sd.Finish()
	if err != nil {
		return nil, fmt.Errorf("生成 S/MIME 签名失败：%v", err)
	}
	boundary := randomBoundary("=_im_smime_")
	var b bytes.Buffer
	b.WriteString("Content-Type: multipart/signed; protocol=\"application/pkcs7-signature\"; micalg=\"sha-256\"; boundary=\"" + boundary + "\"\r\n\r\n")
	b.WriteString("--" + boundary + "\r\n")
	b.Write(inner)
	if !bytes.HasSuffix(inner, []byte("\r\n")) {
		b.WriteString("\r\n")
	}
	b.WriteString("--" + boundary + "\r\n")
	b.WriteString("Content-Type: application/pkcs7-signature; name=\"smime.p7s\"\r\n")
	b.WriteString("Content-Disposition: attachment; filename=\"smime.p7s\"\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
	b.WriteString(base64Lines(sig))
	b.WriteString("\r\n--" + boundary + "--\r\n")
	return b.Bytes(), nil
}

func buildEncryptedSMIMEEntity(inner []byte, recipients []*x509.Certificate) ([]byte, error) {
	if len(recipients) == 0 {
		return nil, errors.New("缺少 S/MIME 收件人证书")
	}
	der, err := pkcs7.Encrypt(inner, recipients)
	if err != nil {
		return nil, fmt.Errorf("S/MIME 加密失败：%v", err)
	}
	var b bytes.Buffer
	b.WriteString("Content-Type: application/pkcs7-mime; smime-type=enveloped-data; name=\"smime.p7m\"\r\n")
	b.WriteString("Content-Disposition: attachment; filename=\"smime.p7m\"\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
	b.WriteString(base64Lines(der))
	b.WriteString("\r\n")
	return b.Bytes(), nil
}

func buildSignedPGPEntity(inner []byte, signer *PGPIdentity) ([]byte, error) {
	if signer == nil || signer.Entity == nil {
		return nil, errors.New("缺少 PGP 签名私钥")
	}
	var sig bytes.Buffer
	if err := pgp.ArmoredDetachSign(&sig, signer.Entity, bytes.NewReader(inner), &packet.Config{DefaultHash: crypto.SHA256}); err != nil {
		return nil, fmt.Errorf("PGP 签名失败：%v", err)
	}
	boundary := randomBoundary("=_im_pgp_")
	var b bytes.Buffer
	b.WriteString("Content-Type: multipart/signed; protocol=\"application/pgp-signature\"; micalg=\"pgp-sha256\"; boundary=\"" + boundary + "\"\r\n\r\n")
	b.WriteString("--" + boundary + "\r\n")
	b.Write(inner)
	if !bytes.HasSuffix(inner, []byte("\r\n")) {
		b.WriteString("\r\n")
	}
	b.WriteString("--" + boundary + "\r\n")
	b.WriteString("Content-Type: application/pgp-signature; name=\"signature.asc\"\r\n")
	b.WriteString("Content-Description: OpenPGP digital signature\r\n")
	b.WriteString("Content-Disposition: attachment; filename=\"signature.asc\"\r\n\r\n")
	b.Write(sig.Bytes())
	b.WriteString("\r\n--" + boundary + "--\r\n")
	return b.Bytes(), nil
}

func buildEncryptedPGPEntity(inner []byte, recipients []*pgp.Entity) ([]byte, error) {
	if len(recipients) == 0 {
		return nil, errors.New("缺少 PGP 收件人公钥")
	}
	var enc bytes.Buffer
	w, err := pgp.Encrypt(&enc, recipients, nil, nil, &packet.Config{DefaultHash: crypto.SHA256})
	if err != nil {
		return nil, fmt.Errorf("PGP 加密失败：%v", err)
	}
	if _, err := w.Write(inner); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	armored := armorArmor(enc.Bytes(), "PGP MESSAGE")
	boundary := randomBoundary("=_im_pgpe_")
	var b bytes.Buffer
	b.WriteString("Content-Type: multipart/encrypted; protocol=\"application/pgp-encrypted\"; boundary=\"" + boundary + "\"\r\n\r\n")
	b.WriteString("--" + boundary + "\r\n")
	b.WriteString("Content-Type: application/pgp-encrypted\r\n")
	b.WriteString("Content-Description: PGP/MIME version identification\r\n\r\n")
	b.WriteString("Version: 1\r\n\r\n")
	b.WriteString("--" + boundary + "\r\n")
	b.WriteString("Content-Type: application/octet-stream; name=\"encrypted.asc\"\r\n")
	b.WriteString("Content-Description: OpenPGP encrypted message\r\n")
	b.WriteString("Content-Disposition: inline; filename=\"encrypted.asc\"\r\n")
	b.WriteString("Content-Transfer-Encoding: 7bit\r\n\r\n")
	b.WriteString(armored)
	if !strings.HasSuffix(armored, "\n") {
		b.WriteString("\r\n")
	}
	b.WriteString("--" + boundary + "--\r\n")
	return b.Bytes(), nil
}

// Compose 生成最终 RFC822 原文，按需签名与加密。
func Compose(m Message, opts Options) ([]byte, error) {
	entity, err := buildPlainEntity(m)
	if err != nil {
		return nil, err
	}
	proto := strings.ToLower(strings.TrimSpace(opts.Protocol))
	alreadySigned := false
	switch proto {
	case "smime":
		if opts.Sign {
			if opts.SMIMESigner == nil {
				return nil, errors.New("缺少 S/MIME 签名证书与私钥")
			}
			entity, err = buildSignedSMIMEEntity(entity, opts.SMIMESigner)
			if err != nil {
				return nil, err
			}
			alreadySigned = true
		}
		if opts.Encrypt {
			entity, err = buildEncryptedSMIMEEntity(entity, opts.SMIMERecipients)
			if err != nil {
				return nil, err
			}
		}
	case "pgp":
		if opts.Sign {
			if opts.PGPSigner == nil || opts.PGPSigner.Entity == nil {
				return nil, errors.New("缺少 PGP 签名私钥")
			}
			entity, err = buildSignedPGPEntity(entity, opts.PGPSigner)
			if err != nil {
				return nil, err
			}
			alreadySigned = true
		}
		if opts.Encrypt {
			// 签名+加密时把已签名实体整体加密（sign-then-encrypt）
			if alreadySigned {
				entity, err = buildEncryptedPGPEntity(entity, opts.PGPRecipients)
			} else {
				entity, err = buildEncryptedPGPEntity(entity, opts.PGPRecipients)
			}
			if err != nil {
				return nil, err
			}
		}
	default:
		if opts.Sign || opts.Encrypt {
			return nil, errors.New("不支持的加密协议")
		}
	}
	headers := buildOuterHeaders(m)
	out := make([]byte, 0, len(headers)+2+len(entity))
	out = append(out, headers...)
	out = append(out, '\r', '\n')
	out = append(out, entity...)
	return out, nil
}

// ---------- 解析、解密与验签 ----------

// DecryptResult 是收信侧解密/验签结果。
type DecryptResult struct {
	Protocol        string   `json:"protocol"`
	Encrypted       bool     `json:"encrypted"`
	Signed          bool     `json:"signed"`
	SignatureStatus string   `json:"signature_status"` // valid | valid_untrusted | invalid | unknown_signer | unsigned
	Signer          string   `json:"signer,omitempty"`
	SignerEmail     string   `json:"signer_email,omitempty"`
	Text            string   `json:"text,omitempty"`
	HTML            string   `json:"html,omitempty"`
	InnerMIME       string   `json:"inner_mime,omitempty"`
	Warnings        []string `json:"warnings,omitempty"`
}

type entityParts struct {
	Header map[string]string
	Body   []byte
	Raw    []byte
}

func splitEntity(raw []byte) entityParts {
	var sep int
	var sepLen int
	if i := bytes.Index(raw, []byte("\r\n\r\n")); i >= 0 {
		sep, sepLen = i, 4
	} else if i := bytes.Index(raw, []byte("\n\n")); i >= 0 {
		sep, sepLen = i, 2
	} else {
		return entityParts{Header: map[string]string{}, Body: raw, Raw: raw}
	}
	hdrText := string(raw[:sep])
	body := raw[sep+sepLen:]
	h := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(hdrText, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			continue
		}
		if idx := strings.Index(line, ":"); idx > 0 {
			h[strings.ToLower(strings.TrimSpace(line[:idx]))] = strings.TrimSpace(line[idx+1:])
		}
	}
	return entityParts{Header: h, Body: body, Raw: raw}
}

func contentTypeOf(p entityParts) (string, map[string]string) {
	ct := p.Header["content-type"]
	if ct == "" {
		return "text/plain", map[string]string{"charset": "utf-8"}
	}
	mt, params, err := mime.ParseMediaType(ct)
	if err != nil {
		return "text/plain", map[string]string{}
	}
	return strings.ToLower(mt), params
}

func splitMultipartBody(body []byte, boundary string) [][]byte {
	marker := []byte("--" + boundary)
	var parts [][]byte
	var cur bytes.Buffer
	inPart := false
	start := 0
	for start <= len(body) {
		idx := bytes.Index(body[start:], marker)
		if idx < 0 {
			if inPart {
				cur.Write(body[start:])
			}
			break
		}
		pos := start + idx
		if pos != 0 && body[pos-1] != '\n' {
			cur.Write(body[start : pos+len(marker)])
			start = pos + len(marker)
			continue
		}
		if inPart {
			cur.Write(body[start:pos])
			parts = append(parts, append([]byte(nil), cur.Bytes()...))
			cur.Reset()
		}
		after := pos + len(marker)
		if after+1 < len(body) && body[after] == '-' && body[after+1] == '-' {
			break
		}
		nl := bytes.IndexByte(body[after:], '\n')
		if nl < 0 {
			break
		}
		start = after + nl + 1
		inPart = true
	}
	return parts
}

func decodeBodyPart(p entityParts) []byte {
	enc := strings.ToLower(strings.TrimSpace(p.Header["content-transfer-encoding"]))
	body := p.Body
	switch enc {
	case "base64":
		clean := strings.Map(func(r rune) rune {
			if r == '\r' || r == '\n' || r == ' ' || r == '\t' {
				return -1
			}
			return r
		}, string(body))
		if dec, err := base64.StdEncoding.DecodeString(clean); err == nil {
			return dec
		}
		if dec, err := base64.RawStdEncoding.DecodeString(clean); err == nil {
			return dec
		}
	case "quoted-printable":
		if dec, err := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(body))); err == nil {
			return dec
		}
	}
	return body
}

func extractText(raw []byte) (text, html string) {
	return extractTextDepth(raw, 0)
}

func extractTextDepth(raw []byte, depth int) (text, html string) {
	if depth > 8 || len(raw) > 8<<20 {
		return "", ""
	}
	p := splitEntity(raw)
	ct, params := contentTypeOf(p)
	if strings.HasPrefix(ct, "multipart/") {
		parts := splitMultipartBody(p.Body, params["boundary"])
		for i := 0; i < len(parts); i++ {
			t, h := extractTextDepth(parts[i], depth+1)
			if text == "" && t != "" {
				text = t
			}
			if html == "" && h != "" {
				html = h
			}
		}
		return text, html
	}
	decoded := string(decodeBodyPart(p))
	switch ct {
	case "text/plain":
		return decoded, ""
	case "text/html":
		return "", decoded
	}
	return "", ""
}

func stripHTML(html string) string {
	// 仅用于兜底展示，不试图做完整解析。
	var b strings.Builder
	inTag := false
	for _, r := range html {
		switch r {
		case '<':
			inTag = true
		case '>':
			inTag = false
		default:
			if !inTag {
				b.WriteRune(r)
			}
		}
	}
	return strings.TrimSpace(strings.Join(strings.Fields(b.String()), " "))
}

func splitRawMessage(raw []byte) (headers []byte, entity []byte) {
	if i := bytes.Index(raw, []byte("\r\n\r\n")); i >= 0 {
		return raw[:i], raw[i+4:]
	}
	if i := bytes.Index(raw, []byte("\n\n")); i >= 0 {
		return raw[:i], raw[i+2:]
	}
	return nil, raw
}

func buildPGPKeyring(priv *PGPIdentity, extra []*pgp.Entity) pgp.EntityList {
	var kr pgp.EntityList
	if priv != nil && priv.Entity != nil {
		kr = append(kr, priv.Entity)
	}
	kr = append(kr, extra...)
	return kr
}

// DecryptAndVerify 对 RFC822 原文做 S/MIME 或 OpenPGP 的递归解密与验签，并提取正文。
func DecryptAndVerify(raw []byte, smime *SMIMEIdentity, pgpPriv *PGPIdentity, pgpOthers []*pgp.Entity) (*DecryptResult, error) {
	_, entity := splitRawMessage(raw)
	res := &DecryptResult{SignatureStatus: "unsigned", InnerMIME: string(entity)}
	cur := entity
	result, err := decodeEntityLayer(cur, smime, pgpPriv, pgpOthers, res, 0)
	if err != nil {
		return res, err
	}
	res.InnerMIME = string(result)
	text, html := extractText(result)
	if text == "" && html != "" {
		text = stripHTML(html)
	}
	res.Text, res.HTML = text, html
	if res.Protocol == "" {
		// 没有加密/签名包装时也尝试作为普通 MIME 提取正文
		res.Text, res.HTML = extractText(entity)
		if res.Text == "" && res.HTML != "" {
			res.Text = stripHTML(res.HTML)
		}
	}
	return res, nil
}

func decodeEntityLayer(raw []byte, smime *SMIMEIdentity, pgpPriv *PGPIdentity, pgpOthers []*pgp.Entity, res *DecryptResult, depth int) ([]byte, error) {
	if depth > 4 {
		return nil, errors.New("MIME 嵌套层级过深")
	}
	p := splitEntity(raw)
	ct, params := contentTypeOf(p)
	switch ct {
	case "application/pkcs7-mime", "application/x-pkcs7-mime":
		res.Protocol = "smime"
		data := decodeBodyPart(p)
		if smime == nil || smime.Cert == nil || smime.Key == nil {
			return nil, errors.New("当前账号没有 S/MIME 私钥，无法解密")
		}
		p7, err := pkcs7.Parse(data)
		if err != nil {
			return nil, fmt.Errorf("S/MIME 密文解析失败：%v", err)
		}
		dec, err := p7.Decrypt(smime.Cert, smime.Key)
		if err != nil {
			return nil, fmt.Errorf("S/MIME 解密失败：%v", err)
		}
		res.Encrypted = true
		inner := dec
		// 解密后的内容可能是签名实体或普通 MIME 实体
		ip := splitEntity(inner)
		ict, _ := contentTypeOf(ip)
		if ict == "multipart/signed" {
			if err := verifySMIMESigned(inner, res); err != nil {
				res.Warnings = append(res.Warnings, err.Error())
			}
			return inner, nil
		}
		return inner, nil
	case "multipart/signed":
		proto := strings.ToLower(params["protocol"])
		if strings.Contains(proto, "pkcs7") || strings.Contains(proto, "x-pkcs7") {
			res.Protocol = "smime"
			if err := verifySMIMESigned(raw, res); err != nil {
				res.Warnings = append(res.Warnings, err.Error())
			}
			parts := splitMultipartBody(p.Body, params["boundary"])
			if len(parts) == 0 {
				return nil, errors.New("S/MIME 签名邮件缺少内容分片")
			}
			return parts[0], nil
		}
		if strings.Contains(proto, "pgp-signature") {
			res.Protocol = "pgp"
			parts := splitMultipartBody(p.Body, params["boundary"])
			if len(parts) < 2 {
				return nil, errors.New("PGP 签名邮件缺少签名分片")
			}
			kr := buildPGPKeyring(pgpPriv, pgpOthers)
			sigPart := splitEntity(parts[1])
			sigData := decodeBodyPart(sigPart)
			res.Signed = true
			var signer *pgp.Entity
			signedContent := parts[0]
			signer, err := pgp.CheckArmoredDetachedSignature(kr, bytes.NewReader(signedContent), bytes.NewReader(sigData), nil)
			if err != nil {
				alt := bytes.TrimSuffix(signedContent, []byte("\r\n"))
				if s2, e2 := pgp.CheckArmoredDetachedSignature(kr, bytes.NewReader(alt), bytes.NewReader(sigData), nil); e2 == nil {
					signer, err = s2, nil
				} else if s3, e3 := pgp.CheckArmoredDetachedSignature(kr, bytes.NewReader(append(append([]byte(nil), alt...), '\r', '\n')), bytes.NewReader(sigData), nil); e3 == nil {
					signer, err = s3, nil
				}
			}
			if err != nil {
				if strings.Contains(strings.ToLower(err.Error()), "unknown entity") || strings.Contains(strings.ToLower(err.Error()), "no public key") {
					res.SignatureStatus = "unknown_signer"
				} else if res.SignatureStatus != "invalid" {
					res.SignatureStatus = "invalid"
				}
				res.Warnings = append(res.Warnings, "PGP 验签未通过："+err.Error())
			} else {
				res.SignatureStatus = "valid"
				res.Signer, res.SignerEmail = signerNameEmail(signer)
			}
			return parts[0], nil
		}
		return nil, fmt.Errorf("不支持的 multipart/signed 协议：%s", proto)
	case "multipart/encrypted":
		proto := strings.ToLower(params["protocol"])
		if !strings.Contains(proto, "pgp-encrypted") {
			return nil, fmt.Errorf("不支持的 multipart/encrypted 协议：%s", proto)
		}
		res.Protocol = "pgp"
		parts := splitMultipartBody(p.Body, params["boundary"])
		if len(parts) < 2 {
			return nil, errors.New("PGP 加密邮件缺少密文分片")
		}
		dataPart := splitEntity(parts[1])
		payload := bytes.TrimSpace(decodeBodyPart(dataPart))
		if bytes.HasPrefix(payload, []byte("-----BEGIN PGP MESSAGE-----")) {
			if blk, derr := armor.Decode(bytes.NewReader(payload)); derr == nil && blk != nil {
				if raw, rerr := io.ReadAll(blk.Body); rerr == nil {
					payload = raw
				}
			}
		} else {
			if dec, err := base64.StdEncoding.DecodeString(strings.Map(func(r rune) rune {
				if r == '\r' || r == '\n' || r == ' ' || r == '\t' {
					return -1
				}
				return r
			}, string(payload))); err == nil {
				payload = dec
			}
		}
		kr := buildPGPKeyring(pgpPriv, pgpOthers)
		md, err := pgp.ReadMessage(bytes.NewReader(payload), kr, nil, nil)
		if err != nil {
			if pgpPriv == nil || pgpPriv.Entity == nil {
				return nil, errors.New("当前账号没有 PGP 私钥，无法解密")
			}
			return nil, fmt.Errorf("PGP 解密失败：%v", err)
		}
		plain, err := io.ReadAll(md.UnverifiedBody)
		if err != nil {
			return nil, fmt.Errorf("PGP 读取明文失败：%v", err)
		}
		// 仅公开密钥加密的消息 md.IsEncrypted 才为 true；纯签名消息不应误标为加密。
		res.Encrypted = md.IsEncrypted
		// openpgp.Encrypt 里若内联签名会有 SignedBy；我们采用 PGP/MIME 外层签名，内层可能是 multipart/signed
		if md.IsSigned {
			res.Signed = true
			if md.SignatureError != nil {
				res.SignatureStatus = "invalid"
				res.Warnings = append(res.Warnings, "PGP 内联验签未通过："+md.SignatureError.Error())
			} else {
				res.SignatureStatus = "valid"
				if md.SignedBy != nil {
					res.Signer, res.SignerEmail = signerNameEmail(md.SignedBy.Entity)
				}
			}
		}
		ip := splitEntity(plain)
		ict, _ := contentTypeOf(ip)
		if ict == "multipart/signed" {
			res.SignatureStatus = "unsigned"
			inner, err := decodeEntityLayer(plain, smime, pgpPriv, pgpOthers, res, depth+1)
			if err != nil {
				res.Warnings = append(res.Warnings, err.Error())
			}
			return inner, nil
		}
		return plain, nil
	default:
		// 顶层直接是 armored PGP 密文消息
		trim := bytes.TrimSpace(p.Body)
		if bytes.HasPrefix(trim, []byte("-----BEGIN PGP MESSAGE-----")) {
			res.Protocol = "pgp"
			payload := trim
			if blk, derr := armor.Decode(bytes.NewReader(payload)); derr == nil && blk != nil {
				if raw, rerr := io.ReadAll(blk.Body); rerr == nil {
					payload = raw
				}
			}
			kr := buildPGPKeyring(pgpPriv, pgpOthers)
			md, err := pgp.ReadMessage(bytes.NewReader(payload), kr, nil, nil)
			if err != nil {
				return nil, fmt.Errorf("PGP 解密失败：%v", err)
			}
			plain, err := io.ReadAll(md.UnverifiedBody)
			if err != nil {
				return nil, fmt.Errorf("PGP 读取明文失败：%v", err)
			}
			res.Encrypted = md.IsEncrypted
			if md.IsSigned {
				res.Signed = true
				if md.SignatureError != nil {
					res.SignatureStatus = "invalid"
				} else {
					res.SignatureStatus = "valid"
					if md.SignedBy != nil {
						res.Signer, res.SignerEmail = signerNameEmail(md.SignedBy.Entity)
					}
				}
			}
			return plain, nil
		}
		return raw, nil
	}
}

func verifySMIMESigned(raw []byte, res *DecryptResult) error {
	p := splitEntity(raw)
	ct, params := contentTypeOf(p)
	if ct != "multipart/signed" {
		return nil
	}
	parts := splitMultipartBody(p.Body, params["boundary"])
	if len(parts) < 2 {
		return errors.New("S/MIME 签名邮件缺少签名分片")
	}
	sigPart := splitEntity(parts[1])
	sigDER := decodeBodyPart(sigPart)
	p7, err := pkcs7.Parse(sigDER)
	if err != nil {
		res.Signed = true
		res.SignatureStatus = "invalid"
		return fmt.Errorf("S/MIME 签名解析失败：%v", err)
	}
	res.Signed = true
	content := parts[0]
	p7.Content = content
	err = p7.Verify()
	if err != nil {
		alt := bytes.TrimSuffix(content, []byte("\r\n"))
		p7.Content = alt
		if err2 := p7.Verify(); err2 == nil {
			err = nil
		} else {
			alt = append(append([]byte(nil), alt...), '\r', '\n')
			p7.Content = alt
			if err2 := p7.Verify(); err2 == nil {
				err = nil
			}
		}
	}
	if err != nil {
		res.SignatureStatus = "invalid"
		return fmt.Errorf("S/MIME 验签未通过：%v", err)
	}
	res.SignatureStatus = "valid_untrusted"
	if cert := p7.GetOnlySigner(); cert != nil {
		res.Signer = cert.Subject.String()
		if len(cert.EmailAddresses) > 0 {
			res.SignerEmail = strings.ToLower(cert.EmailAddresses[0])
		}
	}
	return nil
}

func signerNameEmail(e *pgp.Entity) (string, string) {
	if e == nil {
		return "", ""
	}
	id := e.PrimaryIdentity()
	if id != nil {
		if parsed, err := mail.ParseAddress(id.Name); err == nil {
			return parsed.Name, strings.ToLower(parsed.Address)
		}
		return id.Name, ""
	}
	return fmt.Sprintf("%016X", e.PrimaryKey.KeyId), ""
}
