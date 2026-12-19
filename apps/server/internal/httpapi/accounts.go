package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/hubdb"
	"github.com/zakiego/wa-hub/internal/mcpserver"
	"github.com/zakiego/wa-hub/internal/oauth"
	"github.com/zakiego/wa-hub/internal/pairing"
	"github.com/zakiego/wa-hub/internal/queries"
	"github.com/zakiego/wa-hub/internal/store"
	"github.com/zakiego/wa-hub/internal/tokens"
)

// AccountSet is the accounts the app serves. It follows the accounts in
// hub.db (ADR 0012) while the app runs, so every reader takes a snapshot
// through List or Get rather than keeping the slice.
type AccountSet struct {
	mu   sync.RWMutex
	list []*AccountCtx
	byID map[string]*AccountCtx
	// syncMu makes one Sync at a time.
	syncMu sync.Mutex
}

// NewAccountSet holds list, in its order.
func NewAccountSet(list []AccountCtx) *AccountSet {
	s := &AccountSet{byID: map[string]*AccountCtx{}}
	for i := range list {
		c := list[i]
		s.list = append(s.list, &c)
		s.byID[c.Account.ID] = &c
	}
	return s
}

// List is every account now, in the order they were added.
func (s *AccountSet) List() []*AccountCtx {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.list)
}

// Get is the account with id, or nil.
func (s *AccountSet) Get(id string) *AccountCtx {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.byID[id]
}

// put adds c, or puts it in the place of the account with its id.
func (s *AccountSet) put(c AccountCtx) *AccountCtx {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := &c
	if old := s.byID[c.Account.ID]; old != nil {
		s.list[slices.Index(s.list, old)] = p
	} else {
		s.list = append(s.list, p)
	}
	s.byID[c.Account.ID] = p
	return p
}

func (s *AccountSet) remove(id string) *AccountCtx {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.byID[id]
	if c == nil {
		return nil
	}
	delete(s.byID, id)
	s.list = slices.DeleteFunc(s.list, func(x *AccountCtx) bool { return x == c })
	return c
}

// OpenFunc opens an account's archive and media.
type OpenFunc func(ctx context.Context, a accounts.Account) (AccountCtx, error)

// sameStorage is whether a and b keep their archive and media in one place.
func sameStorage(a, b accounts.Account) bool {
	return a.Lumbung == b.Lumbung && a.Database == b.Database && a.Bucket == b.Bucket
}

// Sync makes the set hold want: new accounts are opened, changed ones take
// their new label and policy, and the ones gone are dropped. A dropped (or
// moved) archive stays open for closeDelay, for the requests still reading
// it. An account that fails to open is left out and its error returned; the
// rest still sync.
func (s *AccountSet) Sync(ctx context.Context, want []accounts.Account, open OpenFunc, closeDelay time.Duration) error {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if closeDelay <= 0 {
		closeDelay = defaultCloseDelay
	}
	later := func(c *AccountCtx) { time.AfterFunc(closeDelay, func() { c.DB.Close() }) }
	var errs []error
	keep := map[string]bool{}
	for _, a := range want {
		keep[a.ID] = true
		cur := s.Get(a.ID)
		switch {
		case cur != nil && reflect.DeepEqual(cur.Account, a):
		case cur != nil && sameStorage(cur.Account, a):
			s.put(AccountCtx{Account: a, DB: cur.DB, Objects: cur.Objects})
		default:
			c, err := open(ctx, a)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", a.ID, err))
				continue
			}
			c.Account = a
			s.put(c)
			if cur != nil {
				later(cur)
			}
		}
	}
	for _, c := range s.List() {
		if !keep[c.Account.ID] {
			s.remove(c.Account.ID)
			later(c)
		}
	}
	return errors.Join(errs...)
}

func (s *AccountSet) configs() []accounts.Account {
	list := s.List()
	out := make([]accounts.Account, len(list))
	for i, c := range list {
		out[i] = c.Account
	}
	return out
}

func (s *AccountSet) mcpAccounts() []mcpserver.Account {
	list := s.List()
	out := make([]mcpserver.Account, len(list))
	for i, c := range list {
		out[i] = mcpserver.Account{Account: c.Account, DB: c.DB, Objects: c.Objects}
	}
	return out
}

