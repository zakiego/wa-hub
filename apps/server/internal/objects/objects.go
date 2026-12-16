// Package objects is the media store, one per account (ADR 0002). In
// production it is the account's bucket in Lumbung, through its REST object
// API; in dev and tests, plain files under DATA_DIR/<account>/media-store.
// Only PUT and GET: the ingest process uploads media, the app serves it, and
// nothing lists or deletes the bucket. Ported from src/shared/objects.ts.
//
// Get answers like an HTTP origin would (200, 206, 304, 404 or 416), so the
// app can pass the response on without translating it.
package objects

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/jsstr"
)

type GetOptions struct{ Range, IfNoneMatch string }

// Response is an HTTP-shaped answer. Body is never nil; the caller closes it.
type Response struct {
	Status int
	Header http.Header
	Body   io.ReadCloser
}

type Store interface {
	Label() string
	Put(ctx context.Context, key string, body []byte, contentType string) error
	Get(ctx context.Context, key string, o GetOptions) (*Response, error)
}

// For is the account's Lumbung bucket when LUMBUNG_URL is set, local files
// under DATA_DIR/<id>/media-store otherwise.
func For(getenv func(string) string, a accounts.Account) Store {
	// An added account has no bucket or token (ADR 0010): local media.
	if u := getenv("LUMBUNG_URL"); u != "" && !a.Added {
		return NewLumbung(u, a.Bucket, db.LumbungToken(getenv, a.ID), nil)
	}
	dir := getenv("DATA_DIR")
	if dir == "" {
		dir = "/data"
	}
	return NewLocal(filepath.Join(dir, a.ID, "media-store"))
}

// encodeURIComponent escapes s as JavaScript's encodeURIComponent does.
func encodeURIComponent(s string) string {
	e := url.QueryEscape(s)
	e = strings.ReplaceAll(e, "+", "%20")
	for _, keep := range []string{"!", "'", "(", ")", "*"} {
		e = strings.ReplaceAll(e, url.QueryEscape(keep), keep)
	}
	return e
}

type lumbungStore struct {
	base   string
	bucket string
	token  string
	client *http.Client
}

// NewLumbung is a bucket behind Lumbung's REST object API. A nil client
// means http.DefaultClient.
func NewLumbung(baseURL, bucket, token string, c *http.Client) Store {
	if c == nil {
		c = http.DefaultClient
	}
	return &lumbungStore{
		base:   strings.TrimRight(baseURL, "/") + "/v1/buckets/" + encodeURIComponent(bucket) + "/object",
		bucket: bucket,
		token:  token,
		client: c,
	}
}

func (s *lumbungStore) Label() string { return "lumbung bucket " + s.bucket }

func (s *lumbungStore) urlOf(key string) string { return s.base + "?key=" + encodeURIComponent(key) }

func (s *lumbungStore) Put(ctx context.Context, key string, body []byte, contentType string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, s.urlOf(key), bytes.NewReader(body))
	if err != nil {
		return err
	}
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	req.Header.Set("Content-Type", contentType)
	req.ContentLength = int64(len(body))
	res, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		text, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		return fmt.Errorf("Lumbung PUT %s: HTTP %d %s", key, res.StatusCode, jsstr.Slice(string(text), 0, 200))
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	return nil
}

func (s *lumbungStore) Get(ctx context.Context, key string, o GetOptions) (*Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.urlOf(key), nil)
	if err != nil {
		return nil, err
	}
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	if o.Range != "" {
		req.Header.Set("Range", o.Range)
	}
	if o.IfNoneMatch != "" {
		req.Header.Set("If-None-Match", o.IfNoneMatch)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	return &Response{Status: res.StatusCode, Header: res.Header, Body: res.Body}, nil
}

// localStore keeps files on disk, with the content type in a .type file
// beside each object. Keys are content hashes, so a hash of the key is a
// stable ETag.
type localStore struct{ root string }

// NewLocal is a store under dir.
func NewLocal(dir string) Store {
	root, err := filepath.Abs(dir)
	if err != nil {
		root = filepath.Clean(dir)
	}
	return &localStore{root: root}
}

func (s *localStore) Label() string { return "local " + s.root }

func (s *localStore) pathOf(key string) (string, error) {
	p := filepath.Join(s.root, key)
	if !strings.HasPrefix(p, s.root+string(filepath.Separator)) {
		return "", fmt.Errorf("object key escapes the store: %s", key)
	}
	return p, nil
}

