package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

//go:embed migrations/*.sql
var migrations embed.FS
var versions = []string{"001_core.sql", "002_controls.sql"}

type Store struct {
	db  *sql.DB
	now func() time.Time
}

func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000000000Z") }

func connect(ctx context.Context, path string, readonly bool) (*sql.DB, error) {
	if path == "" {
		return nil, errors.New("missing database path")
	}
	name, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	params := url.Values{"_foreign_keys": {"on"}, "_busy_timeout": {"5000"}}
	if readonly {
		params.Set("mode", "ro")
	} else {
		params.Set("_txlock", "immediate")
		dir := filepath.Dir(name)
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
		info, err := os.Stat(dir)
		if err != nil || info.Mode().Perm()&0077 != 0 {
			return nil, errors.New("database directory must be private")
		}
		f, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR|os.O_EXCL, 0600)
		if err == nil {
			if err = f.Close(); err != nil {
				return nil, err
			}
		} else if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		info, err = os.Lstat(name)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			return nil, errors.New("database must be a private regular file")
		}
	}
	dsn := url.URL{Scheme: "file", Path: name, RawQuery: params.Encode()}
	db, err := sql.Open("sqlite3", dsn.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err = db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func Open(ctx context.Context, path string) (*Store, error) {
	db, err := connect(ctx, path, false)
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, now: time.Now}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}
func (s *Store) Close() error                   { return s.db.Close() }
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

func (s *Store) migrate(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)"); err != nil {
		return err
	}
	for i, name := range versions {
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE version=?)", i+1).Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}
		body, err := migrations.ReadFile("migrations/" + name)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, string(body)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(version,applied_at) VALUES(?,?)", i+1, stamp(s.now())); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Plan inspects the schema without creating a database or applying migrations.
func Plan(ctx context.Context, path string) ([]int, error) {
	var pending []int
	for i := range versions {
		pending = append(pending, i+1)
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return pending, nil
	}
	db, err := connect(ctx, path, true)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var exists bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='schema_migrations' AND type='table')").Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return pending, nil
	}
	pending = nil
	for i := range versions {
		if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE version=?)", i+1).Scan(&exists); err != nil {
			return nil, err
		}
		if !exists {
			pending = append(pending, i+1)
		}
	}
	return pending, nil
}
