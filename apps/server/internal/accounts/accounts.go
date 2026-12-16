// Package accounts is the account registry (ADR 0002, 0003, 0005): which
// WhatsApp accounts wa-hub holds, where each one's data lives, and how each
// one behaves. It loads from accounts.json (or WA_HUB_ACCOUNTS), so adding an
// account is config, not code.
//
//	{ "accounts": [
//	    { "id": "vorneo", "label": "Vorneo", "database": "vorneo-wa", "bucket": "vorneo-wa" },
//	    { "id": "personal", "label": "Personal", "policy": { "media": "on-demand", "skip": ["video"] } }
//	] }
//
// Anything left out takes DefaultPolicy, which copies what vorneo's wa-inbox
// did. Validation follows src/shared/accounts.ts, error texts included.
//
// Accounts added from the dashboard live in a second file of the same shape
// (AddedFile, ADR 0010), merged after accounts.json.
package accounts

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/zakiego/wa-hub/internal/tz"
)

// BusinessHours is the span, in whole hours, that counts toward response time.
type BusinessHours struct {
	Open  int `json:"open"`
	Close int `json:"close"`
}

// QuietHours is the span the pace sends nothing: from From o'clock to Until o'clock.
type QuietHours struct {
	From  int `json:"from"`
	Until int `json:"until"`
}

type Policy struct {
	// IANA zone for days, business hours and quiet hours.
	Timezone string `json:"timezone"`
	// Hours (0 to 24) that count toward response time in the stats.
	BusinessHours BusinessHours `json:"businessHours"`
	// Hours (0 to 23) the pace sends nothing.
	QuietHours QuietHours `json:"quietHours"`
	// "all" downloads at once, "on-demand" when first read, "none" never.
	Media string `json:"media"`
	// Media kinds never downloaded, whatever Media says: their rows keep only
	// the facts, like "none". Any of MediaKinds.
	Skip []string `json:"skip,omitempty"`
	// false drops group chats at ingest.
	Groups bool `json:"groups"`
	// Language for audio transcripts ("id", "en"), or nil for none.
	Transcription *string `json:"transcription"`
	// true lets the account send text messages a person or a client with the
	// send scope wrote (ADR 0009). Off unless set.
	Send bool `json:"send,omitempty"`
	// true lets the dashboard's reply advisor read this account's messages
	// and hand them to the model (ADR 0009). Off unless set.
	Advisor bool `json:"advisor,omitempty"`
}

type Account struct {
	// Lowercase letters, digits and dashes: it goes into object keys and URLs.
	ID    string `json:"id"`
	Label string `json:"label"`
	// The Lumbung database, default wa-<id>.
	Database string `json:"database"`
	// The Lumbung bucket, default wa-<id>.
	Bucket string `json:"bucket"`
	Policy Policy `json:"policy"`
	// Added marks an account made from the dashboard (ADR 0010). It always
	// keeps its archive and media under DATA_DIR/<id>/, even with LUMBUNG_URL
	// set, and runs under the ingest supervisor. It comes from which file the
	// account is in, never from the JSON.
	Added bool `json:"-"`
}

const (
	MediaAll      = "all"
	MediaOnDemand = "on-demand"
	MediaNone     = "none"
)

// MediaKinds are the kinds normalize gives a media row, the values Skip takes.
var MediaKinds = []string{"image", "video", "audio", "document", "sticker"}

// DefaultPolicy copies what vorneo's wa-inbox did.
var DefaultPolicy = Policy{
	Timezone:      "Asia/Makassar",
	BusinessHours: BusinessHours{Open: 8, Close: 21},
	QuietHours:    QuietHours{From: 23, Until: 6},
	Media:         MediaAll,
	Groups:        true,
	Transcription: nil,
}

var IDRe = regexp.MustCompile("^[a-z0-9](?:[a-z0-9-]{0,30}[a-z0-9])?$")

var (
	lumbungNameRe   = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,62}$")
	transcriptionRe = regexp.MustCompile("^[a-z]{2,3}$")
)

