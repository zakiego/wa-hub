package db

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zakiego/wa-hub/internal/accounts"
)

// This file reaches Lumbung over libSQL's HTTP protocol (Hrana over JSON,
// v2 pipeline). It is a small client of our own rather than a database/sql
// driver: Lumbung closes a stream after 10 s idle and caps a token at 16
// streams, so a pool of idle connections turns into invalid_baton errors, and
// the retry logic needs Lumbung's error code (rate_limited, busy), which a
// driver hides.

// secretsDir is where compose mounts Docker secrets. Tests point it elsewhere.
var secretsDir = "/run/secrets"

// Secret is the env var when set (dev), else the Docker secret compose mounts
// at /run/secrets/<file> (the mini, where no secret sits in an env file), else
// "". Both are trimmed.
func Secret(getenv func(string) string, name, file string) string {
	if v := strings.TrimSpace(getenv(name)); v != "" {
		return v
	}
	b, err := os.ReadFile(filepath.Join(secretsDir, file))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// TokenEnvName is the env var for an account's Lumbung token:
// LUMBUNG_TOKEN_PERSONAL for personal.
func TokenEnvName(id string) string {
	return "LUMBUNG_TOKEN_" + strings.ReplaceAll(strings.ToUpper(id), "-", "_")
}

// LumbungToken is an account's Lumbung token (ADR 0002: one token per
// account): LUMBUNG_TOKEN_<ID>, else the Docker secret lumbung-token-<id>,
// else LUMBUNG_TOKEN for dev.
func LumbungToken(getenv func(string) string, id string) string {
	if t := Secret(getenv, TokenEnvName(id), "lumbung-token-"+id); t != "" {
		return t
	}
	return Secret(getenv, "LUMBUNG_TOKEN", "lumbung-token")
}

// ConfigFor is the account's Lumbung database when LUMBUNG_URL is set, a
// local file under DATA_DIR/<id>/ otherwise (dev and tests). branch is for
// replay and live tests, which must never touch main; "" means main.
func ConfigFor(getenv func(string) string, a accounts.Account, branch string) Config {
	base := getenv("LUMBUNG_URL")
	// An account added from the dashboard has no Lumbung database or token
	// (ADR 0010), so it stays a local file whatever LUMBUNG_URL says.
	if base == "" || a.Added {
		dir := getenv("DATA_DIR")
		if dir == "" {
			dir = "/data"
		}
		return FileConfig(dir + "/" + a.ID + "/inbox.db")
	}
	if branch == "" {
		branch = "main"
	}
	rps, err := strconv.ParseFloat(strings.TrimSpace(getenv("LUMBUNG_MAX_RPS")), 64)
	if err != nil || !(rps > 0) {
		rps = 20
	}
	return Config{
		// The trailing slash matters: paths resolve against it.
		URL:       strings.TrimRight(base, "/") + "/libsql/" + url.PathEscape(a.Database) + "/" + url.PathEscape(branch) + "/",
		AuthToken: LumbungToken(getenv, a.ID),
		Label:     "lumbung " + a.Database + "/" + branch,
		Remote:    true,
		MaxRPS:    rps,
	}
}

// Error is a refusal from Lumbung: a failed HTTP status with a
// {message, code} body, or an error result inside a pipeline (Status 200).
type Error struct {
	Code    string
	Message string
	Status  int
}

func (e *Error) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("lumbung: %s (HTTP %d)", e.Message, e.Status)
	}
	return fmt.Sprintf("lumbung: %s: %s", e.Code, e.Message)
}

// retryable errors mean "not now": Lumbung refused before running anything.
func retryable(err error) bool {
	var e *Error
	return errors.As(err, &e) && (e.Code == "rate_limited" || e.Code == "busy")
}

const retries = 5

