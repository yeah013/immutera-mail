package archive

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// PG 是 PostgreSQL 归档仓储：元数据、全文索引与留存策略都在独立表中，
// 与网关登记簿的 JSONB 快照隔离，避免归档数据膨胀拖慢普通配置读写。
type PG struct{ db *sql.DB }

// NewPG 连接 PostgreSQL 并确保归档表、索引与设置表存在。
func NewPG(dbURL string) (*PG, error) {
	db, err := sql.Open("pgx", dbURL)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(6)
	db.SetMaxIdleConns(2)
	db.SetConnMaxLifetime(30 * time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS immutera_mail_archive (
  id BIGSERIAL PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  account TEXT NOT NULL,
  direction TEXT NOT NULL,
  mailbox_role TEXT NOT NULL DEFAULT '',
  mailbox_name TEXT NOT NULL DEFAULT '',
  engine_message_id TEXT NOT NULL,
  thread_id TEXT NOT NULL DEFAULT '',
  rfc_message_id TEXT NOT NULL DEFAULT '',
  subject TEXT NOT NULL DEFAULT '',
  from_addrs JSONB NOT NULL DEFAULT '[]',
  to_addrs JSONB NOT NULL DEFAULT '[]',
  cc_addrs JSONB NOT NULL DEFAULT '[]',
  labels JSONB NOT NULL DEFAULT '[]',
  attachments JSONB NOT NULL DEFAULT '[]',
  body_text TEXT NOT NULL DEFAULT '',
  search_text TEXT NOT NULL DEFAULT '',
  received_at TIMESTAMPTZ NOT NULL,
  archived_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  size_bytes BIGINT NOT NULL DEFAULT 0,
  raw_size BIGINT NOT NULL DEFAULT 0,
  has_attachment BOOLEAN NOT NULL DEFAULT false,
  raw_sha256 TEXT NOT NULL,
  raw_key TEXT NOT NULL,
  legal_hold BOOLEAN NOT NULL DEFAULT false,
  UNIQUE (account, engine_message_id)
)`,
		`CREATE INDEX IF NOT EXISTS immutera_mail_archive_tenant_time ON immutera_mail_archive (tenant_id, received_at DESC)`,
		`CREATE INDEX IF NOT EXISTS immutera_mail_archive_account ON immutera_mail_archive (account)`,
		`CREATE INDEX IF NOT EXISTS immutera_mail_archive_raw_key ON immutera_mail_archive (raw_key)`,
		`CREATE INDEX IF NOT EXISTS immutera_mail_archive_fts ON immutera_mail_archive USING GIN (to_tsvector('simple', search_text))`,
		`CREATE TABLE IF NOT EXISTS immutera_mail_archive_settings (
  tenant_id TEXT PRIMARY KEY,
  retention_years INT NOT NULL DEFAULT 5,
  legal_hold BOOLEAN NOT NULL DEFAULT false,
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
)`,
	}
	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("init archive schema: %w", err)
		}
	}
	// pg_trgm 让中文子串 ILIKE 也能走 GIN 索引；扩展不可用时退化为顺序扫描，不影响功能。
	if _, err := db.ExecContext(ctx, `CREATE EXTENSION IF NOT EXISTS pg_trgm`); err != nil {
		log.Printf("[archive] pg_trgm 扩展不可用，中文检索使用顺序扫描: %v", err)
	} else if _, err := db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS immutera_mail_archive_trgm ON immutera_mail_archive USING GIN (search_text gin_trgm_ops)`); err != nil {
		log.Printf("[archive] 创建 pg_trgm 索引失败: %v", err)
	}
	return &PG{db: db}, nil
}

func (p *PG) Backend() string { return "postgres" }