func (s *AccountSet) oauthAccounts() []oauth.Account {
	list := s.List()
	out := make([]oauth.Account, len(list))
	for i, c := range list {
		out[i] = oauth.Account{ID: c.Account.ID, Label: c.Account.Label}
	}
	return out
}

// codeErr is a refusal the dashboard reads by its code (lib/api.ts reads
// error as the message and code as the reason), as pair.go answers.
type codeErr struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

// maxLabel is the longest label, in characters.
const maxLabel = 64

// defaultCloseDelay keeps a removed account's database open for the
// requests still reading it.
const defaultCloseDelay = 30 * time.Second

// policyKeys are the policy fields the dashboard may set.
var policyKeys = []string{"timezone", "businessHours", "quietHours", "media", "skip", "groups", "transcription", "send"}

// cleanLabel is the label in m, trimmed, or "" with ok false when it isn't
// one line of 1 to 64 characters.
func cleanLabel(m map[string]any) (string, bool) {
	raw, _ := m["label"].(string)
	label := strings.TrimSpace(raw)
	return label, label != "" && utf8.RuneCountInString(label) <= maxLabel && !strings.ContainsAny(label, "\r\n\t")
}

// syncAccounts brings the set in line with hub.db.
func (a *app) syncAccounts(ctx context.Context) error {
	list, err := a.o.Hub.Accounts(ctx)
	if err != nil {
		return err
	}
	return a.set.Sync(ctx, list, a.o.OpenAccount, a.o.CloseDelay)
}

// addAccount makes a new account from the dashboard (ADR 0010, 0012): it
// writes the account to hub.db, opens its archive and serves it at once. The
// ingest supervisor starts its socket on its next look at hub.db; the socket
// parks as not paired until the dashboard pairs it.
//
//	POST /app/api/accounts  { label, id?, policy?: { send?, media?, groups?, timezone?, ... } }
//	                        201 { account }, the shape GET /app/api/accounts lists
//
// Naming the id of an account removed earlier brings it back, archive and
// all, in the place its archive was kept.
func (a *app) addAccount(w http.ResponseWriter, r *http.Request) error {
	if ct := r.Header.Get("content-type"); !strings.HasPrefix(strings.ToLower(ct), "application/json") {
		return writeJSON(w, http.StatusUnsupportedMediaType, codeErr{"send JSON", "content_type"})
	}
	m := body(r)
	label, ok := cleanLabel(m)
	if !ok {
		return writeJSON(w, http.StatusBadRequest, codeErr{"label must be 1 to 64 characters on one line", "invalid_label"})
	}
	explicit := ""
	if v, ok := m["id"]; ok && v != nil {
		s, isStr := v.(string)
		if !isStr || !accounts.IDRe.MatchString(s) {
			return writeJSON(w, http.StatusBadRequest, codeErr{"id must be 1 to 32 lowercase letters, digits and dashes, starting and ending with a letter or digit", "invalid_id"})
		}
		explicit = s
	}
	policy := map[string]any{
		"media":  accounts.MediaOnDemand,
		"skip":   []string{"video"},
		"groups": true,
		"send":   true,
	}
	if v, ok := m["policy"]; ok && v != nil {
		p, isObj := v.(map[string]any)
		if !isObj {
			return writeJSON(w, http.StatusBadRequest, codeErr{"policy must be an object", "invalid_policy"})
		}
		for _, k := range policyKeys {
			if x, ok := p[k]; ok && x != nil {
				policy[k] = x
			}
		}
	}

	ctx := r.Context()
	a.addMu.Lock()
	defer a.addMu.Unlock()
	live := a.set.configs()
	hasRow := func(id string) bool {
		_, _, err := a.o.Hub.Account(ctx, id)
		return err == nil
	}
	id := explicit
	if id == "" {
		base := accounts.Slug(label)
		if base == "" {
			base = "account"
		}
		// A slug never lands on an id an account removed earlier had, or
		// whose data is still on disk: that archive and pairing belong to
		// another number. Naming the id on purpose brings it back.
		id = accounts.FreeID(base, func(id string) bool {
			return accounts.Conflict(accounts.Account{ID: id, Database: "wa-" + id, Bucket: "wa-" + id}, live) != nil ||
				hasRow(id) || (a.o.HasData != nil && a.o.HasData(id))
		})
	}
	raw, err := json.Marshal(map[string]any{"id": id, "label": label, "policy": policy})
	if err != nil {
		return err
	}
	acc, err := accounts.Parse(raw)
	if err != nil {
		return writeJSON(w, http.StatusBadRequest, codeErr{strings.TrimPrefix(err.Error(), "account "+id+": "), "invalid_policy"})
	}
	if old, removed, err := a.o.Hub.Account(ctx, id); err == nil && removed {
		// Coming back: its archive stays where it was.
		acc.Lumbung, acc.Database, acc.Bucket = old.Lumbung, old.Database, old.Bucket
	}
	if err := accounts.Conflict(acc, live); err != nil {
		return writeJSON(w, http.StatusConflict, codeErr{"account " + id + " already exists", "id_taken"})
	}
	if err := a.o.Hub.AddAccount(ctx, acc); err != nil {
		if errors.Is(err, hubdb.ErrExists) {
			return writeJSON(w, http.StatusConflict, codeErr{"account " + id + " already exists", "id_taken"})
		}
		return err
	}
	if err := a.syncAccounts(ctx); err != nil {
		a.o.Log("[accounts] sync: " + err.Error())
	}
	c := a.set.Get(id)
	if c == nil {
		// It is in hub.db but its archive didn't open: take it out again,
		// so the page and the supervisor agree it isn't there.
		_ = a.o.Hub.RemoveAccount(ctx, id)
		return fmt.Errorf("account %s: its archive did not open", id)
	}
	// A new archive has no socket row until the supervisor starts its
	// child. It has no number either, so it reads as parked and not paired
	// from the start, and the dashboard can ask for a code at once; the
	// child takes the request when it parks the same way. An archive that
	// was here before keeps what its last socket wrote.
	if h, err := queries.HealthOf(ctx, c.DB, id, a.now()); err == nil && h.Socket == "unknown" {
		reason := pairing.ReasonNotPaired
		if err := store.New(c.DB, acc.Policy.Groups, acc.Policy.Media).SetSocket(ctx, "parked", &reason, a.now()); err != nil {
			a.o.Log("[accounts] " + id + ": could not mark it not paired: " + err.Error())
		}
	}
	p := stateOf(r).principal
	stateOf(r).actor = p.Name
	a.o.Log("[accounts] " + p.Name + " added " + id)
	return writeJSON(w, http.StatusCreated, struct {
		Account accountView `json:"account"`
	}{a.viewOf(ctx, c, p)})
}

