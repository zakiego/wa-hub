package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sync"
	"testing"

	"github.com/zakiego/wa-hub/internal/schema"
)

func freshDB(t *testing.T) (DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "inbox.db")
	d, err := Open(t.Context(), FileConfig(path), "vorneo", "Vorneo")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d, path
}

func mGet(t *testing.T, q Sql, ctx context.Context, query string, args ...any) Row {
	t.Helper()
	r, err := q.Get(ctx, query, args...)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func mAll(t *testing.T, q Sql, ctx context.Context, query string, args ...any) []Row {
	t.Helper()
	r, err := q.All(ctx, query, args...)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func mRun(t *testing.T, q Sql, ctx context.Context, query string, args ...any) Result {
	t.Helper()
	r, err := q.Run(ctx, query, args...)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestFreshDatabaseLandsOnTheLatestVersion(t *testing.T) {
	d, _ := freshDB(t)
	ctx := t.Context()
	row := mGet(t, d, ctx, "PRAGMA user_version")
	if got := Int(row, "user_version"); got != int64(len(schema.Migrations)) || got != 7 {
		t.Errorf("user_version = %d, want 7", got)
	}
	acc := mAll(t, d, ctx, "SELECT id, label, status FROM accounts")
	if len(acc) != 1 || Str(acc[0], "id") != "vorneo" || Str(acc[0], "label") != "Vorneo" || Str(acc[0], "status") != "disconnected" {
		t.Errorf("accounts = %v", acc)
	}
	fk := mGet(t, d, ctx, "PRAGMA foreign_keys")
	if Int(fk, "foreign_keys") != 1 {
		t.Error("foreign keys are off")
	}
	if d.Remote() || d.Account() != "vorneo" {
		t.Errorf("Remote = %v, Account = %q", d.Remote(), d.Account())
	}
}

func insertMessage(t *testing.T, ctx context.Context, q Sql, waID, body string) int64 {
	t.Helper()
	chat, err := q.Get(ctx, "SELECT id FROM chats WHERE jid = ?", "628123@s.whatsapp.net")
	if err != nil {
		t.Fatal(err)
	}
	chatID := Int(chat, "id")
	if chat == nil {
		res := mRun(t, q, ctx, "INSERT INTO chats (account_id, kind, jid, created_at) VALUES (?, ?, ?, ?)",
			"vorneo", "dm", "628123@s.whatsapp.net", 1)
		chatID = res.LastID
	}
	res := mRun(t, q, ctx, `INSERT INTO messages (account_id, chat_id, wa_message_id, direction, origin, type, body, sent_at, received_at)
		VALUES (?, ?, ?, 'in', 'customer', 'text', ?, 1, 1)`, "vorneo", chatID, waID, body)
	return res.LastID
}

func TestFullTextSearchFollowsTheBody(t *testing.T) {
	d, _ := freshDB(t)
	ctx := t.Context()
	id := insertMessage(t, ctx, d, "m1", "Rumah dijual di Banjarbaru")
	match := func(term string) int {
		rows := mAll(t, d, ctx, "SELECT rowid FROM messages_fts WHERE messages_fts MATCH ?", term)
		return len(rows)
	}
	if match("banjarbaru") != 1 {
		t.Fatal("MATCH finds no inserted message")
	}
	mRun(t, d, ctx, "UPDATE messages SET body = ? WHERE id = ?", "Tanah kavling Martapura", id)
	if match("banjarbaru") != 0 || match("martapura") != 1 {
		t.Error("UPDATE OF body did not re-index")
	}
}

func TestRefusesANewerSchema(t *testing.T) {
	d, path := freshDB(t)
	mRun(t, d, t.Context(), "PRAGMA user_version = 8")
	d.Close()
	_, err := Open(t.Context(), FileConfig(path), "vorneo", "Vorneo")
	want := regexp.MustCompile(`is at schema 8, this code knows 7\. Deploy newer code\.$`)
	if err == nil || !want.MatchString(err.Error()) {
		t.Fatalf("err = %v", err)
	}
}

func TestTwoOpensDoNotMigrateTwice(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inbox.db")
	var wg sync.WaitGroup
	dbs := make([]DB, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Go(func() {
			dbs[i], errs[i] = Open(t.Context(), FileConfig(path), "vorneo", fmt.Sprintf("Vorneo %d", i))
		})
	}
	wg.Wait()
	for i := range 2 {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		defer dbs[i].Close()
	}
	rows := mAll(t, dbs[0], t.Context(), "SELECT id FROM accounts")
	tables := mAll(t, dbs[1], t.Context(), "SELECT name FROM sqlite_master WHERE name = 'external_refs'")
	if len(rows) != 1 || len(tables) != 1 {
		t.Errorf("accounts = %v, external_refs = %v", rows, tables)
	}
}

// Node: "the migration: gives media that failed for good, with its message
// kept, one more go" (test/reupload.test.ts). A version 3 file is built by
// hand, then opened.
func TestMigrationGivesFailedMediaOneMoreGo(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "inbox.db")
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range schema.Migrations[:3] {
		for _, stmt := range m {
			if _, err := raw.ExecContext(ctx, stmt); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, stmt := range []string{
		"PRAGMA user_version = 3",
		"INSERT INTO chats (id, account_id, kind, jid, created_at) VALUES (1, 'vorneo', 'dm', '628123@s.whatsapp.net', 1)",
		"INSERT INTO messages (id, account_id, chat_id, wa_message_id, direction, origin, type, sent_at, received_at) VALUES (1, 'vorneo', 1, 'a', 'in', 'history', 'image', 1, 1), (2, 'vorneo', 1, 'b', 'in', 'history', 'image', 1, 1)",
		"INSERT INTO media (message_id, kind, source, status, attempts, error) VALUES (1, 'image', '{}', 'failed', 6, 'Failed to fetch stream')",
		"INSERT INTO media (message_id, kind, source, status, attempts, error) VALUES (2, 'image', NULL, 'failed', 6, 'gone')",
	} {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	raw.Close()

	d, err := Open(ctx, FileConfig(path), "vorneo", "Vorneo")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	rows := mAll(t, d, ctx, "SELECT message_id, status, attempts, error FROM media ORDER BY message_id")
	if len(rows) != 2 {
		t.Fatalf("media = %v", rows)
	}
	if Str(rows[0], "status") != "pending" || Int(rows[0], "attempts") != 0 || StrP(rows[0], "error") != nil {
		t.Errorf("kept source: %v", rows[0])
	}
	if Str(rows[1], "status") != "failed" || Int(rows[1], "attempts") != 6 {
		t.Errorf("no source: %v", rows[1])
	}
}

func TestTxCommitsAndRollsBack(t *testing.T) {
	d, _ := freshDB(t)
	ctx := t.Context()
	boom := errors.New("boom")
	err := d.Tx(ctx, func(q Sql) error {
		insertMessage(t, ctx, q, "m1", "one")
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	func() {
		defer func() { recover() }()
		_ = d.Tx(ctx, func(q Sql) error {
			insertMessage(t, ctx, q, "m2", "two")
			panic("bad")
		})
	}()
	if n := len(mAll(t, d, ctx, "SELECT id FROM chats")); n != 0 {
		t.Fatalf("rolled back transactions left %d chats", n)
	}
	if err := d.Tx(ctx, func(q Sql) error {
		insertMessage(t, ctx, q, "m3", "three")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if n := len(mAll(t, d, ctx, "SELECT id FROM messages")); n != 1 {
		t.Fatalf("committed transaction left %d messages", n)
	}
}

func TestValuesRoundTrip(t *testing.T) {
	d, _ := freshDB(t)
	s := "text"
	var nilStr *string
	row := mGet(t, d, t.Context(), "SELECT ? AS b, ? AS i, ? AS big, ? AS f, ? AS s, ? AS p, ? AS np, ? AS blob, ? AS n",
		true, 7, int64(1)<<60, 1.5, "x", &s, nilStr, []byte{0, 1}, nil)
	want := Row{"b": int64(1), "i": int64(7), "big": int64(1) << 60, "f": 1.5, "s": "x", "p": "text", "np": nil, "blob": []byte{0, 1}, "n": nil}
	if fmt.Sprint(row) != fmt.Sprint(want) {
		t.Errorf("row = %v, want %v", row, want)
	}
	if none := mGet(t, d, t.Context(), "SELECT id FROM chats"); none != nil {
		t.Errorf("Get with no row = %v, want nil", none)
	}
}