func (p *PG) Ingest(ctx context.Context, rec Record) (bool, error) {
	from, _ := json.Marshal(nonNil(rec.From))
	to, _ := json.Marshal(nonNil(rec.To))
	cc, _ := json.Marshal(nonNil(rec.Cc))
	labels, _ := json.Marshal(nonNil(rec.Labels))
	atts, _ := json.Marshal(nonNil(rec.Attachments))
	if rec.ArchivedAt.IsZero() {
		rec.ArchivedAt = time.Now().UTC()
	}
	var id int64
	err := p.db.QueryRowContext(ctx, `
INSERT INTO immutera_mail_archive
  (tenant_id, account, direction, mailbox_role, mailbox_name, engine_message_id, thread_id,
   rfc_message_id, subject, from_addrs, to_addrs, cc_addrs, labels, attachments, body_text,
   search_text, received_at, archived_at, size_bytes, raw_size, has_attachment,
   raw_sha256, raw_key, legal_hold)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10::jsonb,$11::jsonb,$12::jsonb,$13::jsonb,$14::jsonb,$15,
        $16,$17,$18,$19,$20,$21,$22,$23,$24)
ON CONFLICT (account, engine_message_id) DO NOTHING
RETURNING id`,
		rec.TenantID, strings.ToLower(rec.Account), rec.Direction, rec.MailboxRole, rec.MailboxName,
		rec.EngineMessageID, rec.ThreadID, rec.RFCMessageID, rec.Subject, string(from), string(to), string(cc),
		string(labels), string(atts), rec.BodyText, rec.SearchText, rec.ReceivedAt, rec.ArchivedAt,
		rec.Size, rec.RawSize, rec.HasAttachment, rec.RawSHA256, rec.RawKey, rec.LegalHold,
	).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (p *PG) Exists(ctx context.Context, account, engineMessageID string) (bool, error) {
	var one int
	err := p.db.QueryRowContext(ctx,
		`SELECT 1 FROM immutera_mail_archive WHERE account=$1 AND engine_message_id=$2 LIMIT 1`,
		strings.ToLower(account), engineMessageID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// buildFilter 构造检索条件；to 条件会同时匹配 to/cc 两个 JSONB 列。
func (p *PG) buildFilter(f Filter) (string, []any) {
	var conds []string
	var args []any
	add := func(expr string, vals ...any) {
		parts := make([]string, 0, len(vals))
		for _, v := range vals {
			args = append(args, v)
			parts = append(parts, fmt.Sprintf("$%d", len(args)))
		}
		conds = append(conds, fmt.Sprintf(expr, toAny(parts)...))
	}
	if f.TenantID != "" {
		add("tenant_id = %s", f.TenantID)
	}
	if f.Account != "" {
		add("account = %s", strings.ToLower(strings.TrimSpace(f.Account)))
	}
	if f.Direction != "" {
		add("direction = %s", f.Direction)
	}
	if f.LegalHold != nil {
		add("legal_hold = %s", *f.LegalHold)
	}
	if f.HasAttachment != nil {
		add("has_attachment = %s", *f.HasAttachment)
	}
	if f.Since != nil {
		add("received_at >= %s", *f.Since)
	}
	if f.Until != nil {
		add("received_at < %s", *f.Until)
	}
	// ILIKE 通配符转义：用户输入中的 %、_、\ 按字面匹配，避免检索条件被绕过或放大扫描。
	escapeLike := func(v string) string {
		return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(v)
	}
	if v := strings.TrimSpace(f.From); v != "" {
		add("from_addrs::text ILIKE '%%' || %s || '%%'", escapeLike(v))
	}
	if v := strings.TrimSpace(f.To); v != "" {
		add("(to_addrs::text ILIKE '%%' || %s || '%%' OR cc_addrs::text ILIKE '%%' || %s || '%%')", escapeLike(v), escapeLike(v))
	}
	for _, term := range strings.Fields(strings.ToLower(strings.TrimSpace(f.Query))) {
		add("search_text ILIKE '%%' || %s || '%%'", escapeLike(term))
	}
	if len(conds) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

func toAny(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

func (p *PG) Search(ctx context.Context, f Filter) (SearchResult, error) {
	where, args := p.buildFilter(f)
	var total int
	if err := p.db.QueryRowContext(ctx, `SELECT count(*) FROM immutera_mail_archive`+where, args...).Scan(&total); err != nil {
		return SearchResult{}, err
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 1000 {
		limit = 1000
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	argsPage := append(append([]any{}, args...), limit, offset)
	q := fmt.Sprintf(`SELECT id, tenant_id, account, direction, mailbox_role, mailbox_name, engine_message_id,
 thread_id, rfc_message_id, subject, from_addrs, to_addrs, cc_addrs, labels, attachments,
 ''::text, search_text, received_at, archived_at, size_bytes, raw_size, has_attachment,
 raw_sha256, raw_key, legal_hold
 FROM immutera_mail_archive%s ORDER BY received_at DESC, id DESC LIMIT $%d OFFSET $%d`,
		where, len(args)+1, len(args)+2)
	rows, err := p.db.QueryContext(ctx, q, argsPage...)
	if err != nil {
		return SearchResult{}, err
	}
	defer rows.Close()
	items := make([]Record, 0)
	for rows.Next() {
		rec, err := scanRecord(rows)
		if err != nil {
			return SearchResult{}, err
		}
		items = append(items, rec)
	}
	if err := rows.Err(); err != nil {
		return SearchResult{}, err
	}
	return SearchResult{Items: items, Total: total}, nil
}

type rowScanner interface{ Scan(dest ...any) error }

func scanRecord(sc rowScanner) (Record, error) {
	var rec Record
	var from, to, cc, labels, atts []byte
	var id int64
	err := sc.Scan(&id, &rec.TenantID, &rec.Account, &rec.Direction, &rec.MailboxRole, &rec.MailboxName,
		&rec.EngineMessageID, &rec.ThreadID, &rec.RFCMessageID, &rec.Subject, &from, &to, &cc, &labels, &atts,
		&rec.BodyText, &rec.SearchText, &rec.ReceivedAt, &rec.ArchivedAt, &rec.Size, &rec.RawSize,
		&rec.HasAttachment, &rec.RawSHA256, &rec.RawKey, &rec.LegalHold)
	if err != nil {
		return Record{}, err
	}
	rec.ID = strconv.FormatInt(id, 10)
	_ = json.Unmarshal(from, &rec.From)
	_ = json.Unmarshal(to, &rec.To)
	_ = json.Unmarshal(cc, &rec.Cc)
	_ = json.Unmarshal(labels, &rec.Labels)
	_ = json.Unmarshal(atts, &rec.Attachments)
	return rec, nil
}

func (p *PG) Get(ctx context.Context, id string) (Record, bool, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return Record{}, false, nil
	}
	row := p.db.QueryRowContext(ctx, `SELECT id, tenant_id, account, direction, mailbox_role, mailbox_name, engine_message_id,
 thread_id, rfc_message_id, subject, from_addrs, to_addrs, cc_addrs, labels, attachments,
 body_text, search_text, received_at, archived_at, size_bytes, raw_size, has_attachment,
 raw_sha256, raw_key, legal_hold
 FROM immutera_mail_archive WHERE id=$1`, n)
	rec, err := scanRecord(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, err
	}
	return rec, true, nil
}

func (p *PG) SetLegalHold(ctx context.Context, id string, hold bool) (Record, bool, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return Record{}, false, nil
	}
	res, err := p.db.ExecContext(ctx, `UPDATE immutera_mail_archive SET legal_hold=$2 WHERE id=$1`, n, hold)
	if err != nil {
		return Record{}, false, err
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return Record{}, false, nil
	}
	return p.Get(ctx, id)
}

func (p *PG) Stats(ctx context.Context, tenantID string) (Stats, error) {
	var st Stats
	var earliest, latest sql.NullTime
	err := p.db.QueryRowContext(ctx, `SELECT count(*), COALESCE(sum(raw_size),0), count(DISTINCT account),
 COALESCE(sum(CASE WHEN legal_hold THEN 1 ELSE 0 END),0), min(received_at), max(received_at)
 FROM immutera_mail_archive WHERE ($1 = '' OR tenant_id = $1)`, tenantID).
		Scan(&st.Messages, &st.RawBytes, &st.Accounts, &st.LegalHoldCount, &earliest, &latest)
	if err != nil {
		return Stats{}, err
	}
	if earliest.Valid {
		st.Earliest = earliest.Time
	}
	if latest.Valid {
		st.Latest = latest.Time
	}
	return st, nil
}

func (p *PG) GetSettings(ctx context.Context, tenantID string, defaultYears int) (Settings, error) {
	if defaultYears <= 0 {
		defaultYears = 5
	}
	st := Settings{TenantID: tenantID, RetentionYears: defaultYears}
	err := p.db.QueryRowContext(ctx, `SELECT retention_years, legal_hold, updated_at FROM immutera_mail_archive_settings WHERE tenant_id=$1`, tenantID).
		Scan(&st.RetentionYears, &st.LegalHold, &st.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return Settings{}, err
	}
	return st, nil
}

func (p *PG) SetSettings(ctx context.Context, st Settings) (Settings, error) {
	if st.RetentionYears <= 0 {
		st.RetentionYears = 5
	}
	err := p.db.QueryRowContext(ctx, `INSERT INTO immutera_mail_archive_settings (tenant_id, retention_years, legal_hold, updated_at)
 VALUES ($1,$2,$3,now()) ON CONFLICT (tenant_id) DO UPDATE
 SET retention_years=EXCLUDED.retention_years, legal_hold=EXCLUDED.legal_hold, updated_at=now()
 RETURNING updated_at`, st.TenantID, st.RetentionYears, st.LegalHold).Scan(&st.UpdatedAt)
	if err != nil {
		return Settings{}, err
	}
	return st, nil
}

func (p *PG) PurgeExpired(ctx context.Context, tenantID string, cutoff time.Time) (int, []string, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, `DELETE FROM immutera_mail_archive
 WHERE tenant_id=$1 AND legal_hold=false AND received_at < $2 RETURNING raw_key`, tenantID, cutoff)
	if err != nil {
		return 0, nil, err
	}
	keys := map[string]bool{}
	deleted := 0
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			rows.Close()
			return 0, nil, err
		}
		keys[key] = true
		deleted++
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, nil, err
	}
	rows.Close()
	var orphan []string
	for key := range keys {
		if key == "" {
			continue
		}
		var left int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM immutera_mail_archive WHERE raw_key=$1`, key).Scan(&left); err != nil {
			return 0, nil, err
		}
		if left == 0 {
			orphan = append(orphan, key)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, nil, err
	}
	return deleted, orphan, nil
}
