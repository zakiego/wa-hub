package db

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/zakiego/wa-hub/internal/accounts"
)

// fakeLumbung is a Hrana v2 pipeline server with a real SQLite file behind
// it. It keeps batons the way Lumbung does: each response carries a new one
// and the old one stops working. It owns BEGIN, COMMIT and ROLLBACK, and a
// stream with an open transaction holds one connection.
type fakeLumbung struct {
	t       *testing.T
	db      *sql.DB
	srv     *httptest.Server
	mu      sync.Mutex
	streams map[string]*fakeStream
	seq     int

	token string
	// refuse answers the next pipelines with HTTP 429 rate_limited.
	refuse   int
	requests int
	paths    []string
}

type fakeStream struct{ conn *sql.Conn }

func newFakeLumbung(t *testing.T) *fakeLumbung {
	t.Helper()
	sdb, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "lumbung.db")+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeLumbung{t: t, db: sdb, streams: map[string]*fakeStream{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(func() {
		f.srv.Close()
		sdb.Close()
	})
	return f
}

func (f *fakeLumbung) url() string { return f.srv.URL + "/libsql/wa-test/main/" }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeLumbung) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests++
	f.paths = append(f.paths, r.URL.Path)
	if f.token != "" && r.Header.Get("Authorization") != "Bearer "+f.token {
		writeJSON(w, 401, hranaError{Message: "bad token", Code: "unauthorized"})
		return
	}
	if f.refuse > 0 {
		f.refuse--
		writeJSON(w, 429, hranaError{Message: "slow down", Code: "rate_limited"})
		return
	}
	var body struct {
		Baton    *string `json:"baton"`
		Requests []struct {
			Type string     `json:"type"`
			Stmt *hranaStmt `json:"stmt"`
		} `json:"requests"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, 400, hranaError{Message: err.Error(), Code: "bad_request"})
		return
	}
	var st *fakeStream
	if body.Baton == nil {
		st = &fakeStream{}
	} else {
		var ok bool
		if st, ok = f.streams[*body.Baton]; !ok {
			writeJSON(w, 400, hranaError{Message: "stale baton", Code: "invalid_baton"})
			return
		}
		delete(f.streams, *body.Baton)
	}
	results := []any{}
	closed := false
	for _, req := range body.Requests {
		switch req.Type {
		case "close":
			f.end(st, "ROLLBACK")
			closed = true
			results = append(results, map[string]any{"type": "ok", "response": map[string]any{"type": "close"}})
		case "execute":
			res, err := f.execute(r.Context(), st, req.Stmt)
			if err != nil {
				results = append(results, map[string]any{"type": "error", "error": err})
			} else {
				results = append(results, map[string]any{"type": "ok", "response": map[string]any{"type": "execute", "result": res}})
			}
		default:
			results = append(results, map[string]any{"type": "error", "error": hranaError{Message: "unsupported", Code: "bad_request"}})
		}
	}
	var baton *string
	if !closed {
		f.seq++
		b := "baton-" + strconv.Itoa(f.seq)
		f.streams[b] = st
		baton = &b
	}
	writeJSON(w, 200, map[string]any{"baton": baton, "base_url": nil, "results": results})
}

func (f *fakeLumbung) end(st *fakeStream, stmt string) error {
	if st.conn == nil {
		return nil
	}
	_, err := st.conn.ExecContext(context.Background(), stmt)
	st.conn.Close()
	st.conn = nil
	return err
}

func (f *fakeLumbung) execute(ctx context.Context, st *fakeStream, stmt *hranaStmt) (any, *hranaError) {
	empty := map[string]any{"cols": []any{}, "rows": []any{}, "affected_row_count": 0, "last_insert_rowid": nil}
	switch strings.ToUpper(strings.TrimSpace(stmt.SQL)) {
	case "BEGIN", "BEGIN IMMEDIATE":
		if st.conn != nil {
			return nil, &hranaError{Message: "already in a transaction", Code: "bad_request"}
		}
		conn, err := f.db.Conn(ctx)
		if err == nil {
			_, err = conn.ExecContext(ctx, "BEGIN IMMEDIATE")
		}
		if err != nil {
			return nil, &hranaError{Message: err.Error(), Code: "busy"}
		}
		st.conn = conn
		return empty, nil
	case "COMMIT", "ROLLBACK":
		if err := f.end(st, strings.ToUpper(strings.TrimSpace(stmt.SQL))); err != nil {
			return nil, &hranaError{Message: err.Error(), Code: "sqlite_error"}
		}
		return empty, nil
	}
	args := make([]any, len(stmt.Args))
	for i, a := range stmt.Args {
		v, err := decodeValue(a)
		if err != nil {
			return nil, &hranaError{Message: err.Error(), Code: "bad_request"}
		}
		args[i] = v
	}
	conn := st.conn
	if conn == nil {
		c, err := f.db.Conn(ctx)
		if err != nil {
			return nil, &hranaError{Message: err.Error(), Code: "internal"}
		}
		defer c.Close()
		conn = c
	}
	var before int64
	_ = conn.QueryRowContext(ctx, "SELECT total_changes()").Scan(&before)
	rows, err := conn.QueryContext(ctx, stmt.SQL, args...)
	if err != nil {
		return nil, &hranaError{Message: err.Error(), Code: "sqlite_error"}
	}
	cols, _ := rows.Columns()
	outCols := make([]map[string]any, len(cols))
	for i, c := range cols {
		outCols[i] = map[string]any{"name": c, "decltype": nil}
	}
	outRows := [][]hranaValue{}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			rows.Close()
			return nil, &hranaError{Message: err.Error(), Code: "sqlite_error"}
		}
		row := make([]hranaValue, len(cols))
		for i, v := range vals {
			hv, err := encodeValue(v)
			if err != nil {
				rows.Close()
				return nil, &hranaError{Message: err.Error(), Code: "internal"}
			}
			row[i] = hv
		}
		outRows = append(outRows, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, &hranaError{Message: err.Error(), Code: "sqlite_error"}
	}
	rows.Close()
	var after, changes, last int64
	_ = conn.QueryRowContext(ctx, "SELECT total_changes(), changes(), last_insert_rowid()").Scan(&after, &changes, &last)
	affected := int64(0)
	if after != before {
		affected = changes
	}
	var lastID any
	if last != 0 {
		lastID = strconv.FormatInt(last, 10)
	}
	return map[string]any{"cols": outCols, "rows": outRows, "affected_row_count": affected, "last_insert_rowid": lastID}, nil
}

// fakeClock is a clock that only moves when something sleeps on it.
type fakeClock struct {
	mu    sync.Mutex
	now   int64
	slept []int64
}

func (c *fakeClock) Now() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Sleep(ctx context.Context, ms int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now += ms
	c.slept = append(c.slept, ms)
	return ctx.Err()
}

func (c *fakeClock) total() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	var n int64
	for _, s := range c.slept {
		n += s
	}
	return n
}

func openFake(t *testing.T, f *fakeLumbung, rps float64) (DB, *fakeClock) {
	t.Helper()
	clock := &fakeClock{}
	cfg := Config{URL: f.url(), AuthToken: f.token, Label: "lumbung wa-test/main", Remote: true, MaxRPS: rps, Now: clock.Now, Sleep: clock.Sleep}
	d, err := Open(t.Context(), cfg, "vorneo", "Vorneo")
	if err != nil {
		t.Fatal(err)
	}
	return d, clock
}

func TestLumbungMigratesAndRoundTripsEveryValue(t *testing.T) {
	f := newFakeLumbung(t)
	f.token = "lmb_test"
	d, _ := openFake(t, f, 1000)
	ctx := t.Context()
	if !d.Remote() || d.Label() != "lumbung wa-test/main" {
		t.Errorf("Remote = %v, Label = %q", d.Remote(), d.Label())
	}
	if v := Int(mGet(t, d, ctx, "PRAGMA user_version"), "user_version"); v != 7 {
		t.Fatalf("user_version over the wire = %d", v)
	}
	if n := len(mAll(t, d, ctx, "SELECT id FROM accounts WHERE id = 'vorneo'")); n != 1 {
		t.Fatalf("accounts row: %d", n)
	}
	big := int64(1)<<53 + 1
	s := "teks 😀"
	row := mGet(t, d, ctx, "SELECT ? AS b, ? AS i, ? AS big, ? AS f, ? AS s, ? AS p, ? AS blob, ? AS n, ? AS neg",
		true, 7, big, 1.5, "x", &s, []byte{0, 1, 2}, nil, int64(-3))
	want := Row{"b": int64(1), "i": int64(7), "big": big, "f": 1.5, "s": "x", "p": s, "blob": []byte{0, 1, 2}, "n": nil, "neg": int64(-3)}
	if !reflect.DeepEqual(row, want) {
		t.Errorf("row = %#v\nwant %#v", row, want)
	}
	if v, _ := decodeValue(hranaValue{Type: "float", Value: json.RawMessage(`"Infinity"`)}); v != math.Inf(1) {
		t.Errorf("Infinity decodes to %v", v)
	}
	if v, _ := decodeValue(hranaValue{Type: "float", Value: json.RawMessage(`"-Infinity"`)}); v != math.Inf(-1) {
		t.Errorf("-Infinity decodes to %v", v)
	}
	unpadded := strings.TrimRight(base64.StdEncoding.EncodeToString([]byte{9}), "=")
	if v, _ := decodeValue(hranaValue{Type: "blob", Base64: &unpadded}); !reflect.DeepEqual(v, []byte{9}) {
		t.Errorf("unpadded blob decodes to %v", v)
	}
	res := mRun(t, d, ctx, "INSERT INTO chats (account_id, kind, jid, created_at) VALUES ('vorneo', 'dm', 'x@lid', 1)")
	if res.Changes != 1 || res.LastID != 1 {
		t.Errorf("Run = %+v", res)
	}
	if none := mGet(t, d, ctx, "SELECT id FROM chats WHERE id = 99"); none != nil {
		t.Errorf("Get with no row = %v", none)
	}
	for _, p := range f.paths {
		if p != "/libsql/wa-test/main/v2/pipeline" {
			t.Fatalf("request path %q", p)
		}
	}
}

func TestLumbungTransactionCommitsAndRollsBack(t *testing.T) {
	f := newFakeLumbung(t)
	d, _ := openFake(t, f, 1000)
	ctx := t.Context()
	if err := d.Tx(ctx, func(q Sql) error {
		insertMessage(t, ctx, q, "m1", "satu")
		insertMessage(t, ctx, q, "m2", "dua")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	err := d.Tx(ctx, func(q Sql) error {
		insertMessage(t, ctx, q, "m3", "tiga")
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if n := len(mAll(t, d, ctx, "SELECT id FROM messages")); n != 2 {
		t.Fatalf("messages = %d, want 2", n)
	}
	if n := len(mAll(t, d, ctx, "SELECT rowid FROM messages_fts WHERE messages_fts MATCH 'tiga'")); n != 0 {
		t.Fatal("the rolled back message is searchable")
	}
	f.mu.Lock()
	open := len(f.streams)
	f.mu.Unlock()
	if open != 0 {
		t.Errorf("%d streams left open", open)
	}
}

func TestLumbungStaleBaton(t *testing.T) {
	f := newFakeLumbung(t)
	d, _ := openFake(t, f, 1000)
	err := d.Tx(t.Context(), func(q Sql) error {
		f.mu.Lock()
		clear(f.streams)
		f.mu.Unlock()
		_, err := q.Run(t.Context(), "SELECT 1")
		return err
	})
	var le *Error
	if !errors.As(err, &le) || le.Code != "invalid_baton" || le.Status != 400 {
		t.Fatalf("err = %#v", err)
	}
}

func TestLumbungRetriesRateLimits(t *testing.T) {
	f := newFakeLumbung(t)
	d, clock := openFake(t, f, 1000)
	ctx := t.Context()
	f.mu.Lock()
	f.refuse = 1
	f.mu.Unlock()
	if v := Int(mGet(t, d, ctx, "SELECT 42 AS v"), "v"); v != 42 {
		t.Fatalf("v = %d", v)
	}
	if !reflect.DeepEqual(clock.slept[len(clock.slept)-1:], []int64{1000}) {
		t.Errorf("slept %v, want a 1 s backoff", clock.slept)
	}

	f.mu.Lock()
	f.refuse = 100
	f.requests = 0
	f.mu.Unlock()
	clock.slept = nil
	_, err := d.Get(ctx, "SELECT 1")
	var le *Error
	if !errors.As(err, &le) || le.Code != "rate_limited" || le.Status != 429 {
		t.Fatalf("err = %#v", err)
	}
	f.mu.Lock()
	tries := f.requests
	f.mu.Unlock()
	if tries != 5 {
		t.Errorf("tries = %d, want 5", tries)
	}
	var backoff []int64
	for _, s := range clock.slept {
		if s >= 1000 {
			backoff = append(backoff, s)
		}
	}
	if !reflect.DeepEqual(backoff, []int64{1000, 2000, 4000, 8000}) {
		t.Errorf("backoff = %v", backoff)
	}

	// A transaction refused at BEGIN runs again from the start.
	f.mu.Lock()
	f.refuse = 1
	f.mu.Unlock()
	runs := 0
	if err := d.Tx(ctx, func(q Sql) error {
		runs++
		_, err := q.Run(ctx, "SELECT 1")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if runs != 1 {
		t.Errorf("fn ran %d times; a refusal at BEGIN comes before fn", runs)
	}
}

func TestLumbungPace(t *testing.T) {
	f := newFakeLumbung(t)
	d, clock := openFake(t, f, 20)
	ctx := t.Context()
	clock.slept = nil
	start := clock.total()
	for range 10 {
		mGet(t, d, ctx, "SELECT 1")
	}
	if got := clock.total() - start; got < 450 {
		t.Errorf("10 statements at 20 rps slept %d ms, want at least 450", got)
	}
}

// Node: "get their own Lumbung database, bucket and token" (test/isolation.test.ts),
// the database half.
func TestAccountsGetTheirOwnLumbungDatabaseAndToken(t *testing.T) {
	vorneo := accounts.Of("vorneo", func(a *accounts.Account) { a.Lumbung, a.Database, a.Bucket = true, "vorneo-wa", "vorneo-wa" })
	personal := accounts.Of("personal", func(a *accounts.Account) { a.Lumbung, a.Policy.Media = true, accounts.MediaOnDemand })
	local := accounts.Of("shop", nil)
	vars := map[string]string{
		"LUMBUNG_URL":            "http://lumbung:4805/",
		TokenEnvName("vorneo"):   "lmb_v",
		TokenEnvName("personal"): "lmb_p",
	}
	getenv := func(k string) string { return vars[k] }
	v := ConfigFor(getenv, vorneo, "")
	p := ConfigFor(getenv, personal, "")
	if v.URL != "http://lumbung:4805/libsql/vorneo-wa/main/" || p.URL != "http://lumbung:4805/libsql/wa-personal/main/" {
		t.Errorf("URLs = %s, %s", v.URL, p.URL)
	}
	if v.AuthToken != "lmb_v" || p.AuthToken != "lmb_p" {
		t.Errorf("tokens = %s, %s", v.AuthToken, p.AuthToken)
	}
	if v.Label != "lumbung vorneo-wa/main" || !v.Remote || v.MaxRPS != 20 {
		t.Errorf("vorneo config = %+v", v)
	}
	if b := ConfigFor(getenv, vorneo, "replay-check"); b.URL != "http://lumbung:4805/libsql/vorneo-wa/replay-check/" || b.Label != "lumbung vorneo-wa/replay-check" {
		t.Errorf("branch config = %+v", b)
	}
	vars["LUMBUNG_MAX_RPS"] = "5"
	if r := ConfigFor(getenv, vorneo, "").MaxRPS; r != 5 {
		t.Errorf("MaxRPS = %v", r)
	}
	// An account kept in local files stays a file whatever LUMBUNG_URL says.
	if c := ConfigFor(getenv, local, ""); c.Remote || c.URL != "file:/data/shop/inbox.db" {
		t.Errorf("local config = %+v", c)
	}
	if TokenEnvName("my-shop") != "LUMBUNG_TOKEN_MY_SHOP" {
		t.Error("TokenEnvName")
	}
	dev := map[string]string{"LUMBUNG_TOKEN": "dev"}
	if got := LumbungToken(func(k string) string { return dev[k] }, "personal"); got != "dev" {
		t.Errorf("a shared dev token is the last fallback: got %q", got)
	}
}

func TestSecretsComeFromTheVariableThenTheFile(t *testing.T) {
	dir := t.TempDir()
	old := secretsDir
	secretsDir = dir
	t.Cleanup(func() { secretsDir = old })
	if err := os.WriteFile(filepath.Join(dir, "lumbung-token-vorneo"), []byte("  from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	none := func(string) string { return "" }
	if got := LumbungToken(none, "vorneo"); got != "from-file" {
		t.Errorf("file secret = %q", got)
	}
	set := func(k string) string {
		if k == "LUMBUNG_TOKEN_VORNEO" {
			return " from-var "
		}
		return ""
	}
	if got := LumbungToken(set, "vorneo"); got != "from-var" {
		t.Errorf("variable secret = %q", got)
	}
	if got := LumbungToken(none, "personal"); got != "" {
		t.Errorf("no secret = %q", got)
	}
}

// Node: "get their own file and their own media folder without Lumbung"
// (test/isolation.test.ts), the database half.
func TestAccountsGetTheirOwnFile(t *testing.T) {
	dataDir := t.TempDir()
	getenv := func(k string) string {
		if k == "DATA_DIR" {
			return dataDir
		}
		return ""
	}
	open := func(a accounts.Account) DB {
		d, err := Open(t.Context(), ConfigFor(getenv, a, ""), a.ID, a.Label)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { d.Close() })
		return d
	}
	v := open(accounts.Of("vorneo", nil))
	p := open(accounts.Of("personal", nil))
	if v.Label() == p.Label() || !strings.HasSuffix(v.Label(), "/vorneo/inbox.db") || !strings.HasSuffix(p.Label(), "/personal/inbox.db") {
		t.Errorf("labels = %s, %s", v.Label(), p.Label())
	}
	if v.Account() != "vorneo" || p.Account() != "personal" {
		t.Errorf("accounts = %s, %s", v.Account(), p.Account())
	}
	if ConfigFor(func(string) string { return "" }, accounts.Of("x", nil), "").URL != "file:/data/x/inbox.db" {
		t.Error("DATA_DIR does not default to /data")
	}

}

// New: Node's fetch gave up after undici's 300 s header timeout. A Lumbung
// that accepts a request and never answers must not hang the ingest worker
// for good, so the default client has a timeout.
func TestLumbungDefaultClientHasATimeout(t *testing.T) {
	d, err := openRemote(Config{URL: "http://127.0.0.1:1/libsql/x/main/", Now: func() int64 { return 0 }}, "vorneo")
	if err != nil {
		t.Fatal(err)
	}
	c := d.(*remoteDB).client
	if c == http.DefaultClient || c.Timeout != RequestTimeout || RequestTimeout <= 0 {
		t.Fatalf("client timeout %s", c.Timeout)
	}
}
