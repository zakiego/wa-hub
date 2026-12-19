package hubdb

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/zakiego/wa-hub/internal/accounts"
)

// The account registry (ADR 0012). A removed account keeps its row with
// removed_at set, so adding the same id again brings back where its archive
// lives (Lumbung or local files) along with the archive itself.
const accountsSchema = `
CREATE TABLE IF NOT EXISTS accounts (
  id             TEXT PRIMARY KEY,
  label          TEXT NOT NULL,
  lumbung        INTEGER NOT NULL DEFAULT 0,
  lumbung_db     TEXT NOT NULL,
  lumbung_bucket TEXT NOT NULL,
  policy         TEXT NOT NULL,
  created_at     INTEGER NOT NULL,
  updated_at     INTEGER NOT NULL,
  removed_at     INTEGER
);
`

// ErrExists is an account id that is already in use.
var ErrExists = errors.New("account exists")

const accountCols = `id, label, lumbung, lumbung_db, lumbung_bucket, policy, removed_at`

func scanAccount(row interface{ Scan(...any) error }) (accounts.Account, bool, error) {
	var id, label, database, bucket, policy string
	var lumbung bool
	var removed sql.NullInt64
	if err := row.Scan(&id, &label, &lumbung, &database, &bucket, &policy, &removed); err != nil {
		return accounts.Account{}, false, err
	}
	raw, err := json.Marshal(map[string]any{
		"id": id, "label": label, "lumbung": lumbung, "database": database, "bucket": bucket,
		"policy": json.RawMessage(policy),
	})
	if err != nil {
		return accounts.Account{}, false, err
	}
	a, err := accounts.Parse(raw)
	if err != nil {
		return accounts.Account{}, false, fmt.Errorf("hubdb: %w", err)
	}
	return a, removed.Valid, nil
}

// Accounts is every account in force, oldest first.
func (s *Store) Accounts(ctx context.Context) ([]accounts.Account, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+accountCols+` FROM accounts WHERE removed_at IS NULL ORDER BY created_at, rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []accounts.Account{}
	for rows.Next() {
		a, _, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Registry is Accounts, checked for clashes.
func (s *Store) Registry(ctx context.Context) (*accounts.Registry, error) {
	list, err := s.Accounts(ctx)
	if err != nil {
		return nil, err
	}
	return accounts.NewRegistry(list)
}

// Account is the row for id, removed or not. ErrNotFound when there is none.
func (s *Store) Account(ctx context.Context, id string) (a accounts.Account, removed bool, err error) {
	a, removed, err = scanAccount(s.db.QueryRowContext(ctx, `SELECT `+accountCols+` FROM accounts WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return accounts.Account{}, false, ErrNotFound
	}
	return a, removed, err
}

// AddAccount writes a new account, or brings back a removed one with the same
// id: then its label and policy are a's, and where its archive lives stays
// what it was. ErrExists when the id is in force.
func (s *Store) AddAccount(ctx context.Context, a accounts.Account) error {
	policy, err := json.Marshal(a.Policy)
	if err != nil {
		return err
	}
	now := s.now()
	res, err := s.db.ExecContext(ctx, `
INSERT INTO accounts (id, label, lumbung, lumbung_db, lumbung_bucket, policy, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET label = excluded.label, policy = excluded.policy,
  updated_at = excluded.updated_at, removed_at = NULL
WHERE accounts.removed_at IS NOT NULL`,
		a.ID, a.Label, a.Lumbung, a.Database, a.Bucket, string(policy), now, now)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrExists
	}
	return nil
}

// ImportAccount writes a as it is, including where its archive lives. It
// reports false, and changes nothing, when the id has a row already, removed
// or not.
func (s *Store) ImportAccount(ctx context.Context, a accounts.Account) (bool, error) {
	policy, err := json.Marshal(a.Policy)
	if err != nil {
		return false, err
	}
	now := s.now()
	res, err := s.db.ExecContext(ctx, `
INSERT INTO accounts (id, label, lumbung, lumbung_db, lumbung_bucket, policy, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (id) DO NOTHING`,
		a.ID, a.Label, a.Lumbung, a.Database, a.Bucket, string(policy), now, now)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// UpdateAccount replaces the label and policy of an account in force. Where
// its archive lives never changes here. ErrNotFound when it isn't in force.
func (s *Store) UpdateAccount(ctx context.Context, a accounts.Account) error {
	policy, err := json.Marshal(a.Policy)
	if err != nil {
		return err
	}
	return changed(s.db.ExecContext(ctx,
		`UPDATE accounts SET label = ?, policy = ?, updated_at = ? WHERE id = ? AND removed_at IS NULL`,
		a.Label, string(policy), s.now(), a.ID))
}

// RemoveAccount takes an account out of force. Its row stays, and so does
// its data. ErrNotFound when it isn't in force.
func (s *Store) RemoveAccount(ctx context.Context, id string) error {
	now := s.now()
	return changed(s.db.ExecContext(ctx,
		`UPDATE accounts SET removed_at = ?, updated_at = ? WHERE id = ? AND removed_at IS NULL`, now, now, id))
}
