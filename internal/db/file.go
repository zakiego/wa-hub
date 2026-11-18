package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite"
)

// fileDB is a local SQLite file. One connection, so a transaction and a
// statement can never interleave, and a busy timeout so the ingest and api
// processes can share the file in dev.
type fileDB struct {
	mu      sync.Mutex
	db      *sql.DB
	account string
	label   string
}

func openFile(ctx context.Context, cfg Config, account string) (*fileDB, error) {
	path, ok := strings.CutPrefix(cfg.URL, "file:")
	if !ok {
		return nil, fmt.Errorf("db: %q is not a file: URL", cfg.URL)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	sdb, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	sdb.SetMaxOpenConns(1)
	sdb.SetMaxIdleConns(1)
	sdb.SetConnMaxIdleTime(0)
	sdb.SetConnMaxLifetime(0)
	if err := connect(ctx, sdb); err != nil {
		sdb.Close()
		return nil, err
	}
	label := cfg.Label
	if label == "" {
		label = path
	}
	return &fileDB{db: sdb, account: account, label: label}, nil
}

// connect opens the one connection. Its first statements switch a new file
// to WAL, which needs an exclusive lock and doesn't wait on the busy timeout,
// so two processes opening a fresh file at once can get SQLITE_BUSY here.
// connect waits it out for as long as the busy timeout would have.
func connect(ctx context.Context, sdb *sql.DB) error {
	const tries = 50
	for i := 0; ; i++ {
		err := sdb.PingContext(ctx)
		var se *sqlite.Error
		if err == nil || i == tries-1 || !errors.As(err, &se) || se.Code()&0xff != 5 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (f *fileDB) Account() string { return f.account }
func (f *fileDB) Label() string   { return f.label }
func (f *fileDB) Remote() bool    { return false }
func (f *fileDB) Close() error    { return f.db.Close() }

func (f *fileDB) Get(ctx context.Context, q string, args ...any) (Row, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return sqlGet(ctx, f.db, q, args)
}

func (f *fileDB) All(ctx context.Context, q string, args ...any) ([]Row, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return sqlAll(ctx, f.db, q, args)
}

func (f *fileDB) Run(ctx context.Context, q string, args ...any) (Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return sqlRun(ctx, f.db, q, args)
}

// Tx takes the file's write lock at once (BEGIN IMMEDIATE) and holds the DB's
// mutex until commit or rollback.
func (f *fileDB) Tx(ctx context.Context, fn func(q Sql) error) (err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	conn, err := f.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			// A panic or an error in fn: undo everything it did. The rollback
			// runs on a fresh context so a cancelled ctx can't skip it.
			_, rbErr := conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
			if err != nil && rbErr != nil {
				err = errors.Join(err, fmt.Errorf("rollback: %w", rbErr))
			}
		}
	}()
	if err = fn(connSql{conn}); err != nil {
		return err
	}
	if _, err = conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	done = true
	return nil
}

// connSql runs statements on a transaction's connection, without the mutex
// its Tx already holds.
type connSql struct{ c *sql.Conn }

func (c connSql) Get(ctx context.Context, q string, args ...any) (Row, error) {
	return sqlGet(ctx, c.c, q, args)
}

func (c connSql) All(ctx context.Context, q string, args ...any) ([]Row, error) {
	return sqlAll(ctx, c.c, q, args)
}

func (c connSql) Run(ctx context.Context, q string, args ...any) (Result, error) {
	return sqlRun(ctx, c.c, q, args)
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func sqlGet(ctx context.Context, q querier, query string, args []any) (Row, error) {
	rows, err := sqlAll(ctx, q, query, args)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func sqlAll(ctx context.Context, q querier, query string, args []any) ([]Row, error) {
	rows, err := q.QueryContext(ctx, query, bindArgs(args)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []Row{}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		r := make(Row, len(cols))
		for i, c := range cols {
			r[c] = vals[i]
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func sqlRun(ctx context.Context, q querier, query string, args []any) (Result, error) {
	res, err := q.ExecContext(ctx, query, bindArgs(args)...)
	if err != nil {
		return Result{}, err
	}
	changes, _ := res.RowsAffected()
	last, _ := res.LastInsertId()
	return Result{Changes: changes, LastID: last}, nil
}