// Registry is the loaded set of accounts, in file order.
type Registry struct {
	accounts []Account
	byID     map[string]Account
}

// NewRegistry checks that ids, databases and buckets are all distinct. It may
// be empty: a fresh install adds its first account from the dashboard, and a
// process that needs one fails at Require.
func NewRegistry(accounts []Account) (*Registry, error) {
	r := &Registry{byID: map[string]Account{}}
	databases := map[string]bool{}
	buckets := map[string]bool{}
	for _, a := range accounts {
		if a.ID == SupervisorID {
			return nil, fmt.Errorf("accounts: id %s is reserved for the ingest supervisor", a.ID)
		}
		if _, ok := r.byID[a.ID]; ok {
			return nil, fmt.Errorf("accounts: duplicate id %s", a.ID)
		}
		// ADR 0002: one database and one bucket per account, never shared.
		if databases[a.Database] {
			return nil, fmt.Errorf("accounts: database %s is used twice", a.Database)
		}
		if buckets[a.Bucket] {
			return nil, fmt.Errorf("accounts: bucket %s is used twice", a.Bucket)
		}
		r.byID[a.ID] = a
		databases[a.Database] = true
		buckets[a.Bucket] = true
	}
	r.accounts = slices.Clone(accounts)
	return r, nil
}

func (r *Registry) Accounts() []Account { return slices.Clone(r.accounts) }

func (r *Registry) Get(id string) (Account, bool) {
	a, ok := r.byID[id]
	return a, ok
}

// Require returns the account or an error, for the processes that start on
// one. An empty id reads as no id at all.
func (r *Registry) Require(id string) (Account, error) {
	if a, ok := r.byID[id]; ok && id != "" {
		return a, nil
	}
	shown := "null"
	if id != "" {
		shown = jsonString(id)
	}
	return Account{}, fmt.Errorf("unknown account %s; known: %s", shown, strings.Join(r.IDs(), ", "))
}

func (r *Registry) IDs() []string {
	ids := make([]string, len(r.accounts))
	for i, a := range r.accounts {
		ids[i] = a.ID
	}
	return ids
}

// Parse reads one account from its JSON shape, fills in defaults and checks
// every field.
func Parse(raw json.RawMessage) (Account, error) {
	var v any
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &v); err != nil {
			return Account{}, fmt.Errorf("account: %w", err)
		}
	}
	return parseValue(v)
}

