// Package jmap 的用户侧封装：以登录用户自己的凭据调用引擎的邮件接口。
//
// 全部走标准 JMAP（RFC 8620 / RFC 8621）：会话发现、邮箱列表、邮件查询、
// 邮件读取、标记与移动、身份与投递。网关不碰引擎内部存储，只做协议转发
// 与裁剪，保证更换引擎实现时上层无需改动。
package jmap

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 用户侧语义错误：由接口层翻译为状态码。
var (
	ErrMailAuth   = errors.New("jmap: user credentials rejected")
	ErrNoIdentity = errors.New("jmap: no sending identity")
)

const (
	capCore       = "urn:ietf:params:jmap:core"
	capMail       = "urn:ietf:params:jmap:mail"
	capSubmission = "urn:ietf:params:jmap:submission"
)

// Address 是 JMAP 的信箱地址对象。
type Address struct {
	Name  string `json:"name,omitempty"`
	Email string `json:"email"`
}

// Mailbox 是邮箱文件夹。
type Mailbox struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Role     string `json:"role"`
	Total    int    `json:"total"`
	Unread   int    `json:"unread"`
	ParentID string `json:"parent_id,omitempty"`
}

// Attachment 是邮件附件的最小描述，正文内联不在此列。
type Attachment struct {
	BlobID string `json:"blob_id,omitempty"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	Size   int64  `json:"size"`
}

// MessageSummary 是邮件列表所需字段。
type MessageSummary struct {
	ID            string    `json:"id"`
	ThreadID      string    `json:"thread_id,omitempty"`
	ThreadCount   int       `json:"thread_count,omitempty"`
	Subject       string    `json:"subject"`
	From          []Address `json:"from"`
	Sender        []Address `json:"sender,omitempty"` // 共享邮箱代发时记录实际操作人
	To            []Address `json:"to"`
	ReceivedAt    string    `json:"received_at"`
	Preview       string    `json:"preview"`
	Unread        bool      `json:"unread"`
	Flagged       bool      `json:"flagged"`
	Size          int64     `json:"size"`
	HasAttachment bool      `json:"has_attachment"`
	Draft         bool      `json:"draft,omitempty"`
	Labels        []string  `json:"labels,omitempty"` // Sieve addflag "label-<hex>" 解出的自定义标签
}

// MessageDetail 在摘要之上带正文与附件清单。
type MessageDetail struct {
	MessageSummary
	Cc          []Address    `json:"cc,omitempty"`
	TextBody    string       `json:"text_body"`
	HTMLBody    string       `json:"html_body"`
	Attachments []Attachment `json:"attachments,omitempty"`
}

// UserSession 是会话题发现端点里用户侧需要的字段。
type UserSession struct {
	APIURL          string                     `json:"apiUrl"`
	DownloadURL     string                     `json:"downloadUrl"`
	UploadURL       string                     `json:"uploadUrl"`
	State           string                     `json:"state"`
	PrimaryAccounts map[string]string          `json:"primaryAccounts"`
	Accounts        map[string]json.RawMessage `json:"accounts"`
}

// User 持有某个登录用户的引擎地址与凭据。
type User struct {
	Base     string
	Address  string
	Password string
	HTTP     *http.Client
}

// NewUser 构造用户侧客户端。
func NewUser(base, address, password string) *User {
	return &User{
		Base:     strings.TrimRight(base, "/"),
		Address:  address,
		Password: password,
		HTTP:     newHTTPClient(12 * time.Second),
	}
}

// methodResp 是一次 JMAP 方法调用的响应。
type methodResp struct {
	Name   string
	Args   map[string]any
	CallID string
}

// Discover 读取会话发现端点，拿到 apiUrl 与 mail 能力的 accountId。
func (u *User) Discover(ctx context.Context) (*UserSession, error) {
	if u.Base == "" {
		return nil, fmt.Errorf("%w: engine url not configured", ErrUnreachable)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.Base+"/.well-known/jmap", nil)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(u.Address, u.Password)
	req.Header.Set("Accept", "application/json")

	resp, err := u.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	switch {
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden:
		return nil, ErrMailAuth
	case resp.StatusCode >= 500:
		return nil, fmt.Errorf("%w: engine returned %d", ErrUnreachable, resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("%w: session discovery returned %d", ErrRejected, resp.StatusCode)
	}
	var s UserSession
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadPayload, err)
	}
	if s.APIURL == "" {
		return nil, fmt.Errorf("%w: session has no apiUrl", ErrBadPayload)
	}
	return &s, nil
}

// do 发送一批 JMAP 方法调用并返回全部响应。
func (u *User) do(ctx context.Context, using []string, calls [][]any) ([]methodResp, error) {
	if u.Base == "" {
		return nil, fmt.Errorf("%w: engine url not configured", ErrUnreachable)
	}
	body := map[string]any{"using": using, "methodCalls": calls}
	buf, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.Base+"/jmap/", bytes.NewReader(buf))
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(u.Address, u.Password)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := u.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))

	switch {
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden:
		return nil, ErrMailAuth
	case resp.StatusCode >= 500:
		return nil, fmt.Errorf("%w: engine returned %d", ErrUnreachable, resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("%w: engine returned %d", ErrRejected, resp.StatusCode)
	}

	var out struct {
		MethodResponses []json.RawMessage `json:"methodResponses"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadPayload, err)
	}
	res := make([]methodResp, 0, len(out.MethodResponses))
	for _, mr := range out.MethodResponses {
		var tuple []json.RawMessage
		if err := json.Unmarshal(mr, &tuple); err != nil || len(tuple) < 2 {
			return nil, fmt.Errorf("%w: malformed response tuple", ErrBadPayload)
		}
		var name string
		var args map[string]any
		var callID string
		if err := json.Unmarshal(tuple[0], &name); err != nil {
			return nil, fmt.Errorf("%w: missing method name", ErrBadPayload)
		}
		if err := json.Unmarshal(tuple[1], &args); err != nil {
			return nil, fmt.Errorf("%w: missing method result", ErrBadPayload)
		}
		if len(tuple) >= 3 {
			_ = json.Unmarshal(tuple[2], &callID)
		}
		if name == "error" || strings.HasSuffix(name, "/error") {
			return nil, fmt.Errorf("%w: %s %v", ErrRejected, name, args["type"])
		}
		res = append(res, methodResp{Name: name, Args: args, CallID: callID})
	}
	return res, nil
}

