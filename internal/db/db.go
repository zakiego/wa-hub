// Package db opens one account's archive database: a local SQLite file in dev
// and tests, or the account's Lumbung database over libSQL's HTTP protocol.
// Ported from src/shared/db.ts.
//
// One mutex per DB. Everything this process does to the database queues on
// it: a transaction for its whole life, a single statement for its round
// trip. Go has no AsyncLocalStorage, so a statement issued inside a Tx
// callback can't find its way onto the transaction by itself. Code inside a
// Tx callback must use only the Sql it was given: calling the DB itself from
// there waits on the mutex the Tx holds and deadlocks.
package db

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"

	"github.com/zakiego/wa-hub/internal/schema"
)

// Row is one result row by column name. Values are nil, int64, float64,
// string or []byte.
type Row map[string]any

// Result is what a write statement did.
type Result struct{ Changes, LastID int64 }

// Sql is the statements every caller needs, the same on the DB and inside a
// transaction.
type Sql interface {
	// Get returns the first row, or a nil Row when there is none.
	Get(ctx context.Context, sql string, args ...any) (Row, error)
	All(ctx context.Context, sql string, args ...any) ([]Row, error)
	Run(ctx context.Context, sql string, args ...any) (Result, error)
}

// DB is one account's database.
type DB interface {
	Sql
	// Account is the one account this database holds (ADR 0002).
	Account() string
	// Label says where it points, for logs: the Lumbung database and branch,
	// or the file.
	Label() string
	Remote() bool
	// Tx runs fn in one write transaction. fn must use only q (see the
	// package comment). A transaction may run fn more than once when Lumbung
	// refuses it before anything was kept.
	Tx(ctx context.Context, fn func(q Sql) error) error
	Close() error
}

// Config says where a database lives.
type Config struct {
	URL       string
	AuthToken string
	Label     string
	Remote    bool
	// Requests a second this process may send to Lumbung.
	MaxRPS float64
	// HTTP is the client for Lumbung; nil means http.DefaultClient.
	HTTP *http.Client
	// Now is the clock in epoch ms, for the pace. Lumbung needs it.
	Now func() int64
	// Sleep waits ms milliseconds or until ctx ends; nil means a real timer.
	// Tests inject one so the pace and the retry backoff cost no time.
	Sleep func(ctx context.Context, ms int64) error
}

// FileConfig points at a local SQLite file.
func FileConfig(path string) Config {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = filepath.Clean(path)
	}
	return Config{URL: "file:" + abs, Label: abs}
}

// Open opens one account's database and brings its schema up to date.
func Open(ctx context.Context, cfg Config, id, label string) (DB, error) {
	var (
		d   DB
		err error
	)
	if cfg.Remote {
		d, err = openRemote(cfg, id)
	} else {
		d, err = openFile(ctx, cfg, id)
	}
	if err != nil {
		return nil, err
	}
	if err := Migrate(ctx, d, label); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

// Migrate brings the schema up to date. Both processes call it on start. The
// version is read inside the write transaction, so whichever starts second
// sees the first one's work and skips it. A database newer than this code
// refuses to open, so a rollback can't write into a schema it doesn't know.
func Migrate(ctx context.Context, d DB, label string) error {
	n := len(schema.Migrations)
	return d.Tx(ctx, func(q Sql) error {
		row, err := q.Get(ctx, "PRAGMA user_version")
		if err != nil {
			return err
		}
		v := Int(row, "user_version")
		if v > int64(n) {
			return fmt.Errorf("%s is at schema %d, this code knows %d. Deploy newer code.", d.Label(), v, n)
		}
		for i := int(v); i < n; i++ {
			for _, stmt := range schema.Migrations[i] {
				if _, err := q.Run(ctx, stmt); err != nil {
					return fmt.Errorf("migration %d: %w", i+1, err)
				}
			}
		}
		if v < int64(n) {
			if _, err := q.Run(ctx, fmt.Sprintf("PRAGMA user_version = %d", n)); err != nil {
				return err
			}
		}
		_, err = q.Run(ctx, "INSERT OR IGNORE INTO accounts (id, label) VALUES (?, ?)", d.Account(), label)
		return err
	})
}

// Int reads an integer column; nil or missing is 0. A float is truncated.
func Int(r Row, col string) int64 {
	if p := IntP(r, col); p != nil {
		return *p
	}
	return 0
}

// IntP reads a nullable integer column.
func IntP(r Row, col string) *int64 {
	switch v := r[col].(type) {
	case int64:
		return &v
	case float64:
		n := int64(v)
		return &n
	case bool:
		var n int64
		if v {
			n = 1
		}
		return &n
	}
	return nil
}

// Str reads a text column; nil or missing is "".
func Str(r Row, col string) string {
	if p := StrP(r, col); p != nil {
		return *p
	}
	return ""
}

// StrP reads a nullable text column. A blob reads as its bytes.
func StrP(r Row, col string) *string {
	switch v := r[col].(type) {
	case string:
		return &v
	case []byte:
		s := string(v)
		return &s
	}
	return nil
}

// bindArg turns a Go value into one SQLite takes the way Node bound it: a
// bool is 0 or 1, every integer type is int64, a nil pointer is NULL.
func bindArg(v any) any {
	switch x := v.(type) {
	case nil:
		return nil
	case bool:
		if x {
			return int64(1)
		}
		return int64(0)
	case int:
		return int64(x)
	case int8:
		return int64(x)
	case int16:
		return int64(x)
	case int32:
		return int64(x)
	case uint8:
		return int64(x)
	case uint16:
		return int64(x)
	case uint32:
		return int64(x)
	case uint:
		return int64(x)
	case uint64:
		return int64(x)
	case float32:
		return float64(x)
	case *string:
		if x == nil {
			return nil
		}
		return *x
	case *int64:
		if x == nil {
			return nil
		}
		return *x
	case *int:
		if x == nil {
			return nil
		}
		return int64(*x)
	case *float64:
		if x == nil {
			return nil
		}
		return *x
	case *bool:
		if x == nil {
			return nil
		}
		return bindArg(*x)
	}
	return v
}

func bindArgs(args []any) []any {
	out := make([]any, len(args))
	for i, a := range args {
		out[i] = bindArg(a)
	}
	return out
}