func parseValue(v any) (Account, error) {
	r, _ := v.(map[string]any)

	id := ""
	if x, ok := field(r, "id"); ok {
		id = jsString(x)
	}
	if !IDRe.MatchString(id) {
		return Account{}, fmt.Errorf("account id %s: use lowercase letters, digits and dashes", jsonString(id))
	}
	at := "account " + id

	database := "wa-" + id
	if x, ok := field(r, "database"); ok {
		database = jsString(x)
	}
	bucket := "wa-" + id
	if x, ok := field(r, "bucket"); ok {
		bucket = jsString(x)
	}
	if !lumbungNameRe.MatchString(database) {
		return Account{}, fmt.Errorf("%s: bad database name %s", at, database)
	}
	if !lumbungNameRe.MatchString(bucket) {
		return Account{}, fmt.Errorf("%s: bad bucket name %s", at, bucket)
	}

	pv, _ := field(r, "policy")
	p, _ := pv.(map[string]any)

	timezone := DefaultPolicy.Timezone
	if x, ok := field(p, "timezone"); ok {
		timezone = jsString(x)
	}
	if !tz.Valid(timezone) {
		return Account{}, fmt.Errorf("%s: unknown timezone %s", at, timezone)
	}

	open, err := hourField(p, "businessHours", "open", float64(DefaultPolicy.BusinessHours.Open), at+": businessHours.open", 24)
	if err != nil {
		return Account{}, err
	}
	closeH, err := hourField(p, "businessHours", "close", float64(DefaultPolicy.BusinessHours.Close), at+": businessHours.close", 24)
	if err != nil {
		return Account{}, err
	}
	if closeH <= open {
		return Account{}, fmt.Errorf("%s: businessHours.close must be after open", at)
	}
	from, err := hourField(p, "quietHours", "from", float64(DefaultPolicy.QuietHours.From), at+": quietHours.from", 23)
	if err != nil {
		return Account{}, err
	}
	until, err := hourField(p, "quietHours", "until", float64(DefaultPolicy.QuietHours.Until), at+": quietHours.until", 23)
	if err != nil {
		return Account{}, err
	}

	media := DefaultPolicy.Media
	if x, ok := field(p, "media"); ok {
		s, isStr := x.(string)
		if !isStr || (s != MediaAll && s != MediaOnDemand && s != MediaNone) {
			return Account{}, fmt.Errorf("%s: media must be all, on-demand or none", at)
		}
		media = s
	}

	var skip []string
	if x, ok := field(p, "skip"); ok {
		list, isList := x.([]any)
		if !isList {
			return Account{}, fmt.Errorf("%s: skip must be a list of media kinds", at)
		}
		for _, item := range list {
			s, isStr := item.(string)
			if !isStr || !slices.Contains(MediaKinds, s) {
				return Account{}, fmt.Errorf("%s: skip takes %s, not %s", at, strings.Join(MediaKinds, ", "), jsString(item))
			}
			if !slices.Contains(skip, s) {
				skip = append(skip, s)
			}
		}
	}

	groups := DefaultPolicy.Groups
	if x, ok := field(p, "groups"); ok {
		b, isBool := x.(bool)
		if !isBool {
			return Account{}, fmt.Errorf("%s: groups must be true or false", at)
		}
		groups = b
	}

	var transcription *string
	if x, ok := field(p, "transcription"); ok {
		s := jsString(x)
		if !transcriptionRe.MatchString(s) {
			return Account{}, fmt.Errorf("%s: transcription must be a language code or null", at)
		}
		transcription = &s
	}

	send, err := boolField(p, "send", at)
	if err != nil {
		return Account{}, err
	}
	advisor, err := boolField(p, "advisor", at)
	if err != nil {
		return Account{}, err
	}

	label := id
	if x, ok := field(r, "label"); ok {
		label = jsString(x)
	}

	return Account{
		ID:       id,
		Label:    label,
		Database: database,
		Bucket:   bucket,
		Policy: Policy{
			Timezone:      timezone,
			BusinessHours: BusinessHours{Open: open, Close: closeH},
			QuietHours:    QuietHours{From: from, Until: until},
			Media:         media,
			Skip:          skip,
			Groups:        groups,
			Transcription: transcription,
			Send:          send,
			Advisor:       advisor,
		},
	}, nil
}

// boolField is an optional true or false under policy, false when absent.
func boolField(p map[string]any, name, at string) (bool, error) {
	x, ok := field(p, name)
	if !ok {
		return false, nil
	}
	b, isBool := x.(bool)
	if !isBool {
		return false, fmt.Errorf("%s: %s must be true or false", at, name)
	}
	return b, nil
}

// ParseRegistry reads { "accounts": [...] }.
func ParseRegistry(b []byte) (*Registry, error) {
	accounts, err := parseList(b)
	if err != nil {
		return nil, err
	}
	return NewRegistry(accounts)
}

func parseList(b []byte) ([]Account, error) {
	var root any
	if err := json.Unmarshal(b, &root); err != nil {
		return nil, fmt.Errorf("accounts: %w", err)
	}
	m, _ := root.(map[string]any)
	list, ok := m["accounts"].([]any)
	if !ok {
		return nil, errors.New(`accounts: expected { "accounts": [...] }`)
	}
	accounts := make([]Account, 0, len(list))
	for _, item := range list {
		a, err := parseValue(item)
		if err != nil {
			return nil, err
		}
		accounts = append(accounts, a)
	}
	return accounts, nil
}