// MailService 绑定一个已发现的用户会话，供本次请求的多个方法复用。
type MailService struct {
	User        *User
	APIURL      string
	DownloadURL string
	UploadURL   string
	AccountID   string
	Using       []string
}

// NewMailService 发现会话并确定邮件能力的 accountId。
func NewMailService(ctx context.Context, base, address, password string) (*MailService, error) {
	u := NewUser(base, address, password)
	sess, err := u.Discover(ctx)
	if err != nil {
		return nil, err
	}
	acct := sess.PrimaryAccounts[capMail]
	if acct == "" {
		acct = sess.PrimaryAccounts[capSubmission]
	}
	if acct == "" {
		// 回退：取 accounts 里唯一的键
		for id := range sess.Accounts {
			acct = id
			break
		}
	}
	if acct == "" {
		return nil, fmt.Errorf("%w: no mail account in session", ErrBadPayload)
	}
	dl := ""
	if sess.DownloadURL != "" {
		dl = resolveURL(u.Base, sess.DownloadURL)
	}
	ul := ""
	if sess.UploadURL != "" {
		ul = resolveURL(u.Base, sess.UploadURL)
	}
	return &MailService{
		User:        u,
		APIURL:      resolveURL(u.Base, sess.APIURL),
		DownloadURL: dl,
		UploadURL:   ul,
		AccountID:   acct,
		Using:       []string{capCore, capMail, capSubmission, capContacts, capCalendars},
	}, nil
}

// resolveURL 允许会话返回相对 apiUrl，按引擎根地址补全。
// 会话常以对外主机名（如 https://mail.ysdv.cn/jmap/）下发 apiUrl/uploadUrl/downloadUrl；
// 网关在服务器本机直连引擎，若主机名与引擎根地址不一致则改写为引擎地址，避免绕公网回环。
func resolveURL(base, api string) string {
	if strings.HasPrefix(api, "http://") || strings.HasPrefix(api, "https://") {
		b, err1 := url.Parse(base)
		u, err2 := url.Parse(api)
		if err1 == nil && err2 == nil && b.Scheme != "" && b.Host != "" && !strings.EqualFold(b.Host, u.Host) {
			u.Scheme = b.Scheme
			u.Host = b.Host
			return u.String()
		}
		return api
	}
	if strings.HasPrefix(api, "/") {
		return base + api
	}
	return base + "/" + api
}

// call 发送单个方法调用并返回其参数。
func (m *MailService) call(ctx context.Context, name string, args map[string]any) (map[string]any, error) {
	if m.AccountID != "" && args["accountId"] == nil {
		args["accountId"] = m.AccountID
	}
	res, err := m.User.do(ctx, m.Using, [][]any{{name, args, "c0"}})
	if err != nil {
		return nil, err
	}
	if len(res) == 0 {
		return nil, fmt.Errorf("%w: empty methodResponses", ErrBadPayload)
	}
	return res[0].Args, nil
}

