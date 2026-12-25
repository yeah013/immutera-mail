package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// openPG 连接 PostgreSQL 并确保快照表存在。表内只保存一份 JSONB 文档快照，
// 与原 registry.json 模型完全同构，便于平滑迁移与事务性落盘。
func openPG(dbURL string) (*sql.DB, error) {
	db, err := sql.Open("pgx", dbURL)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)
	db.SetConnMaxLifetime(30 * time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS immutera_mail_registry (
  id SMALLINT PRIMARY KEY DEFAULT 1,
  data JSONB NOT NULL,
  revision BIGINT NOT NULL DEFAULT 1,
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
)`); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

var errSnapshotConflict = errors.New("registry snapshot revision conflict")

func (r *Registry) loadDB() ([]byte, int64, time.Time, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var raw []byte
	var revision int64
	var updatedAt time.Time
	err := r.db.QueryRowContext(ctx, `SELECT data, revision, updated_at FROM immutera_mail_registry WHERE id = 1`).Scan(&raw, &revision, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, time.Time{}, false, nil
	}
	if err != nil {
		return nil, 0, time.Time{}, false, err
	}
	return raw, revision, updatedAt, true, nil
}

func (r *Registry) saveDB(raw []byte, expectedRevision int64) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if expectedRevision <= 0 {
		res, err := r.db.ExecContext(ctx, `
INSERT INTO immutera_mail_registry (id, data, revision, updated_at)
VALUES (1, $1::jsonb, 1, now())
ON CONFLICT (id) DO NOTHING`, string(raw))
		if err != nil {
			return fmt.Errorf("save snapshot: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: snapshot already created by another instance", errSnapshotConflict)
		}
		return nil
	}
	res, err := r.db.ExecContext(ctx, `
UPDATE immutera_mail_registry
SET data = $1::jsonb, revision = revision + 1, updated_at = now()
WHERE id = 1 AND revision = $2`, string(raw), expectedRevision)
	if err != nil {
		return fmt.Errorf("save snapshot: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: expected revision %d", errSnapshotConflict, expectedRevision)
	}
	return nil
}