// removeAccount takes an account out of hub.db and the app. Its row, archive
// and pairing stay, so adding the same id again brings it back. The
// supervisor stops its socket on its next look at hub.db.
//
//	DELETE /app/api/accounts/{id}  { ok: true }
func (a *app) removeAccount(w http.ResponseWriter, r *http.Request, id string) error {
	ctx := r.Context()
	a.addMu.Lock()
	defer a.addMu.Unlock()
	if a.set.Get(id) == nil {
		return writeJSON(w, http.StatusNotFound, codeErr{"not found", "not_found"})
	}
	if err := a.o.Hub.RemoveAccount(ctx, id); err != nil && !errors.Is(err, hubdb.ErrNotFound) {
		return err
	}
	if err := a.syncAccounts(ctx); err != nil {
		a.o.Log("[accounts] sync: " + err.Error())
	}
	p := stateOf(r).principal
	stateOf(r).actor = p.Name
	a.o.Log("[accounts] " + p.Name + " removed " + id)
	return writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// accountSettings is one account's label and whole policy, for the editor.
type accountSettings struct {
	ID     string          `json:"id"`
	Label  string          `json:"label"`
	Policy accounts.Policy `json:"policy"`
}

func settingsOf(acc accounts.Account) accountSettings {
	s := accountSettings{ID: acc.ID, Label: acc.Label, Policy: acc.Policy}
	if s.Policy.Skip == nil {
		s.Policy.Skip = []string{}
	}
	return s
}

// settings reads and changes an account's label and policy (ADR 0012).
// Where its archive lives never changes here. The supervisor starts its
// socket again with the new policy on its next look at hub.db.
//
//	GET   /app/api/accounts/{id}/settings  { account: { id, label, policy } }
//	PATCH /app/api/accounts/{id}/settings  { label?, policy?: { timezone?, businessHours?,
//	                                         quietHours?, media?, skip?, groups?, transcription?, send? } }
//	                                       200 { account: { id, label, policy } }
func (a *app) settings(w http.ResponseWriter, r *http.Request, id string) error {
	ctx := r.Context()
	a.addMu.Lock()
	defer a.addMu.Unlock()
	c := a.set.Get(id)
	if c == nil {
		return writeJSON(w, http.StatusNotFound, codeErr{"not found", "not_found"})
	}
	type answer struct {
		Account accountSettings `json:"account"`
	}
	if r.Method == http.MethodGet {
		return writeJSON(w, http.StatusOK, answer{settingsOf(c.Account)})
	}
	if ct := r.Header.Get("content-type"); !strings.HasPrefix(strings.ToLower(ct), "application/json") {
		return writeJSON(w, http.StatusUnsupportedMediaType, codeErr{"send JSON", "content_type"})
	}
	m := body(r)
	// Start from the account as it is, through its JSON shape, so Parse
	// checks the result exactly as it checks a new account.
	var cur map[string]any
	b, err := json.Marshal(c.Account)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &cur); err != nil {
		return err
	}
	if _, ok := m["label"]; ok {
		label, ok := cleanLabel(m)
		if !ok {
			return writeJSON(w, http.StatusBadRequest, codeErr{"label must be 1 to 64 characters on one line", "invalid_label"})
		}
		cur["label"] = label
	}
	if v, ok := m["policy"]; ok && v != nil {
		p, isObj := v.(map[string]any)
		if !isObj {
			return writeJSON(w, http.StatusBadRequest, codeErr{"policy must be an object", "invalid_policy"})
		}
		policy, _ := cur["policy"].(map[string]any)
		for _, k := range policyKeys {
			if x, ok := p[k]; ok {
				policy[k] = x
			}
		}
	}
	raw, err := json.Marshal(cur)
	if err != nil {
		return err
	}
	acc, err := accounts.Parse(raw)
	if err != nil {
		return writeJSON(w, http.StatusBadRequest, codeErr{strings.TrimPrefix(err.Error(), "account "+id+": "), "invalid_policy"})
	}
	if err := a.o.Hub.UpdateAccount(ctx, acc); err != nil {
		if errors.Is(err, hubdb.ErrNotFound) {
			return writeJSON(w, http.StatusNotFound, codeErr{"not found", "not_found"})
		}
		return err
	}
	if err := a.syncAccounts(ctx); err != nil {
		a.o.Log("[accounts] sync: " + err.Error())
	}
	p := stateOf(r).principal
	stateOf(r).actor = p.Name
	a.o.Log("[accounts] " + p.Name + " changed " + id)
	if c := a.set.Get(id); c != nil {
		acc = c.Account
	}
	return writeJSON(w, http.StatusOK, answer{settingsOf(acc)})
}