// Mailboxes 列出全部邮箱文件夹。
func (m *MailService) Mailboxes(ctx context.Context) ([]Mailbox, error) {
	args, err := m.call(ctx, "Mailbox/get", map[string]any{
		"ids":        nil,
		"properties": []string{"id", "name", "role", "totalEmails", "unreadEmails", "parentId", "sortOrder"},
	})
	if err != nil {
		return nil, err
	}
	list, _ := args["list"].([]any)
	out := make([]Mailbox, 0, len(list))
	for _, item := range list {
		o, ok := item.(map[string]any)
		if !ok {
			continue
		}
		role, _ := o["role"].(string)
		out = append(out, Mailbox{
			ID:       str(o["id"]),
			Name:     str(o["name"]),
			Role:     role,
			Total:    num(o["totalEmails"]),
			Unread:   num(o["unreadEmails"]),
			ParentID: str(o["parentId"]),
		})
	}
	// 固定顺序：特殊文件夹在前，其余按名称
	rank := map[string]int{"inbox": 1, "drafts": 2, "sent": 3, "archive": 4, "junk": 5, "trash": 6}
	sortMailboxes(out, rank)
	return out, nil
}

func sortMailboxes(ms []Mailbox, rank map[string]int) {
	for i := 1; i < len(ms); i++ {
		for j := i; j > 0; j-- {
			a, b := ms[j-1], ms[j]
			ra, rb := 99, 99
			if r, ok := rank[a.Role]; ok {
				ra = r
			}
			if r, ok := rank[b.Role]; ok {
				rb = r
			}
			if ra > rb || (ra == rb && a.Name > b.Name) {
				ms[j-1], ms[j] = b, a
			} else {
				break
			}
		}
	}
}

// QueryEmails 在指定邮箱内按时间倒序查询，可带全文过滤词。
func (m *MailService) QueryEmails(ctx context.Context, mailboxID, query string, limit, position int, collapseThreads bool) ([]string, int, error) {
	filter := map[string]any{}
	if mailboxID != "" {
		filter["inMailbox"] = mailboxID
	}
	if q := strings.TrimSpace(query); q != "" {
		filter["text"] = q
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	qargs := map[string]any{
		"filter":         filter,
		"sort":           []any{map[string]any{"property": "receivedAt", "isAscending": false}},
		"limit":          limit,
		"position":       position,
		"calculateTotal": true,
	}
	if collapseThreads {
		qargs["collapseThreads"] = true
	}
	args, err := m.call(ctx, "Email/query", qargs)
	if err != nil {
		return nil, 0, err
	}
	raw, _ := args["ids"].([]any)
	ids := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok {
			ids = append(ids, s)
		}
	}
	return ids, num(args["total"]), nil
}

var summaryProps = []string{
	"id", "threadId", "subject", "from", "sender", "to", "receivedAt", "sentAt", "preview",
	"keywords", "mailboxIds", "size", "hasAttachment",
}

// GetSummaries 按 id 批量取摘要；不存在的 id 会被引擎忽略。
func (m *MailService) GetSummaries(ctx context.Context, ids []string) ([]MessageSummary, error) {
	if len(ids) == 0 {
		return []MessageSummary{}, nil
	}
	args, err := m.call(ctx, "Email/get", map[string]any{
		"ids":        ids,
		"properties": summaryProps,
	})
	if err != nil {
		return nil, err
	}
	list, _ := args["list"].([]any)
	out := make([]MessageSummary, 0, len(list))
	for _, item := range list {
		o, ok := item.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, toSummary(o))
	}
	return out, nil
}

// MailboxIDsOf 批量读取邮件所属邮箱 ID 集合，用于判断邮件是否已在回收站。
func (m *MailService) MailboxIDsOf(ctx context.Context, ids []string) (map[string]map[string]bool, error) {
	out := make(map[string]map[string]bool, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	args, err := m.call(ctx, "Email/get", map[string]any{
		"ids":        ids,
		"properties": []string{"mailboxIds"},
	})
	if err != nil {
		return nil, err
	}
	list, _ := args["list"].([]any)
	for _, item := range list {
		o, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id := str(o["id"])
		if id == "" {
			continue
		}
		boxes := map[string]bool{}
		if raw, ok := o["mailboxIds"].(map[string]any); ok {
			for boxID, v := range raw {
				if v == true {
					boxes[boxID] = true
				}
			}
		}
		out[id] = boxes
	}
	return out, nil
}

// GetDetail 取单封邮件正文与附件。
func (m *MailService) GetDetail(ctx context.Context, id string) (*MessageDetail, error) {
	args, err := m.call(ctx, "Email/get", map[string]any{
		"ids":                 []string{id},
		"properties":          append(append([]string{}, summaryProps...), "cc", "textBody", "htmlBody", "bodyValues", "attachments"),
		"fetchTextBodyValues": true,
		"fetchHTMLBodyValues": true,
		"maxBodyValueBytes":   262144,
	})
	if err != nil {
		return nil, err
	}
	list, _ := args["list"].([]any)
	if len(list) == 0 {
		return nil, ErrNotFoundOnEngine
	}
	o, ok := list[0].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: malformed email", ErrBadPayload)
	}
	d := &MessageDetail{MessageSummary: toSummary(o)}
	d.Cc = parseAddrs(o["cc"])
	d.TextBody = bodyText(o, "textBody")
	d.HTMLBody = bodyText(o, "htmlBody")
	if atts, ok := o["attachments"].([]any); ok {
		for _, a := range atts {
			am, ok := a.(map[string]any)
			if !ok {
				continue
			}
			d.Attachments = append(d.Attachments, Attachment{
				BlobID: str(am["blobId"]),
				Name:   str(am["name"]),
				Type:   str(am["type"]),
				Size:   int64(fnum(am["size"])),
			})
		}
	}
	return d, nil
}

