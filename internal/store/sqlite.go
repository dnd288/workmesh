package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"

	"workmesh/internal/domain"
)

type Store struct {
	db *sql.DB
}

func Open(dbPath string) (*Store, error) {
	if dbPath != ":memory:" && dbPath != "" {
		dir := filepath.Dir(dbPath)
		if dir != "." && dir != "" {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, fmt.Errorf("mkdir db dir: %w", err)
			}
		}
	}

	dsn := dbPath
	if dsn == "" {
		dsn = ":memory:"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", dsn, err)
	}
	// Single connection guarantees WAL safety without SQLITE_BUSY and keeps :memory: consistent across goroutines.
	db.SetMaxOpenConns(1)

	s := &Store{db: db}
	if err := s.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

func (s *Store) DB() *sql.DB {
	return s.db
}

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, schemaSQL); err != nil {
		return fmt.Errorf("apply sqlite schema: %w", err)
	}
	alterCols := []struct {
		table string
		col   string
		ddl   string
	}{
		{"stage_executions", "parent_stage_exec_id", "TEXT"},
		{"stage_executions", "task_summary", "TEXT"},
		{"room_messages", "parent_stage_exec_id", "TEXT"},
		{"room_messages", "message_kind", "TEXT NOT NULL DEFAULT ''"},
	}
	for _, c := range alterCols {
		if err := s.ensureColumn(ctx, c.table, c.col, c.ddl); err != nil {
			return fmt.Errorf("ensure column %s.%s: %w", c.table, c.col, err)
		}
	}
	for _, idxSQL := range []string{
		`CREATE INDEX IF NOT EXISTS idx_stage_exec_parent ON stage_executions(parent_stage_exec_id)`,
		`CREATE INDEX IF NOT EXISTS idx_messages_parent ON room_messages(parent_stage_exec_id)`,
	} {
		if _, err := s.db.ExecContext(ctx, idxSQL); err != nil {
			return fmt.Errorf("create index: %w", err)
		}
	}
	return s.seedBuiltinActors(ctx)
}

func (s *Store) ensureColumn(ctx context.Context, table, col, ddl string) error {
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == col {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, col, ddl))
	return err
}

func (s *Store) seedBuiltinActors(ctx context.Context) error {
	now := domain.NowRFC3339()
	builtins := []domain.Actor{
		{ID: "act_human_owner", Kind: domain.ActorHuman, Slug: "you", DisplayName: "Owner (@you)", CreatedAt: now},
		{ID: "act_sys_jev", Kind: domain.ActorSystem, Slug: "jev", DisplayName: "TypeSafe Jev (System 1)", CreatedAt: now},
		{ID: "act_sys_cmd", Kind: domain.ActorSystem, Slug: "cmd", DisplayName: "Command Gate (System 0)", CreatedAt: now},
		{ID: "act_sys_workmesh", Kind: domain.ActorSystem, Slug: "workmesh", DisplayName: "Workmesh Runtime", CreatedAt: now},
	}
	for _, a := range builtins {
		if err := s.UpsertActor(ctx, a); err != nil {
			return err
		}
	}
	return nil
}
