// Package archive 实现不可变邮件归档库与 eDiscovery 检索。
//
// 生产环境使用 PostgreSQL 独立表保存归档索引与法务保留状态；原始 RFC822
// 邮件由网关写入只追加的归档目录（按 SHA-256 内容寻址，文件名即摘要）。
// 普通账号没有任何删除或修改归档记录的接口，仅法务保留与到期清理可变更状态。
package archive

import (
	"context"
	"errors"
	"log"
	"time"
)

// Record 是一封已归档邮件的不可变元数据。原始邮件内容通过 RawKey 读取。
type Record struct {
	ID              string    `json:"id"`
	TenantID        string    `json:"tenant_id"`
	Account         string    `json:"account"`
	Direction       string    `json:"direction"` // inbound / outbound / internal
	MailboxRole     string    `json:"mailbox_role,omitempty"`
	MailboxName     string    `json:"mailbox_name,omitempty"`
	EngineMessageID string    `json:"engine_message_id"`
	ThreadID        string    `json:"thread_id,omitempty"`
	RFCMessageID    string    `json:"rfc_message_id,omitempty"`
	Subject         string    `json:"subject"`
	From            []string  `json:"from"`
	To              []string  `json:"to"`
	Cc              []string  `json:"cc,omitempty"`
	Labels          []string  `json:"labels,omitempty"`
	Attachments     []string  `json:"attachments,omitempty"`
	BodyText        string    `json:"body_text,omitempty"`
	SearchText      string    `json:"-"`
	ReceivedAt      time.Time `json:"received_at"`
	ArchivedAt      time.Time `json:"archived_at"`
	Size            int64     `json:"size_bytes"`
	RawSize         int64     `json:"raw_size"`
	RawSHA256       string    `json:"raw_sha256"`
	RawKey          string    `json:"raw_key"`
	HasAttachment   bool      `json:"has_attachment"`
	LegalHold       bool      `json:"legal_hold"`
}

// Filter 是 eDiscovery 跨邮箱检索条件。TenantID 为空时表示平台管理员检索全部租户。
type Filter struct {
	TenantID      string
	Account       string
	Direction     string
	Query         string
	From          string
	To            string
	Since         *time.Time
	Until         *time.Time
	HasAttachment *bool
	LegalHold     *bool
	Limit         int
	Offset        int
}

// SearchResult 是分页检索结果。
type SearchResult struct {
	Items []Record `json:"items"`
	Total int      `json:"total"`
}

// Settings 是某个租户的归档留存策略。
type Settings struct {
	TenantID       string    `json:"tenant_id"`
	RetentionYears int       `json:"retention_years"`
	LegalHold      bool      `json:"legal_hold"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// Stats 是归档概览统计。
type Stats struct {
	Messages       int       `json:"messages"`
	RawBytes       int64     `json:"raw_bytes"`
	Accounts       int       `json:"accounts"`
	LegalHoldCount int       `json:"legal_hold_count"`
	Earliest       time.Time `json:"earliest,omitempty"`
	Latest         time.Time `json:"latest,omitempty"`
}

// Repository 是归档索引存储接口；生产为 PostgreSQL，测试与无数据库开发模式使用内存实现。
type Repository interface {
	Backend() string
	Ingest(ctx context.Context, rec Record) (inserted bool, err error)
	Exists(ctx context.Context, account, engineMessageID string) (bool, error)
	Search(ctx context.Context, f Filter) (SearchResult, error)
	Get(ctx context.Context, id string) (Record, bool, error)
	SetLegalHold(ctx context.Context, id string, hold bool) (Record, bool, error)
	Stats(ctx context.Context, tenantID string) (Stats, error)
	GetSettings(ctx context.Context, tenantID string, defaultYears int) (Settings, error)
	SetSettings(ctx context.Context, st Settings) (Settings, error)
	// PurgeExpired 删除已超过留存期且未设置法务保留的记录，返回不再被任何记录引用的原始对象键。
	PurgeExpired(ctx context.Context, tenantID string, cutoff time.Time) (deleted int, orphanKeys []string, err error)
}

// Open 打开归档存储：配置了 PostgreSQL 但初始化失败时返回 fail-closed 实现，
// 让归档写入/检索显式失败，避免静默写入易失内存造成合规数据丢失。仅未配置数据库时使用内存实现。
func Open(dbURL string) Repository {
	if dbURL != "" {
		pg, err := NewPG(dbURL)
		if err == nil {
			return pg
		}
		log.Printf("[archive] PostgreSQL 初始化失败，归档功能进入 fail-closed 状态: %v", err)
		return failingRepository{err: err}
	}
	return NewMemory()
}

type failingRepository struct{ err error }

func (f failingRepository) Backend() string { return "unavailable" }
func (f failingRepository) fail() error {
	if f.err == nil {
		return errors.New("archive backend unavailable")
	}
	return f.err
}
func (f failingRepository) Ingest(context.Context, Record) (bool, error) {
	return false, f.fail()
}
func (f failingRepository) Exists(context.Context, string, string) (bool, error) {
	return false, f.fail()
}
func (f failingRepository) Search(context.Context, Filter) (SearchResult, error) {
	return SearchResult{}, f.fail()
}
func (f failingRepository) Get(context.Context, string) (Record, bool, error) {
	return Record{}, false, f.fail()
}
func (f failingRepository) SetLegalHold(context.Context, string, bool) (Record, bool, error) {
	return Record{}, false, f.fail()
}
func (f failingRepository) Stats(context.Context, string) (Stats, error) {
	return Stats{}, f.fail()
}
func (f failingRepository) GetSettings(context.Context, string, int) (Settings, error) {
	return Settings{}, f.fail()
}
func (f failingRepository) SetSettings(context.Context, Settings) (Settings, error) {
	return Settings{}, f.fail()
}
func (f failingRepository) PurgeExpired(context.Context, string, time.Time) (int, []string, error) {
	return 0, nil, f.fail()
}
