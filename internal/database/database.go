package database

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tnqbao/mediaswarm/migrations"
	_ "modernc.org/sqlite"
)

type DB struct {
	sql *sql.DB
}

func Open(dbPath string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o750); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}

	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)", dbPath)
	handle, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	handle.SetMaxOpenConns(1)

	if err := handle.Ping(); err != nil {
		_ = handle.Close()
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}

	return &DB{sql: handle}, nil
}

func (d *DB) Close() error {
	if d == nil || d.sql == nil {
		return nil
	}

	return d.sql.Close()
}

func (d *DB) SQL() *sql.DB {
	if d == nil {
		return nil
	}

	return d.sql
}

func (d *DB) Ping(ctx context.Context) error {
	if d == nil || d.sql == nil {
		return fmt.Errorf("database is not initialized")
	}

	return d.sql.PingContext(ctx)
}

func (d *DB) MigrateUp(ctx context.Context) (int, error) {
	if err := d.ensureMigrationsTable(ctx); err != nil {
		return 0, err
	}

	files, err := listUpMigrations()
	if err != nil {
		return 0, err
	}

	applied := 0
	for _, name := range files {
		done, err := d.isApplied(ctx, name)
		if err != nil {
			return applied, err
		}

		if done {
			continue
		}

		if err := d.applyMigration(ctx, name); err != nil {
			return applied, err
		}

		applied++
	}

	return applied, nil
}

func (d *DB) ensureMigrationsTable(ctx context.Context) error {
	const query = `CREATE TABLE IF NOT EXISTS schema_migrations (
		version TEXT PRIMARY KEY,
		applied_at TEXT NOT NULL
	);`

	_, err := d.sql.ExecContext(ctx, query)
	return err
}

func (d *DB) isApplied(ctx context.Context, version string) (bool, error) {
	var count int
	err := d.sql.QueryRowContext(ctx, `SELECT COUNT(1) FROM schema_migrations WHERE version = ?`, version).Scan(&count)
	if err != nil {
		return false, err
	}

	return count > 0, nil
}

func (d *DB) applyMigration(ctx context.Context, name string) error {
	raw, err := fs.ReadFile(migrations.FS, name)
	if err != nil {
		return fmt.Errorf("read migration %s: %w", name, err)
	}

	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, string(raw)); err != nil {
		return fmt.Errorf("exec migration %s: %w", name, err)
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`,
		name,
		time.Now().UTC().Format(time.RFC3339),
	)
	if err != nil {
		return err
	}

	return tx.Commit()
}

func listUpMigrations() ([]string, error) {
	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		return nil, err
	}

	var files []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".up.sql") {
			continue
		}

		files = append(files, entry.Name())
	}

	sort.Strings(files)
	return files, nil
}