// bodyText 把 textBody/htmlBody 中引用的 part 从 bodyValues 里拼出文本。
func bodyText(o map[string]any, key string) string {
	parts, _ := o[key].([]any)
	vals, _ := o["bodyValues"].(map[string]any)
	if len(parts) == 0 || len(vals) == 0 {
		return ""
	}
	var b strings.Builder
	for _, p := range parts {
		pm, ok := p.(map[string]any)
		if !ok {
			continue
		}
		pid := str(pm["partId"])
		if v, ok := vals[pid].(map[string]any); ok {
			b.WriteString(str(v["value"]))
			b.WriteString("\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// ThreadEmails 取同一会话线程下的全部邮件摘要，按接收时间升序排列。
func (m *MailService) ThreadEmails(ctx context.Context, threadID string) ([]MessageSummary, error) {
	args, err := m.call(ctx, "Thread/get", map[string]any{"ids": []string{threadID}})
	if err != nil {
		return nil, err
	}
	list, _ := args["list"].([]any)
	if len(list) == 0 {
		return nil, ErrNotFoundOnEngine
	}
	obj, ok := list[0].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: malformed thread", ErrBadPayload)
	}
	raw, _ := obj["emailIds"].([]any)
	ids := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok {
			ids = append(ids, s)
		}
	}
	items, err := m.GetSummaries(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i := range items {
		items[i].ThreadID = threadID
		items[i].ThreadCount = len(items)
	}
	sort.SliceStable(items, func(i, j int) bool {
		ti, oki := parseSortTimestamp(items[i].ReceivedAt)
		tj, okj := parseSortTimestamp(items[j].ReceivedAt)
		if oki && okj && !ti.Equal(tj) {
			return ti.Before(tj)
		}
		return items[i].ReceivedAt < items[j].ReceivedAt
	})
	return items, nil
}

// ThreadCounts 批量查询会话线程内的邮件数，供折叠视图显示会话角标。
func (m *MailService) ThreadCounts(ctx context.Context, threadIDs []string) (map[string]int, error) {
	out := map[string]int{}
	uniq := make([]string, 0, len(threadIDs))
	seen := map[string]bool{}
	for _, id := range threadIDs {
		if id != "" && !seen[id] {
			seen[id] = true
			uniq = append(uniq, id)
		}
	}
	if len(uniq) == 0 {
		return out, nil
	}
	args, err := m.call(ctx, "Thread/get", map[string]any{"ids": uniq})
	if err != nil {
		return nil, err
	}
	list, _ := args["list"].([]any)
	for _, item := range list {
		o, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if arr, ok := o["emailIds"].([]any); ok {
			out[str(o["id"])] = len(arr)
		}
	}
	return out, nil
}

func toSummary(o map[string]any) MessageSummary {
	kw, _ := o["keywords"].(map[string]any)
	unread := kw["$seen"] != true
	if _, hasSeen := kw["$seen"]; !hasSeen {
		unread = true
	}
	flagged := kw["$flagged"] == true
	at := str(o["receivedAt"])
	if at == "" {
		at = str(o["sentAt"])
	}
	return MessageSummary{
		ID:            str(o["id"]),
		ThreadID:      str(o["threadId"]),
		Subject:       str(o["subject"]),
		From:          parseAddrs(o["from"]),
		Sender:        parseAddrs(o["sender"]),
		To:            parseAddrs(o["to"]),
		ReceivedAt:    at,
		Preview:       str(o["preview"]),
		Unread:        unread,
		Flagged:       flagged,
		Size:          int64(fnum(o["size"])),
		HasAttachment: o["hasAttachment"] == true,
		Draft:         kw["$draft"] == true,
		Labels:        decodeLabels(kw),
	}
}

// decodeLabels 把 Sieve 规则写入的 label-<hex> 关键字还原成可读标签文本。
func decodeLabels(kw map[string]any) []string {
	if len(kw) == 0 {
		return nil
	}
	var out []string
	for k, v := range kw {
		if v != true || !strings.HasPrefix(k, "label-") {
			continue
		}
		if b, err := hex.DecodeString(strings.TrimPrefix(k, "label-")); err == nil && len(b) > 0 {
			out = append(out, string(b))
		}
	}
	sort.Strings(out)
	return out
}

func parseAddrs(v any) []Address {
	arr, _ := v.([]any)
	out := make([]Address, 0, len(arr))
	for _, a := range arr {
		if am, ok := a.(map[string]any); ok {
			out = append(out, Address{Name: str(am["name"]), Email: str(am["email"])})
		}
	}
	return out
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func fnum(v any) float64 {
	f, _ := v.(float64)
	return f
}

func num(v any) int {
	return int(fnum(v))
}

// UpdateEmail 修改邮件的 keywords 或 mailboxIds。
// patch 的键支持 JMAP 的 "keywords/$seen" 形式，值为 bool 或 null(删除)。
func (m *MailService) UpdateEmail(ctx context.Context, id string, patch map[string]any) error {
	args, err := m.call(ctx, "Email/set", map[string]any{
		"update": map[string]any{id: patch},
	})
	if err != nil {
		return err
	}
	if msg := setResult("Email/set", args); msg != "" {
		return fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	return nil
}

// BatchUpdate 用一次 Email/set 调用修改多封邮件，减少往返次数。
func (m *MailService) BatchUpdate(ctx context.Context, ids []string, patch map[string]any) error {
	update := make(map[string]any, len(ids))
	for _, id := range ids {
		update[id] = patch
	}
	args, err := m.call(ctx, "Email/set", map[string]any{"update": update})
	if err != nil {
		return err
	}
	if msg := setResult("Email/set", args); msg != "" {
		return fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	return nil
}

// DestroyEmails 在一次调用里彻底删除多封邮件。
func (m *MailService) DestroyEmails(ctx context.Context, ids []string) error {
	args, err := m.call(ctx, "Email/set", map[string]any{"destroy": ids})
	if err != nil {
		return err
	}
	if msg := setResult("Email/set", args); msg != "" {
		return fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	return nil
}

// DestroyEmail 彻底删除邮件（不进回收站）。
func (m *MailService) DestroyEmail(ctx context.Context, id string) error {
	args, err := m.call(ctx, "Email/set", map[string]any{
		"destroy": []string{id},
	})
	if err != nil {
		return err
	}
	if msg := setResult("Email/set", args); msg != "" {
		return fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	return nil
}

// Identity 是发件身份。
type Identity struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

// Identities 列出可用于发信的身份，优先返回与登录地址一致者。
func (m *MailService) Identities(ctx context.Context) ([]Identity, error) {
	args, err := m.call(ctx, "Identity/get", map[string]any{"ids": nil})
	if err != nil {
		return nil, err
	}
	list, _ := args["list"].([]any)
	out := make([]Identity, 0, len(list))
	for _, it := range list {
		o, ok := it.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, Identity{ID: str(o["id"]), Name: str(o["name"]), Email: str(o["email"])})
	}
	return out, nil
}

// Outgoing 是一封待发（或草稿）邮件的字段集合。
type Outgoing struct {
	To          []string     `json:"to"`
	Cc          []string     `json:"cc"`
	Bcc         []string     `json:"bcc"`
	Subject     string       `json:"subject"`
	Text        string       `json:"text"`
	DraftID     string       `json:"draft_id,omitempty"`
	Attachments []Attachment `json:"attachments,omitempty"`
	Sender      string       `json:"-"` // 共享邮箱代发时的实际操作人地址（写入 Sender 头）
	SharedActor string       `json:"-"` // 共享邮箱代发时写入自定义头，便于审计与客户端识别
}

// mailboxPair 返回草稿箱与已发送的邮箱标识。
func (m *MailService) mailboxPair(ctx context.Context) (draftsID, sentID string, err error) {
	boxes, err := m.Mailboxes(ctx)
	if err != nil {
		return "", "", err
	}
	for _, b := range boxes {
		if b.Role == "drafts" {
			draftsID = b.ID
		}
		if b.Role == "sent" {
			sentID = b.ID
		}
	}
	if draftsID == "" {
		return "", "", fmt.Errorf("%w: drafts mailbox not found", ErrRejected)
	}
	return draftsID, sentID, nil
}

// senderIdentity 取与登录地址一致的发件身份；没有一致项时退回第一个可用身份。
func (m *MailService) senderIdentity(ctx context.Context) (Identity, error) {
	ids, err := m.Identities(ctx)
	if err != nil {
		return Identity{}, err
	}
	for _, idn := range ids {
		if strings.EqualFold(idn.Email, m.User.Address) {
			return idn, nil
		}
	}
	if len(ids) > 0 {
		return ids[0], nil
	}
	return Identity{}, ErrNoIdentity
}

// bodyStructure 把正文与附件拼成 multipart/mixed：首个分片为 text/plain 正文，其余分片引用已上传的 blob。
func bodyStructure(attachments []Attachment) map[string]any {
	parts := []any{map[string]any{"partId": "body", "type": "text/plain"}}
	for _, a := range attachments {
		typ := a.Type
		if typ == "" {
			typ = "application/octet-stream"
		}
		parts = append(parts, map[string]any{
			"blobId": a.BlobID, "type": typ, "name": a.Name, "disposition": "attachment",
		})
	}
	return map[string]any{"type": "multipart/mixed", "subParts": parts}
}

// draftEmail 构造创建草稿时提交给 Email/set 的字段。
func (m *MailService) draftEmail(draftsID string, out Outgoing) map[string]any {
	email := map[string]any{
		"mailboxIds": map[string]any{draftsID: true},
		"keywords":   map[string]any{"$draft": true},
		"from":       []any{map[string]any{"email": m.User.Address}},
		"subject":    out.Subject,
		"textBody":   []any{map[string]any{"partId": "body", "type": "text/plain"}},
		"bodyValues": map[string]any{"body": map[string]any{"value": out.Text, "charset": "utf-8"}},
	}
	if len(out.To) > 0 {
		email["to"] = addrList(out.To)
	}
	if len(out.Cc) > 0 {
		email["cc"] = addrList(out.Cc)
	}
	if len(out.Bcc) > 0 {
		email["bcc"] = addrList(out.Bcc)
	}
	if strings.TrimSpace(out.Sender) != "" {
		email["sender"] = []any{map[string]any{"email": strings.TrimSpace(out.Sender)}}
	}
	if strings.TrimSpace(out.SharedActor) != "" {
		email["header:X-Immutera-Shared-Actor:asText"] = strings.TrimSpace(out.SharedActor)
	}
	if len(out.Attachments) > 0 {
		// 带附件时由 bodyStructure 描述整体 MIME 结构，正文分片与附件分片并列
		delete(email, "textBody")
		email["bodyStructure"] = bodyStructure(out.Attachments)
	}
	return email
}

// CreateDraft 在草稿箱新建一封草稿并返回其标识。
func (m *MailService) CreateDraft(ctx context.Context, out Outgoing) (string, error) {
	draftsID, _, err := m.mailboxPair(ctx)
	if err != nil {
		return "", err
	}
	args, err := m.call(ctx, "Email/set", map[string]any{
		"create": map[string]any{"draft": m.draftEmail(draftsID, out)},
	})
	if err != nil {
		return "", err
	}
	if msg := setResult("Email/set", args); msg != "" {
		return "", fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	created, _ := args["created"].(map[string]any)
	draft, _ := created["draft"].(map[string]any)
	id := str(draft["id"])
	if id == "" {
		return "", fmt.Errorf("%w: engine did not return draft id", ErrBadPayload)
	}
	return id, nil
}

// UpdateDraft 覆盖已有草稿内容。
// JMAP 规范中已创建的 Email 对象内容不可原地修改（只允许改 keywords/mailboxIds），
// 因此真实引擎上采用“新建草稿 + 删除旧草稿”，并返回新草稿标识供调用方接续使用。
func (m *MailService) UpdateDraft(ctx context.Context, id string, out Outgoing) (string, error) {
	draftsID, _, err := m.mailboxPair(ctx)
	if err != nil {
		return "", err
	}
	newID, err := m.createDraftIn(ctx, draftsID, out)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(id) != "" && id != newID {
		_ = m.DestroyEmail(ctx, id) // 旧草稿清理失败不影响新草稿已保存
	}
	return newID, nil
}

// createDraftIn 在指定草稿箱目录创建草稿并返回标识。
func (m *MailService) createDraftIn(ctx context.Context, draftsID string, out Outgoing) (string, error) {
	args, err := m.call(ctx, "Email/set", map[string]any{
		"create": map[string]any{"draft": m.draftEmail(draftsID, out)},
	})
	if err != nil {
		return "", err
	}
	if msg := setResult("Email/set", args); msg != "" {
		return "", fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	created, _ := args["created"].(map[string]any)
	draft, _ := created["draft"].(map[string]any)
	id := str(draft["id"])
	if id == "" {
		return "", fmt.Errorf("%w: engine did not return draft id", ErrBadPayload)
	}
	return id, nil
}

// UploadBlob 通过 JMAP 的 blob 上传端点（RFC 9404）把附件转存到引擎临时区，
// 返回可被草稿引用的 blob 描述。上传端点取自会话的 uploadUrl 模板。
func (m *MailService) UploadBlob(ctx context.Context, name, ctype string, data []byte) (*Attachment, error) {
	tmpl := m.UploadURL
	if tmpl == "" {
		tmpl = m.User.Base + "/jmap/upload/{accountId}/"
	}
	target, err := expandTemplate(tmpl, map[string]string{"accountId": m.AccountID})
	if err != nil {
		return nil, fmt.Errorf("%w: bad upload url template", ErrBadPayload)
	}
	// RFC 9404：上传请求体就是附件原始字节，Content-Type 即附件类型（非 multipart 包装）
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(m.User.Address, m.User.Password)
	req.Header.Set("Content-Type", ctype)
	req.Header.Set("Accept", "application/json")
	client := newHTTPClient(60 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, ErrMailAuth
	case resp.StatusCode >= 500:
		return nil, fmt.Errorf("%w: engine returned %d", ErrUnreachable, resp.StatusCode)
	case resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated:
		return nil, fmt.Errorf("%w: upload returned %d", ErrRejected, resp.StatusCode)
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	// 兼容两种上传响应：RFC 9404 直出 {blobId,type,size}（Stalwart 等真实引擎），
	// 以及旧占位格式 {created:{"1":{id,type,size}}}。
	var out struct {
		BlobID  string `json:"blobId"`
		Type    string `json:"type"`
		Size    int64  `json:"size"`
		Created map[string]struct {
			ID   string `json:"id"`
			Type string `json:"type"`
			Size int64  `json:"size"`
		} `json:"created"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadPayload, err)
	}
	blobID, rtype, rsize := out.BlobID, out.Type, out.Size
	if blobID == "" {
		got := out.Created["1"]
		blobID, rtype, rsize = got.ID, got.Type, got.Size
	}
	if blobID == "" {
		return nil, fmt.Errorf("%w: upload response missing blob id", ErrBadPayload)
	}
	// 部分引擎回传的是整个上传请求的 Content-Type，不能覆盖附件真实类型
	if rtype != "" && !strings.HasPrefix(rtype, "multipart/") {
		ctype = rtype
	}
	if rsize <= 0 {
		rsize = int64(len(data))
	}
	return &Attachment{BlobID: blobID, Name: name, Type: ctype, Size: rsize}, nil
}

// SendResult 是一次发信提交的结果：草稿 id、提交 id（可用于撤回/查询）与计划发出时间。
type SendResult struct {
	DraftID      string `json:"draft_id"`
	SubmissionID string `json:"submission_id,omitempty"`
	SendAt       string `json:"send_at,omitempty"`
	UndoStatus   string `json:"undo_status,omitempty"`
}

// Send 通过 JMAP 立即提交一封信，保持旧调用方的 (draftID, error) 签名。
func (m *MailService) Send(ctx context.Context, out Outgoing) (string, error) {
	r, err := m.SendWithHold(ctx, out, 0)
	return r.DraftID, err
}

// SendWithHold 通过 JMAP 提交一封信；hold>0 时使用 FUTURERELEASE 的 HOLDFOR 信封参数，
// 由引擎在 hold 时长后释放，期间可通过 CancelSubmission 以 undoStatus=canceled 撤回。
//  1. 若带了已有草稿标识则先覆盖其内容，否则在草稿箱新建邮件（$draft）；
//  2. EmailSubmission/set 以发件身份提交；
//  3. 成功后引擎按 onSuccessUpdateEmail 把它移入已发送并去掉草稿标记。
func (m *MailService) SendWithHold(ctx context.Context, out Outgoing, hold time.Duration) (SendResult, error) {
	if len(out.To)+len(out.Cc)+len(out.Bcc) == 0 {
		return SendResult{}, fmt.Errorf("%w: no recipients", ErrRejected)
	}
	draftsID, sentID, err := m.mailboxPair(ctx)
	if err != nil {
		return SendResult{}, err
	}
	identity, err := m.senderIdentity(ctx)
	if err != nil {
		return SendResult{}, err
	}

	draftID := strings.TrimSpace(out.DraftID)
	if draftID != "" {
		if newID, err := m.UpdateDraft(ctx, draftID, out); err == nil {
			draftID = newID
		} else {
			// 草稿可能已被清理：退回新建，避免发信失败
			draftID = ""
		}
	}
	if draftID == "" {
		args, err := m.call(ctx, "Email/set", map[string]any{
			"create": map[string]any{"draft": m.draftEmail(draftsID, out)},
		})
		if err != nil {
			return SendResult{}, err
		}
		if msg := setResult("Email/set", args); msg != "" {
			return SendResult{}, fmt.Errorf("%w: %s", ErrConflict, msg)
		}
		created, _ := args["created"].(map[string]any)
		draft, _ := created["draft"].(map[string]any)
		draftID = str(draft["id"])
		if draftID == "" {
			return SendResult{}, fmt.Errorf("%w: engine did not return draft id", ErrBadPayload)
		}
	}

	// 提交
	var rcpt []any
	for _, a := range append(append(append([]string{}, out.To...), out.Cc...), out.Bcc...) {
		rcpt = append(rcpt, map[string]any{"email": a})
	}
	mailFrom := map[string]any{"email": m.User.Address}
	if hold > 0 {
		// Stalwart 的 FUTURERELEASE 使用 envelope.mailFrom.parameters.HOLDFOR（秒，字符串）。
		mailFrom["parameters"] = map[string]any{"HOLDFOR": strconv.Itoa(int(hold.Seconds()))}
	}
	sub := map[string]any{
		"emailId":    draftID,
		"identityId": identity.ID,
		"envelope": map[string]any{
			"mailFrom": mailFrom,
			"rcptTo":   rcpt,
		},
	}
	subArgs := map[string]any{"create": map[string]any{"sub": sub}}
	if sentID != "" {
		subArgs["onSuccessUpdateEmail"] = map[string]any{
			"#sub": map[string]any{
				"keywords/$draft": nil,
				"keywords/$sent":  true,
				"mailboxIds":      map[string]any{sentID: true},
			},
		}
	}
	// EmailSubmission 属于 submission 能力，单独发一次，确保 using 完整
	using := []string{capCore, capMail, capSubmission}
	callArgs := map[string]any{"accountId": m.AccountID}
	for k, v := range subArgs {
		callArgs[k] = v
	}
	res, err := m.User.do(ctx, using, [][]any{{"EmailSubmission/set", callArgs, "s0"}})
	if err != nil {
		return SendResult{}, err
	}
	if len(res) == 0 {
		return SendResult{}, fmt.Errorf("%w: empty response", ErrBadPayload)
	}
	if msg := setResult("EmailSubmission/set", res[0].Args); msg != "" {
		return SendResult{}, fmt.Errorf("%w: %s", ErrConflict, msg)
	}
	created, _ := res[0].Args["created"].(map[string]any)
	subObj, _ := created["sub"].(map[string]any)
	return SendResult{
		DraftID:      draftID,
		SubmissionID: str(subObj["id"]),
		SendAt:       str(subObj["sendAt"]),
		UndoStatus:   str(subObj["undoStatus"]),
	}, nil
}

func addrList(list []string) []any {
	out := make([]any, 0, len(list))
	for _, a := range list {
		out = append(out, map[string]any{"email": strings.TrimSpace(a)})
	}
	return out
}

// DownloadBlob 以当前用户凭据从引擎的下载端点取回附件。
// 端点由会话的 downloadUrl 模板给出，模板变量按 RFC 8620 的约定展开；
// 返回的响应体由调用方关闭，调用方应自行重写响应头而不是原样透传。
func (m *MailService) DownloadBlob(ctx context.Context, blobID, name, typ string) (*http.Response, error) {
	tmpl := m.DownloadURL
	if tmpl == "" {
		tmpl = m.User.Base + "/jmap/download/{accountId}/{blobId}/{name}?type={type}"
	}
	vars := map[string]string{
		"accountId": m.AccountID,
		"blobId":    blobID,
		"name":      name,
		"type":      typ,
	}
	target, err := expandTemplate(tmpl, vars)
	if err != nil {
		return nil, fmt.Errorf("%w: bad download url template", ErrBadPayload)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(m.User.Address, m.User.Password)
	resp, err := m.User.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	if resp.StatusCode >= 500 {
		resp.Body.Close()
		return nil, fmt.Errorf("%w: engine returned %d", ErrUnreachable, resp.StatusCode)
	}
	return resp, nil
}

// expandTemplate 展开 URI 模板中的 {变量}：路径段按段转义，查询值按查询转义；
// 取值后仍残留花括号的参数整项丢弃，避免把半成品模板发给引擎。
func expandTemplate(tmpl string, vars map[string]string) (string, error) {
	u, err := url.Parse(tmpl)
	if err != nil {
		return "", err
	}
	rawPath := u.Path
	escPath := u.EscapedPath()
	for k, v := range vars {
		rawPath = strings.ReplaceAll(rawPath, "{"+k+"}", v)
		escPath = strings.ReplaceAll(escPath, "{"+k+"}", url.PathEscape(v))
	}
	u.Path = rawPath
	u.RawPath = escPath
	q := u.Query()
	out := url.Values{}
	for key, list := range q {
		for _, raw := range list {
			val := raw
			for k, v := range vars {
				val = strings.ReplaceAll(val, "{"+k+"}", v)
			}
			if !strings.ContainsAny(val, "{}") {
				out.Add(key, val)
			}
		}
	}
	u.RawQuery = out.Encode()
	if strings.ContainsAny(u.Path, "{}") {
		return "", ErrBadPayload
	}
	return u.String(), nil
}

// parseSortTimestamp 按真实时间解析 RFC3339 时间戳，避免不同时区偏移字符串按字典序误排。
func parseSortTimestamp(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}
