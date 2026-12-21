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

func (r *Registry) loadDB() ([]byte, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var raw []byte
	err := r.db.QueryRowContext(ctx, `SELECT data FROM immutera_mail_registry WHERE id = 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return raw, true, nil
}

func (r *Registry) saveDB(raw []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_, err := r.db.ExecContext(ctx, `
INSERT INTO immutera_mail_registry (id, data, revision, updated_at)
VALUES (1, $1::jsonb, 1, now())
ON CONFLICT (id) DO UPDATE
SET data = EXCLUDED.data,
    revision = immutera_mail_registry.revision + 1,
    updated_at = now()`, string(raw))
	if err != nil {
		return fmt.Errorf("save snapshot: %w", err)
	}
	return nil
}
