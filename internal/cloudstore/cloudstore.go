// Package cloudstore 提供超大附件的私有文件存储：默认本地云盘，也可切换到 S3/MinIO。
package cloudstore

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Store 是私有文件存储的最小接口；对象键由网关生成，不含用户输入路径。
type Store interface {
	Backend() string
	PutFile(ctx context.Context, key, localPath, sha256Hex, ctype string, size int64) error
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
}

// Local 把文件保存在本机私有目录（默认 /var/lib/immutera-mail/cloud）。
type Local struct{ dir string }

func NewLocal(dir string) (*Local, error) {
	if strings.TrimSpace(dir) == "" {
		dir = "cloud-data"
	}
	return &Local{dir: dir}, nil
}

func (l *Local) Backend() string { return "local" }

func (l *Local) safePath(key string) (string, error) {
	clean := filepath.Clean(strings.TrimPrefix(key, "/"))
	if clean == "." || strings.HasPrefix(clean, "..") || strings.Contains(clean, string(os.PathSeparator)+"..") {
		return "", errors.New("invalid cloud object key")
	}
	return filepath.Join(l.dir, clean), nil
}

func (l *Local) PutFile(_ context.Context, key, localPath, _, _ string, _ int64) error {
	dst, err := l.safePath(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return err
	}
	if err := os.Rename(localPath, dst); err == nil {
		return os.Chmod(dst, 0o600)
	}
	// 跨文件系统时退回复制。
	src, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer src.Close()
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, src); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return err
	}
	// 跨文件系统时复制已完成，删除源临时文件，避免 /tmp 残留完整副本。
	if err := os.Remove(localPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (l *Local) Open(_ context.Context, key string) (io.ReadCloser, error) {
	p, err := l.safePath(key)
	if err != nil {
		return nil, err
	}
	return os.Open(p)
}

func (l *Local) Delete(_ context.Context, key string) error {
	p, err := l.safePath(key)
	if err != nil {
		return err
	}
	err = os.Remove(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// S3Options 是 S3/MinIO 兼容对象存储配置。
type S3Options struct {
	Endpoint  string
	Region    string
	Bucket    string
	AccessKey string
	SecretKey string
	PathStyle bool // MinIO 通常为 true（路径风格）
	// Timeout 控制单次对象请求；默认 30 分钟以适配大文件。
	Timeout time.Duration
}

// S3 实现 AWS Signature V4 的 PUT/GET/DELETE（不依赖第三方 SDK）。
type S3 struct {
	opt  S3Options
	base *url.URL
	http *http.Client
}

func NewS3(opt S3Options) (*S3, error) {
	if strings.TrimSpace(opt.Endpoint) == "" || opt.Bucket == "" || opt.AccessKey == "" || opt.SecretKey == "" {
		return nil, errors.New("s3 配置不完整：需要 endpoint/bucket/access_key/secret_key")
	}
	ep := opt.Endpoint
	if !strings.Contains(ep, "://") {
		ep = "https://" + ep
	}
	u, err := url.Parse(strings.TrimRight(ep, "/"))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid s3 endpoint: %q", opt.Endpoint)
	}
	if opt.Region == "" {
		opt.Region = "us-east-1"
	}
	if opt.Timeout <= 0 {
		opt.Timeout = 30 * time.Minute
	}
	return &S3{opt: opt, base: u, http: &http.Client{Timeout: opt.Timeout}}, nil
}

func (s *S3) Backend() string { return "s3" }

func (s *S3) objectURL(key string) (*url.URL, string) {
	u := *s.base
	key = strings.TrimLeft(key, "/")
	var canonicalPath string
	if s.opt.PathStyle {
		u.Path = strings.TrimRight(u.Path, "/") + "/" + s.opt.Bucket + "/" + key
		canonicalPath = awsEncode(strings.TrimRight(s.base.EscapedPath(), "/")+"/"+s.opt.Bucket+"/"+key, false)
	} else {
		u.Host = s.opt.Bucket + "." + u.Host
		u.Path = strings.TrimRight(u.Path, "/") + "/" + key
		canonicalPath = awsEncode(strings.TrimRight(s.base.EscapedPath(), "/")+"/"+key, false)
	}
	u.RawPath = canonicalPath
	return &u, canonicalPath
}

func (s *S3) sign(req *http.Request, canonicalPath, payloadHash string, now time.Time) {
	if payloadHash == "" {
		payloadHash = emptySHA256
	}
	amzDate := now.UTC().Format("20060102T150405Z")
	date := now.UTC().Format("20060102")
	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payloadHash)
	req.Header.Set("Host", req.URL.Host)

	headers := map[string]string{
		"host":                 req.URL.Host,
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	if ct := req.Header.Get("Content-Type"); ct != "" {
		headers["content-type"] = ct
	}
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var canonHeaders strings.Builder
	for _, k := range keys {
		canonHeaders.WriteString(k)
		canonHeaders.WriteByte(':')
		canonHeaders.WriteString(strings.Join(strings.Fields(headers[k]), " "))
		canonHeaders.WriteByte('\n')
	}
	signed := strings.Join(keys, ";")
	canonical := req.Method + "\n" + canonicalPath + "\n\n" + canonHeaders.String() + "\n" + signed + "\n" + payloadHash
	sum := sha256.Sum256([]byte(canonical))
	scope := date + "/" + s.opt.Region + "/s3/aws4_request"
	sts := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(sum[:])
	signingKey := hmacSHA256([]byte("AWS4"+s.opt.SecretKey), date)
	signingKey = hmacSHA256(signingKey, s.opt.Region)
	signingKey = hmacSHA256(signingKey, "s3")
	signingKey = hmacSHA256(signingKey, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(signingKey, sts))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+s.opt.AccessKey+"/"+scope+
		", SignedHeaders="+signed+", Signature="+sig)
}

func (s *S3) PutFile(ctx context.Context, key, localPath, sha256Hex, ctype string, size int64) error {
	if sha256Hex == "" {
		sha256Hex = emptySHA256
	}
	f, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer f.Close()
	if size <= 0 {
		if st, err := f.Stat(); err == nil && st.Size() > 0 {
			size = st.Size()
		}
	}
	if size <= 0 {
		return errors.New("s3 put: empty object or unknown size")
	}
	u, cp := s.objectURL(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.String(), f)
	if err != nil {
		return err
	}
	req.ContentLength = size
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	req.Header.Set("Content-Type", ctype)
	s.sign(req, cp, sha256Hex, time.Now())
	resp, err := s.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("s3 put %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func (s *S3) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	u, cp := s.objectURL(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	s.sign(req, cp, emptySHA256, time.Now())
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		return nil, fmt.Errorf("s3 get %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return resp.Body, nil
}

func (s *S3) Delete(ctx context.Context, key string) error {
	u, cp := s.objectURL(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, u.String(), nil)
	if err != nil {
		return err
	}
	s.sign(req, cp, emptySHA256, time.Now())
	resp, err := s.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || (resp.StatusCode >= 200 && resp.StatusCode < 300) {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return fmt.Errorf("s3 delete %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
}

const emptySHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func awsEncode(s string, encodeSlash bool) string {
	const hexDigits = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' || (!encodeSlash && c == '/') {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(hexDigits[c>>4])
			b.WriteByte(hexDigits[c&15])
		}
	}
	return b.String()
}