// sleepCtx waits ms milliseconds or until ctx ends.
func sleepCtx(ctx context.Context, ms int64) error {
	if ms <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// RequestTimeout is the most one request to Lumbung may take when Config.HTTP
// is unset. A statement is one short request, so this only ends a request
// the engine accepted and never answered, which would otherwise hold the DB
// mutex, and the ingest worker, for good. Node's fetch gave up after 300 s.
const RequestTimeout = 120 * time.Second

type remoteDB struct {
	// mu is held for a statement's round trip, its retries included, and for
	// the whole of a Tx. The pace state is only touched under it.
	mu       sync.Mutex
	account  string
	label    string
	pipeline string
	token    string
	client   *http.Client
	now      func() int64
	sleep    func(ctx context.Context, ms int64) error
	gapMs    float64
	next     float64
}

func openRemote(cfg Config, account string) (DB, error) {
	if cfg.Now == nil {
		return nil, errors.New("db: Config.Now is required for Lumbung (it paces requests)")
	}
	if !strings.HasSuffix(cfg.URL, "/") {
		return nil, fmt.Errorf("db: Lumbung URL %q must end in a slash", cfg.URL)
	}
	client := cfg.HTTP
	if client == nil {
		client = &http.Client{Timeout: RequestTimeout}
	}
	sleep := cfg.Sleep
	if sleep == nil {
		sleep = sleepCtx
	}
	rps := cfg.MaxRPS
	if !(rps > 0) {
		rps = 20
	}
	label := cfg.Label
	if label == "" {
		label = cfg.URL
	}
	return &remoteDB{
		account:  account,
		label:    label,
		pipeline: cfg.URL + "v2/pipeline",
		token:    cfg.AuthToken,
		client:   client,
		now:      cfg.Now,
		sleep:    sleep,
		gapMs:    1000 / rps,
	}, nil
}

func (r *remoteDB) Account() string { return r.account }
func (r *remoteDB) Label() string   { return r.label }
func (r *remoteDB) Remote() bool    { return true }
func (r *remoteDB) Close() error    { return nil }

// pace keeps requests at least gapMs apart (src/shared/db.ts Pace). Lumbung
// rate limits each token, and the ingest and api share one, so each takes
// part of the budget and a history sync slows down instead of failing.
func (r *remoteDB) pace(ctx context.Context) error {
	now := float64(r.now())
	at := math.Max(now, r.next)
	r.next = at + r.gapMs
	if at > now {
		return r.sleep(ctx, int64(math.Ceil(at-now)))
	}
	return nil
}

// withRetry runs fn again after a rate limit or a busy writer, backing off
// 1, 2, 4 and 8 s, 5 attempts in all.
func (r *remoteDB) withRetry(ctx context.Context, fn func() error) error {
	for attempt := 0; ; attempt++ {
		err := fn()
		if err == nil || !retryable(err) || attempt >= retries-1 {
			return err
		}
		if err := r.sleep(ctx, 1000<<attempt); err != nil {
			return err
		}
	}
}

func (r *remoteDB) Get(ctx context.Context, q string, args ...any) (Row, error) {
	rows, err := r.All(ctx, q, args...)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func (r *remoteDB) All(ctx context.Context, q string, args ...any) ([]Row, error) {
	res, err := r.single(ctx, q, args)
	if err != nil {
		return nil, err
	}
	return res.rows(), nil
}

func (r *remoteDB) Run(ctx context.Context, q string, args ...any) (Result, error) {
	res, err := r.single(ctx, q, args)
	if err != nil {
		return Result{}, err
	}
	return res.result(), nil
}

// single runs one statement on its own stream: [execute, close].
func (r *remoteDB) single(ctx context.Context, q string, args []any) (*stmtResult, error) {
	st, err := encodeStmt(q, args)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var out *stmtResult
	err = r.withRetry(ctx, func() error {
		if err := r.pace(ctx); err != nil {
			return err
		}
		_, results, err := r.post(ctx, nil, []any{executeReq(st), closeReq})
		if err != nil {
			return err
		}
		out, err = results[0].execute()
		return err
	})
	return out, err
}

// Tx opens a stream with BEGIN IMMEDIATE, runs each statement as one request
// carrying the baton of the one before, and ends with [COMMIT, close]. On an
// error it sends [ROLLBACK, close] and ignores the answer. A refused statement
// rolls the whole transaction back, so after rate_limited or busy, fn runs
// again from the start.
func (r *remoteDB) Tx(ctx context.Context, fn func(q Sql) error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.withRetry(ctx, func() error { return r.txOnce(ctx, fn) })
}

func (r *remoteDB) txOnce(ctx context.Context, fn func(q Sql) error) (err error) {
	begin, _ := encodeStmt("BEGIN IMMEDIATE", nil)
	if err := r.pace(ctx); err != nil {
		return err
	}
	baton, results, err := r.post(ctx, nil, []any{executeReq(begin)})
	if err != nil {
		return err
	}
	if _, err := results[0].execute(); err != nil {
		r.endStream(ctx, baton)
		return err
	}
	t := &remoteTx{r: r, baton: baton}
	committed := false
	defer func() {
		if !committed {
			r.rollback(ctx, t.baton)
		}
	}()
	if err := fn(t); err != nil {
		return err
	}
	commit, _ := encodeStmt("COMMIT", nil)
	if err := r.pace(ctx); err != nil {
		return err
	}
	_, results, err = r.post(ctx, t.baton, []any{executeReq(commit), closeReq})
	if err != nil {
		return err
	}
	if _, err := results[0].execute(); err != nil {
		return err
	}
	committed = true
	return nil
}

// rollback is best effort: the stream may already be gone, and Lumbung rolls
// back a stream that idles out anyway.
func (r *remoteDB) rollback(ctx context.Context, baton *string) {
	if baton == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	rb, _ := encodeStmt("ROLLBACK", nil)
	if r.pace(ctx) == nil {
		_, _, _ = r.post(ctx, baton, []any{executeReq(rb), closeReq})
	}
}

func (r *remoteDB) endStream(ctx context.Context, baton *string) {
	if baton == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	if r.pace(ctx) == nil {
		_, _, _ = r.post(ctx, baton, []any{closeReq})
	}
}

// remoteTx is the Sql inside a Tx: each statement is one request on the
// transaction's stream. Its Tx already holds the mutex.
type remoteTx struct {
	r     *remoteDB
	baton *string
}

func (t *remoteTx) exec(ctx context.Context, q string, args []any) (*stmtResult, error) {
	st, err := encodeStmt(q, args)
	if err != nil {
		return nil, err
	}
	if err := t.r.pace(ctx); err != nil {
		return nil, err
	}
	baton, results, err := t.r.post(ctx, t.baton, []any{executeReq(st)})
	if err != nil {
		return nil, err
	}
	t.baton = baton
	return results[0].execute()
}

func (t *remoteTx) Get(ctx context.Context, q string, args ...any) (Row, error) {
	res, err := t.exec(ctx, q, args)
	if err != nil {
		return nil, err
	}
	rows := res.rows()
	if len(rows) == 0 {
		return nil, nil
	}
	return rows[0], nil
}

func (t *remoteTx) All(ctx context.Context, q string, args ...any) ([]Row, error) {
	res, err := t.exec(ctx, q, args)
	if err != nil {
		return nil, err
	}
	return res.rows(), nil
}

func (t *remoteTx) Run(ctx context.Context, q string, args ...any) (Result, error) {
	res, err := t.exec(ctx, q, args)
	if err != nil {
		return Result{}, err
	}
	return res.result(), nil
}

// The wire format.

type hranaValue struct {
	Type   string          `json:"type"`
	Value  json.RawMessage `json:"value,omitempty"`
	Base64 *string         `json:"base64,omitempty"`
}

type hranaStmt struct {
	SQL      string       `json:"sql"`
	Args     []hranaValue `json:"args"`
	WantRows bool         `json:"want_rows"`
}

type hranaReq struct {
	Type string     `json:"type"`
	Stmt *hranaStmt `json:"stmt,omitempty"`
}

var closeReq = hranaReq{Type: "close"}

func executeReq(st *hranaStmt) hranaReq { return hranaReq{Type: "execute", Stmt: st} }

type hranaError struct {
	Message string `json:"message"`
	Code    string `json:"code"`
}

type stmtResult struct {
	Cols []struct {
		Name *string `json:"name"`
	} `json:"cols"`
	Rows             [][]hranaValue `json:"rows"`
	AffectedRowCount int64          `json:"affected_row_count"`
	LastInsertRowid  *string        `json:"last_insert_rowid"`

	decoded []Row
}

type streamResult struct {
	Type     string      `json:"type"`
	Error    *hranaError `json:"error"`
	Response *struct {
		Type   string      `json:"type"`
		Result *stmtResult `json:"result"`
	} `json:"response"`
}

func (s streamResult) execute() (*stmtResult, error) {
	if s.Type == "error" {
		e := &Error{Status: http.StatusOK}
		if s.Error != nil {
			e.Code, e.Message = s.Error.Code, s.Error.Message
		}
		return nil, e
	}
	if s.Type != "ok" || s.Response == nil || s.Response.Result == nil {
		return nil, fmt.Errorf("lumbung: unexpected result type %q", s.Type)
	}
	if err := s.Response.Result.decode(); err != nil {
		return nil, err
	}
	return s.Response.Result, nil
}

type pipelineResp struct {
	Baton   *string        `json:"baton"`
	Results []streamResult `json:"results"`
}

// post sends one pipeline. It returns the stream's next baton (nil once the
// stream is closed) and one result per request.
func (r *remoteDB) post(ctx context.Context, baton *string, reqs []any) (*string, []streamResult, error) {
	body, err := json.Marshal(struct {
		Baton    *string `json:"baton"`
		Requests []any   `json:"requests"`
	}{baton, reqs})
	if err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.pipeline, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if r.token != "" {
		req.Header.Set("Authorization", "Bearer "+r.token)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode != http.StatusOK {
		var he hranaError
		if json.Unmarshal(raw, &he) != nil || (he.Code == "" && he.Message == "") {
			msg := string(raw)
			if len(msg) > 200 {
				msg = msg[:200]
			}
			he.Message = msg
		}
		return nil, nil, &Error{Code: he.Code, Message: he.Message, Status: resp.StatusCode}
	}
	var pr pipelineResp
	if err := json.Unmarshal(raw, &pr); err != nil {
		return nil, nil, fmt.Errorf("lumbung: bad pipeline response: %w", err)
	}
	if len(pr.Results) != len(reqs) {
		return nil, nil, fmt.Errorf("lumbung: %d results for %d requests", len(pr.Results), len(reqs))
	}
	return pr.Baton, pr.Results, nil
}

func encodeStmt(q string, args []any) (*hranaStmt, error) {
	st := &hranaStmt{SQL: q, Args: make([]hranaValue, len(args)), WantRows: true}
	for i, a := range args {
		v, err := encodeValue(bindArg(a))
		if err != nil {
			return nil, fmt.Errorf("arg %d: %w", i+1, err)
		}
		st.Args[i] = v
	}
	return st, nil
}

func encodeValue(v any) (hranaValue, error) {
	switch x := v.(type) {
	case nil:
		return hranaValue{Type: "null"}, nil
	case int64:
		return hranaValue{Type: "integer", Value: json.RawMessage(strconv.Quote(strconv.FormatInt(x, 10)))}, nil
	case float64:
		switch {
		case math.IsNaN(x):
			// SQLite stores NaN as NULL.
			return hranaValue{Type: "null"}, nil
		case math.IsInf(x, 1):
			return hranaValue{Type: "float", Value: json.RawMessage(`"Infinity"`)}, nil
		case math.IsInf(x, -1):
			return hranaValue{Type: "float", Value: json.RawMessage(`"-Infinity"`)}, nil
		}
		return hranaValue{Type: "float", Value: json.RawMessage(strconv.FormatFloat(x, 'g', -1, 64))}, nil
	case string:
		b, err := json.Marshal(x)
		if err != nil {
			return hranaValue{}, err
		}
		return hranaValue{Type: "text", Value: b}, nil
	case []byte:
		s := base64.StdEncoding.EncodeToString(x)
		return hranaValue{Type: "blob", Base64: &s}, nil
	}
	return hranaValue{}, fmt.Errorf("unsupported type %T", v)
}

func decodeValue(v hranaValue) (any, error) {
	switch v.Type {
	case "null":
		return nil, nil
	case "integer":
		var s string
		if err := json.Unmarshal(v.Value, &s); err != nil {
			// Some servers send the integer as a JSON number.
			s = string(v.Value)
		}
		return strconv.ParseInt(s, 10, 64)
	case "float":
		var s string
		if json.Unmarshal(v.Value, &s) == nil {
			switch s {
			case "Infinity":
				return math.Inf(1), nil
			case "-Infinity":
				return math.Inf(-1), nil
			}
			return strconv.ParseFloat(s, 64)
		}
		var f float64
		err := json.Unmarshal(v.Value, &f)
		return f, err
	case "text":
		var s string
		err := json.Unmarshal(v.Value, &s)
		return s, err
	case "blob":
		if v.Base64 == nil {
			return []byte{}, nil
		}
		return base64.RawStdEncoding.DecodeString(strings.TrimRight(*v.Base64, "="))
	}
	return nil, fmt.Errorf("lumbung: unknown value type %q", v.Type)
}

func (s *stmtResult) decode() error {
	s.decoded = make([]Row, 0, len(s.Rows))
	for _, raw := range s.Rows {
		row := make(Row, len(s.Cols))
		for i, c := range s.Cols {
			if i >= len(raw) {
				break
			}
			v, err := decodeValue(raw[i])
			if err != nil {
				return err
			}
			name := ""
			if c.Name != nil {
				name = *c.Name
			}
			row[name] = v
		}
		s.decoded = append(s.decoded, row)
	}
	return nil
}

func (s *stmtResult) rows() []Row { return s.decoded }

func (s *stmtResult) result() Result {
	res := Result{Changes: s.AffectedRowCount}
	if s.LastInsertRowid != nil {
		res.LastID, _ = strconv.ParseInt(*s.LastInsertRowid, 10, 64)
	}
	return res
}
