// 第 7 期：超大附件中转站（Cloud Attachment）。
// 大文件不进收件人邮箱：上传到私有云盘（本地或 S3/MinIO），生成带有效期与 6 位提取码的公开下载页链接。

package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/store"
)

func randomHex(nbytes int) string {
	b := make([]byte, nbytes)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand 失败极罕见；退回时间戳避免 panic
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b)
}

func randomDigits(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "000000"
	}
	out := make([]byte, n)
	for i := range out {
		out[i] = byte('0' + int(b[i])%10)
	}
	return string(out)
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	units := []string{"KB", "MB", "GB", "TB"}
	if exp >= len(units) {
		exp = len(units) - 1
	}
	return fmt.Sprintf("%.1f %s", float64(n)/float64(div), units[exp])
}

func validCloudID(id string) bool {
	if len(id) < 16 || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func (s *Server) cloudCodeHash(id, code string) string {
	h := hmac.New(sha256.New, s.secret)
	h.Write([]byte("immutera-cloud:" + id + ":" + code))
	return hex.EncodeToString(h.Sum(nil))
}

// publicBase 返回外部可访问的站点基地址：优先 IM_PUBLIC_URL，否则按请求头推断。
func (s *Server) publicBase(r *http.Request) string {
	if s.cfg.PublicURL != "" {
		return strings.TrimRight(s.cfg.PublicURL, "/")
	}
	proto := "http"
	if r.TLS != nil {
		proto = "https"
	}
	if xfp := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]); xfp != "" {
		proto = xfp
	}
	host := r.Host
	if xfh := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Host"), ",")[0]); xfh != "" {
		host = xfh
	}
	return proto + "://" + host
}

func (s *Server) cloudURL(r *http.Request, id string) string {
	return s.publicBase(r) + "/c/" + id
}

// pruneCloud 删除已过期的云附件元数据与对象；在列表/上传/访问时顺手清理。
func (s *Server) pruneCloud(ctx context.Context) {
	now := time.Now()
	for _, c := range s.registry.ListCloudAttachments() {
		if !c.ExpiresAt.IsZero() && c.ExpiresAt.Before(now) {
			if deleted, ok := s.registry.DeleteCloudAttachment(c.ID); ok {
				_ = s.cloud.Delete(ctx, deleted.Key)
			}
		}
	}
}