// accountsWrite routes the dashboard's account management. A wa-hub token or
// an MCP client gets 404, as for pairing.
func (a *app) accountsWrite(w http.ResponseWriter, r *http.Request, id string, settings bool) error {
	p := stateOf(r).principal
	if p == nil || p.Kind != "access" {
		return notFound(w)
	}
	if r.Method != http.MethodGet && !sameOrigin(r) {
		return fail(w, http.StatusForbidden, "cross-site request")
	}
	if a.o.Hub == nil || a.o.OpenAccount == nil {
		return writeJSON(w, http.StatusServiceUnavailable, codeErr{"managing accounts is not configured", "not_configured"})
	}
	switch {
	case settings:
		return a.settings(w, r, id)
	case id == "":
		return a.addAccount(w, r)
	}
	return a.removeAccount(w, r, id)
}

func (a *app) viewOf(ctx context.Context, c *AccountCtx, p *tokens.Principal) accountView {
	v := accountView{ID: c.Account.ID, Label: c.Account.Label, Scopes: p.Scopes}
	if v.Scopes == nil {
		v.Scopes = []string{}
	}
	v.Policy.Timezone, v.Policy.Media, v.Policy.Groups = c.Account.Policy.Timezone, c.Account.Policy.Media, c.Account.Policy.Groups
	v.Policy.Send = c.Account.Policy.Send
	if h, err := a.healthOf(ctx, c); err != nil {
		v.Health = healthFail{false, err.Error()}
	} else {
		v.Health = h
	}
	if n, err := queries.CountsOf(ctx, c.DB, c.Account.ID, a.now()); err == nil {
		v.Counts = &n
	}
	return v
}