func (s *localStore) Put(_ context.Context, key string, body []byte, contentType string) error {
	p, err := s.pathOf(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(p, body, 0o644); err != nil {
		return err
	}
	return os.WriteFile(p+".type", []byte(contentType), 0o644)
}

func empty(status int, h http.Header) *Response {
	if h == nil {
		h = http.Header{}
	}
	return &Response{Status: status, Header: h, Body: http.NoBody}
}

func (s *localStore) Get(_ context.Context, key string, o GetOptions) (*Response, error) {
	p, err := s.pathOf(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if errors.Is(err, os.ErrNotExist) {
		return empty(http.StatusNotFound, nil), nil
	}
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := info.Size()
	contentType := "application/octet-stream"
	if b, err := os.ReadFile(p + ".type"); err == nil {
		contentType = strings.TrimSpace(string(b))
	}
	sum := sha256.Sum256([]byte(key))
	etag := `"` + hex.EncodeToString(sum[:])[:32] + `"`
	if o.IfNoneMatch != "" && matches(o.IfNoneMatch, etag) {
		h := http.Header{}
		h.Set("ETag", etag)
		return empty(http.StatusNotModified, h), nil
	}
	start, end, kind := int64(0), size-1, None
	if o.Range != "" {
		start, end, kind = ParseRange(o.Range, size)
	}
	if kind == Unsatisfiable {
		h := http.Header{}
		h.Set("Content-Range", fmt.Sprintf("bytes */%d", size))
		return empty(http.StatusRequestedRangeNotSatisfiable, h), nil
	}
	if kind == None {
		start, end = 0, size-1
	}
	length := max(0, end-start+1)
	h := http.Header{}
	h.Set("Content-Type", contentType)
	h.Set("Content-Length", strconv.FormatInt(length, 10))
	h.Set("ETag", etag)
	status := http.StatusOK
	if kind == OK {
		h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
		status = http.StatusPartialContent
	}
	if length == 0 {
		return empty(status, h), nil
	}
	ok = true
	return &Response{Status: status, Header: h, Body: sectionCloser{io.NewSectionReader(f, start, length), f}}, nil
}

type sectionCloser struct {
	io.Reader
	io.Closer
}

func matches(header, etag string) bool {
	if strings.TrimSpace(header) == "*" {
		return true
	}
	for _, t := range strings.Split(header, ",") {
		if strings.TrimPrefix(strings.TrimSpace(t), "W/") == etag {
			return true
		}
	}
	return false
}

// RangeKind says what ParseRange found.
type RangeKind int

const (
	// None: no range it understands, so the whole object goes.
	None RangeKind = iota
	// OK: serve start to end, both inclusive.
	OK
	// Unsatisfiable: answer 416.
	Unsatisfiable
)

var rangeRe = regexp.MustCompile(`^bytes=(\d*)-(\d*)$`)

// digits reads a run of decimal digits; one too big for int64 reads as the
// largest int64, which every comparison below treats as "past the end".
func digits(s string) int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return math.MaxInt64
	}
	return n
}

// ParseRange reads one bytes= range: a-b, a- or -n, clamped to the object.
// Anything else (a list, another unit) is None, which RFC 9110 allows, and
// the whole object goes.
func ParseRange(header string, size int64) (start, end int64, kind RangeKind) {
	m := rangeRe.FindStringSubmatch(strings.TrimSpace(header))
	if m == nil || (m[1] == "" && m[2] == "") {
		return 0, 0, None
	}
	if m[1] == "" {
		n := digits(m[2])
		if n == 0 || size == 0 {
			return 0, 0, Unsatisfiable
		}
		return max(0, size-n), size - 1, OK
	}
	start = digits(m[1])
	end = size - 1
	if m[2] != "" {
		end = min(digits(m[2]), size-1)
	}
	if start >= size || end < start {
		return 0, 0, Unsatisfiable
	}
	return start, end, OK
}

// MediaKey is where a media object lives: by content hash, so a forwarded
// photo is stored once. The folder is the UTC year and month it was sent.
func MediaKey(account string, sentAt int64, sha256Hex string) string {
	t := time.UnixMilli(sentAt).UTC()
	return fmt.Sprintf("media/%s/%d/%02d/%s", account, t.Year(), int(t.Month()), sha256Hex)
}

// AvatarKey is where a profile photo lives: by content hash, so an unchanged
// photo is stored once.
func AvatarKey(account, sha256Hex string) string {
	return "avatars/" + account + "/" + sha256Hex
}

// KeyRe matches every key the ingest process writes (MediaKey, AvatarKey);
// the app serves only these.
var KeyRe = regexp.MustCompile(`^(?:media/[a-z0-9-]+/\d{4}/\d{2}|avatars/[a-z0-9-]+)/[a-f0-9]{64}$`)