// handleCloudUpload 流式接收大文件，不把整个文件读入内存；限制见 s.cloudMax。
func (s *Server) handleCloudUpload(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	if !acc.requireCompose(w) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.cloudMax+(1<<20))
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "请使用表单上传超大附件")
		return
	}
	var (
		tmp      *os.File
		name     string
		ctype    string
		size     int64
		sum      = sha256.New()
		gotFile  bool
		tempPath string
	)
	defer func() {
		if tmp != nil {
			tmp.Close()
		}
		if tempPath != "" {
			_ = os.Remove(tempPath)
		}
	}()
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				writeErr(w, http.StatusRequestEntityTooLarge, "FILE_TOO_LARGE", "文件超过允许的最大值 "+humanSize(s.cloudMax))
				return
			}
			writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "上传表单解析失败")
			return
		}
		if part.FormName() != "file" || part.FileName() == "" {
			_, _ = io.Copy(io.Discard, io.LimitReader(part, 64<<10))
			part.Close()
			continue
		}
		if gotFile {
			part.Close()
			writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "一次只能上传一个超大附件")
			return
		}
		gotFile = true
		name = attachmentName(part.FileName())
		ctype = safeContentType(part.Header.Get("Content-Type"))
		if ctype == "" {
			ctype = "application/octet-stream"
		}
		tmp, err = os.CreateTemp("", "im-cloud-*")
		if err != nil {
			part.Close()
			writeErr(w, http.StatusInternalServerError, "STORAGE_ERROR", "无法创建临时文件")
			return
		}
		tempPath = tmp.Name()
		n, copyErr := io.Copy(io.MultiWriter(tmp, sum), io.LimitReader(part, s.cloudMax+1))
		part.Close()
		if copyErr != nil {
			writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "上传中断或读取失败")
			return
		}
		if n == 0 {
			writeErr(w, http.StatusBadRequest, "INVALID_FIELD", "文件内容为空")
			return
		}
		if n > s.cloudMax {
			writeErr(w, http.StatusRequestEntityTooLarge, "FILE_TOO_LARGE", "文件超过允许的最大值 "+humanSize(s.cloudMax))
			return
		}
		size = n
	}
	if !gotFile || tmp == nil {
		writeErr(w, http.StatusBadRequest, "MISSING_FIELD", "缺少文件内容（表单字段 file）")
		return
	}
	if err := tmp.Close(); err != nil {
		tmp = nil
		writeErr(w, http.StatusInternalServerError, "STORAGE_ERROR", "临时文件写入失败")
		return
	}
	tmp = nil
	s.pruneCloud(r.Context())
	id := randomHex(12)
	key := "objects/" + id[:2] + "/" + id
	if err := s.cloud.PutFile(r.Context(), key, tempPath, hex.EncodeToString(sum.Sum(nil)), ctype, size); err != nil {
		writeErr(w, http.StatusBadGateway, "STORAGE_ERROR", "对象存储写入失败，请稍后重试")
		return
	}
	// 由 defer 兜底清理：同文件系统时源路径已被移动，Remove 落空无害；跨文件系统时确保不残留。
	code := randomDigits(6)
	now := time.Now().UTC()
	att := store.CloudAttachment{
		ID: id, Name: name, Type: ctype, Size: size, Owner: actor, Key: key,
		CodeHash: s.cloudCodeHash(id, code), ExpiresAt: now.Add(s.cloudTTL), CreatedAt: now,
	}
	s.registry.PutCloudAttachment(att)
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok": true, "id": att.ID, "name": att.Name, "type": att.Type, "size": att.Size,
		"code": code, "url": s.cloudURL(r, att.ID), "backend": s.cloud.Backend(),
		"expires_at": att.ExpiresAt, "ttl_hours": int(s.cloudTTL.Hours()),
	})
}