// Load reads WA_HUB_ACCOUNTS, else ./accounts.json, resolved against cwd, then
// the accounts added from the dashboard (AddedPath) after them. A missing
// accounts.json is an error: no account is assumed. A missing added file is
// no added accounts.
func Load(getenv func(string) string, cwd string) (*Registry, error) {
	file, err := loadFile(getenv, cwd)
	if err != nil {
		return nil, err
	}
	added, err := NewAddedFile(AddedPath(getenv, cwd)).Load()
	if err != nil {
		return nil, err
	}
	return NewRegistry(append(file, added...))
}

func loadFile(getenv func(string) string, cwd string) ([]Account, error) {
	name := getenv("WA_HUB_ACCOUNTS")
	if name == "" {
		name = "accounts.json"
	}
	path := name
	if !filepath.IsAbs(path) {
		path = filepath.Join(cwd, path)
	}
	path = filepath.Clean(path)
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("accounts: %s not found (set WA_HUB_ACCOUNTS)", path)
	}
	if err != nil {
		return nil, fmt.Errorf("accounts: %w", err)
	}
	return parseList(b)
}

// Of builds one account with every default, for tests and the demo. mut may
// change any field; the result is checked as Parse would and Of panics if it
// fails, since a bad fixture is a bug in the test.
func Of(id string, mut func(*Account)) Account {
	a, err := Parse(json.RawMessage(`{"id":` + jsonString(id) + `}`))
	if err != nil {
		panic(err)
	}
	if mut == nil {
		return a
	}
	mut(&a)
	b, err := json.Marshal(a)
	if err != nil {
		panic(err)
	}
	checked, err := Parse(b)
	if err != nil {
		panic(err)
	}
	return checked
}

// field reads key from m the way `m.key ?? fallback` does in JS: a missing
// key and a null both count as absent.
func field(m map[string]any, key string) (any, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return nil, false
	}
	return v, true
}

// hourField reads policy[group][key], as `(p[group] ?? default)[key]` does.
func hourField(p map[string]any, group, key string, def float64, name string, max int) (int, error) {
	gv, ok := field(p, group)
	var v any = def
	present := true
	if ok {
		g, _ := gv.(map[string]any)
		v, present = g[key]
	}
	n := math.NaN()
	if present {
		n = jsNumber(v)
	}
	if math.IsNaN(n) || math.IsInf(n, 0) || n != math.Trunc(n) || n < 0 || n > float64(max) {
		return 0, fmt.Errorf("%s must be a whole hour from 0 to %d", name, max)
	}
	return int(n), nil
}

// jsString is JS String(v) for the values encoding/json produces.
func jsString(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		a := math.Abs(x)
		if a == 0 || (a >= 1e-6 && a < 1e21) {
			return strconv.FormatFloat(x, 'f', -1, 64)
		}
		return strconv.FormatFloat(x, 'g', -1, 64)
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			if e != nil {
				parts[i] = jsString(e)
			}
		}
		return strings.Join(parts, ",")
	default:
		return "[object Object]"
	}
}

// jsNumber is JS Number(v) for the values encoding/json produces.
func jsNumber(v any) float64 {
	switch x := v.(type) {
	case nil:
		return 0
	case float64:
		return x
	case bool:
		if x {
			return 1
		}
		return 0
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0
		}
		if strings.ContainsRune(s, '_') {
			return math.NaN()
		}
		// JS reads 0x, 0o and 0b prefixes without a sign, and a leading zero
		// as decimal, unlike Go's base 0.
		if len(s) > 2 && s[0] == '0' && strings.ContainsRune("xXoObB", rune(s[1])) {
			n, err := strconv.ParseInt(s, 0, 64)
			if err != nil {
				return math.NaN()
			}
			return float64(n)
		}
		if strings.ContainsAny(s, "xXpP") {
			return math.NaN()
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return math.NaN()
		}
		return f
	case []any:
		return jsNumber(jsString(x))
	default:
		return math.NaN()
	}
}

// jsonString is JSON.stringify for a string.
func jsonString(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(b.String(), "\n")
}