func (s *Server) handleCloudList(w http.ResponseWriter, r *http.Request, actor string) {
	s.pruneCloud(r.Context())
	out := []map[string]any{}
	for _, c := range s.registry.ListCloudAttachments() {
		if c.Owner != actor {
			continue
		}
		out = append(out, map[string]any{
			"id": c.ID, "name": c.Name, "type": c.Type, "size": c.Size, "downloads": c.Downloads,
			"expires_at": c.ExpiresAt, "created_at": c.CreatedAt, "url": s.cloudURL(r, c.ID),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"attachments": out, "max_bytes": s.cloudMax, "backend": s.cloud.Backend()})
}

func (s *Server) handleCloudDelete(w http.ResponseWriter, r *http.Request, actor string) {
	id := strings.TrimSpace(r.PathValue("id"))
	c, ok := s.registry.GetCloudAttachment(id)
	if !ok || c.Owner != actor {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "云附件不存在")
		return
	}
	s.registry.DeleteCloudAttachment(id)
	_ = s.cloud.Delete(r.Context(), c.Key)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// mailCloudRef 是发信时引用的已上传云附件（提取码由浏览器持有后回传）。
type mailCloudRef struct {
	ID   string `json:"id"`
	Code string `json:"code"`
}

// appendCloudLinks 校验云附件归属/提取码/有效期，并生成正文里的下载链接块。
func (s *Server) appendCloudLinks(r *http.Request, actor, text string, refs []mailCloudRef) (string, error) {
	if len(refs) == 0 {
		return text, nil
	}
	if len(refs) > 20 {
		return text, errors.New("云附件最多 20 个")
	}
	var b strings.Builder
	for _, ref := range refs {
		id := strings.TrimSpace(ref.ID)
		code := strings.TrimSpace(ref.Code)
		if !validCloudID(id) || len(code) != 6 {
			return text, errors.New("云附件标识或提取码不合法")
		}
		c, ok := s.registry.GetCloudAttachment(id)
		if !ok || c.Owner != actor {
			return text, errors.New("云附件不存在或不属于当前账号，请重新上传")
		}
		if !c.ExpiresAt.IsZero() && time.Now().After(c.ExpiresAt) {
			return text, errors.New("云附件已过期，请重新上传")
		}
		want := s.cloudCodeHash(id, code)
		if subtle.ConstantTimeCompare([]byte(want), []byte(c.CodeHash)) != 1 {
			return text, errors.New("云附件提取码不正确，请重新上传")
		}
		link := s.cloudURL(r, c.ID)
		expires := c.ExpiresAt.Local().Format("2006-01-02 15:04")
		b.WriteString("\n\n【超大附件】" + c.Name + "（" + humanSize(c.Size) + "）\n")
		b.WriteString("下载链接：" + link + "\n")
		b.WriteString("提取码：" + code + "\n")
		b.WriteString("有效期至：" + expires + "（北京时间）")
	}
	return strings.TrimRight(text, "\n") + b.String(), nil
}

// ---------- 公开下载页 /c/{id} ----------

type cloudPageData struct {
	ID      string
	Name    string
	Size    string
	Expires string
	Error   string
	Brand   string
	Sent    bool
}

var cloudPageTmpl = template.Must(template.New("cloud").Parse(`<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Brand}} · 超大附件下载</title>
<style>
:root{--bg:#0f172a;--card:#ffffff;--ink:#0f172a;--muted:#64748b;--accent:#2563eb;--line:#e2e8f0}
*{box-sizing:border-box}body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;padding:24px;
background:radial-gradient(1200px 600px at 10% -10%,#1d4ed8 0,transparent 55%),radial-gradient(900px 500px at 110% 110%,#0ea5e9 0,transparent 50%),var(--bg);
font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif;color:var(--ink)}
.card{width:100%;max-width:480px;background:var(--card);border-radius:20px;padding:32px;box-shadow:0 30px 80px rgba(2,6,23,.45)}
.brand{font-size:13px;letter-spacing:.12em;text-transform:uppercase;color:var(--accent);font-weight:700;margin-bottom:14px}
h1{font-size:21px;margin:0 0 8px;word-break:break-all}.meta{color:var(--muted);font-size:13px;margin-bottom:22px}
.file{display:flex;gap:12px;align-items:center;background:#f8fafc;border:1px solid var(--line);border-radius:12px;padding:14px;margin-bottom:20px}
.icon{width:42px;height:42px;border-radius:10px;background:linear-gradient(135deg,#2563eb,#0ea5e9);color:#fff;display:flex;align-items:center;justify-content:center;font-weight:800;font-size:18px;flex:none}
.fname{font-weight:600;word-break:break-all;font-size:14px}.fsize{color:var(--muted);font-size:12px;margin-top:2px}
label{display:block;font-size:13px;font-weight:600;margin-bottom:8px}input[type=text]{width:100%;padding:12px 14px;border:1px solid var(--line);border-radius:10px;font-size:20px;letter-spacing:.35em;text-align:center;outline:none}
input[type=text]:focus{border-color:var(--accent);box-shadow:0 0 0 3px rgba(37,99,235,.15)}
button{width:100%;margin-top:14px;padding:12px;border:0;border-radius:10px;background:var(--accent);color:#fff;font-size:15px;font-weight:600;cursor:pointer}
button:hover{background:#1d4ed8}.err{margin:0 0 16px;padding:10px 12px;border-radius:10px;background:#fef2f2;color:#b91c1c;font-size:13px}
.foot{margin-top:18px;color:var(--muted);font-size:12px;text-align:center}
</style></head><body>
<div class="card">
  <div class="brand">{{.Brand}} · Cloud Attachment</div>
  <h1>超大附件下载</h1>
  <div class="meta">链接有效期至 {{.Expires}}（北京时间）</div>
  <div class="file"><div class="icon">&#8681;</div><div><div class="fname">{{.Name}}</div><div class="fsize">{{.Size}}</div></div></div>
  {{if .Error}}<p class="err">{{.Error}}</p>{{end}}
  <form method="post" action="/c/{{.ID}}">
    <label for="code">请输入 6 位提取码</label>
    <input id="code" name="code" type="text" inputmode="numeric" pattern="[0-9]{6}" maxlength="6" placeholder="••••••" autocomplete="one-time-code" autofocus required>
    <button type="submit">验证并下载</button>
  </form>
  <div class="foot">提取码请向发件人索取 · 链接过期后自动失效</div>
</div></body></html>`))

func (s *Server) renderCloudPage(w http.ResponseWriter, r *http.Request, code int, data cloudPageData) {
	if data.Brand == "" {
		data.Brand = "Immutera Mail"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(code)
	_ = cloudPageTmpl.Execute(w, data)
}

func cloudPageDataFor(c store.CloudAttachment, brand string) cloudPageData {
	return cloudPageData{
		ID: c.ID, Name: c.Name, Size: humanSize(c.Size),
		Expires: c.ExpiresAt.In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04"), Brand: brand,
	}
}

func (s *Server) handleCloudPage(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	c, ok := s.registry.GetCloudAttachment(id)
	if !ok || !validCloudID(id) || (!c.ExpiresAt.IsZero() && time.Now().After(c.ExpiresAt)) {
		if ok {
			s.registry.DeleteCloudAttachment(id)
			_ = s.cloud.Delete(r.Context(), c.Key)
		}
		s.renderCloudPage(w, r, http.StatusNotFound, cloudPageData{Name: "链接不存在或已过期", Size: "", Expires: "-", Error: "该下载链接无效，或已超过有效期。请联系发件人重新发送。"})
		return
	}
	s.renderCloudPage(w, r, http.StatusOK, cloudPageDataFor(c, "Immutera Mail"))
}

func (s *Server) handleCloudPageDownload(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	c, ok := s.registry.GetCloudAttachment(id)
	if !ok || (!c.ExpiresAt.IsZero() && time.Now().After(c.ExpiresAt)) {
		if ok {
			s.registry.DeleteCloudAttachment(id)
			_ = s.cloud.Delete(r.Context(), c.Key)
		}
		s.renderCloudPage(w, r, http.StatusNotFound, cloudPageData{Name: "链接不存在或已过期", Expires: "-", Error: "该下载链接无效，或已超过有效期。"})
		return
	}
	keys := []string{"cloud:" + id + ":" + clientIP(r)}
	if left, blocked := s.limiter.Blocked(keys...); blocked {
		w.Header().Set("Retry-After", strconv.Itoa(RetryAfterSeconds(left)))
		s.renderCloudPage(w, r, http.StatusTooManyRequests, cloudPageData{ID: c.ID, Name: c.Name, Size: humanSize(c.Size), Expires: cloudPageDataFor(c, "").Expires, Error: "提取码尝试过于频繁，请稍后再试。"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		s.renderCloudPage(w, r, http.StatusBadRequest, cloudPageData{ID: c.ID, Name: c.Name, Size: humanSize(c.Size), Expires: cloudPageDataFor(c, "").Expires, Error: "请求格式不正确。"})
		return
	}
	code := strings.TrimSpace(r.FormValue("code"))
	want := s.cloudCodeHash(id, code)
	if len(code) != 6 || subtle.ConstantTimeCompare([]byte(want), []byte(c.CodeHash)) != 1 {
		s.limiter.Fail(keys...)
		s.renderCloudPage(w, r, http.StatusUnauthorized, cloudPageData{ID: c.ID, Name: c.Name, Size: humanSize(c.Size), Expires: cloudPageDataFor(c, "").Expires, Error: "提取码不正确，请核对后重试。"})
		return
	}
	s.limiter.Reset(keys...)
	rc, err := s.cloud.Open(r.Context(), c.Key)
	if err != nil {
		s.renderCloudPage(w, r, http.StatusBadGateway, cloudPageData{ID: c.ID, Name: c.Name, Size: humanSize(c.Size), Expires: cloudPageDataFor(c, "").Expires, Error: "文件读取失败，请联系发件人重新发送。"})
		return
	}
	defer rc.Close()
	s.registry.BumpCloudDownload(id)
	if c.Type != "" && safeContentType(c.Type) != "" {
		w.Header().Set("Content-Type", c.Type)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	if c.Size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(c.Size, 10))
	}
	disp := mime.FormatMediaType("attachment", map[string]string{"filename": c.Name})
	if disp == "" {
		disp = `attachment; filename="download"`
	}
	w.Header().Set("Content-Disposition", disp)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.Copy(w, rc)
}
