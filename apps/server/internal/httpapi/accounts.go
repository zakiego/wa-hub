package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/mcpserver"
	"github.com/zakiego/wa-hub/internal/oauth"
	"github.com/zakiego/wa-hub/internal/pairing"
	"github.com/zakiego/wa-hub/internal/queries"
	"github.com/zakiego/wa-hub/internal/store"
	"github.com/zakiego/wa-hub/internal/tokens"
)

// AccountSet is the accounts the app serves. The dashboard adds to it and
// takes from it while the app runs (ADR 0010), so every reader takes a
// snapshot through List or Get rather than keeping the slice.
type AccountSet struct {
	mu   sync.RWMutex
	list []*AccountCtx
	byID map[string]*AccountCtx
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

func (s *AccountSet) add(c AccountCtx) *AccountCtx {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := &c
	s.list = append(s.list, p)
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

// errTaken is an id, database or bucket another account holds.
var errTaken = errors.New("taken")

// addAccount makes a new account from the dashboard (ADR 0010): it opens the
// account's archive, writes it to the added-accounts file and serves it at
// once. The ingest supervisor starts its socket on its next look at the file;
// the socket parks as not paired until the dashboard pairs it.
//
//	POST /app/api/accounts  { label, id?, policy?: { send?, advisor?, media?, groups?, timezone? } }
//	                        201 { account }, the shape GET /app/api/accounts lists
func (a *app) addAccount(w http.ResponseWriter, r *http.Request) error {
	if a.o.Added == nil || a.o.OpenAccount == nil {
		return writeJSON(w, http.StatusServiceUnavailable, codeErr{"adding accounts is not configured", "not_configured"})
	}
	if ct := r.Header.Get("content-type"); !strings.HasPrefix(strings.ToLower(ct), "application/json") {
		return writeJSON(w, http.StatusUnsupportedMediaType, codeErr{"send JSON", "content_type"})
	}
	m := body(r)
	rawLabel, _ := m["label"].(string)
	label := strings.TrimSpace(rawLabel)
	if label == "" || utf8.RuneCountInString(label) > maxLabel || strings.ContainsAny(label, "\r\n\t") {
		return writeJSON(w, http.StatusBadRequest, codeErr{"label must be 1 to 64 characters on one line", "invalid_label"})
	}
	explicit := ""
	if v, ok := m["id"]; ok && v != nil {
		s, isStr := v.(string)
		if !isStr || !accounts.IDRe.MatchString(s) || s == accounts.SupervisorID {
			return writeJSON(w, http.StatusBadRequest, codeErr{"id must be 1 to 32 lowercase letters, digits and dashes, starting and ending with a letter or digit", "invalid_id"})
		}
		explicit = s
	}
	policy := map[string]any{
		"media":   accounts.MediaOnDemand,
		"skip":    []string{"video"},
		"groups":  true,
		"send":    true,
		"advisor": false,
	}
	if v, ok := m["policy"]; ok && v != nil {
		p, isObj := v.(map[string]any)
		if !isObj {
			return writeJSON(w, http.StatusBadRequest, codeErr{"policy must be an object", "invalid_policy"})
		}
		for _, k := range []string{"send", "advisor", "media", "groups", "timezone"} {
			if x, ok := p[k]; ok && x != nil {
				policy[k] = x
			}
		}
	}

	a.addMu.Lock()
	defer a.addMu.Unlock()
	live := a.set.configs()
	conflicts := func(id string) bool {
		return accounts.Conflict(accounts.Account{ID: id, Database: "wa-" + id, Bucket: "wa-" + id}, live) != nil
	}
	id := explicit
	if id == "" {
		base := accounts.Slug(label)
		if base == "" {
			base = "account"
		}
		// A slug never lands on an id whose data is still on disk from an
		// account removed earlier: that archive and pairing belong to
		// another number. Naming the id on purpose brings it back.
		id = accounts.FreeID(base, func(id string) bool {
			return conflicts(id) || (a.o.HasData != nil && a.o.HasData(id))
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
	acc.Added = true
	if err := accounts.Conflict(acc, live); err != nil {
		return writeJSON(w, http.StatusConflict, codeErr{"account " + id + " already exists", "id_taken"})
	}

	ctx := r.Context()
	c, err := a.o.OpenAccount(ctx, acc)
	if err != nil {
		return err
	}
	err = a.o.Added.Add(acc, func(existing []accounts.Account) error {
		if accounts.Conflict(acc, existing) != nil {
			return errTaken
		}
		return nil
	})
	if err != nil {
		c.DB.Close()
		if errors.Is(err, errTaken) {
			return writeJSON(w, http.StatusConflict, codeErr{"account " + id + " already exists", "id_taken"})
		}
		return err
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
	c.Account = acc
	added := a.set.add(c)
	p := stateOf(r).principal
	stateOf(r).actor = p.Name
	a.o.Log("[accounts] " + p.Name + " added " + id)
	return writeJSON(w, http.StatusCreated, struct {
		Account accountView `json:"account"`
	}{a.viewOf(ctx, added, p)})
}

// removeAccount takes an account added from the dashboard out of the
// added-accounts file and the app. Its archive and pairing stay on disk, so
// adding the same id again brings it back. The supervisor stops its socket
// on its next look at the file. Accounts from accounts.json are config and
// stay.
//
//	DELETE /app/api/accounts/{id}  { ok: true }
func (a *app) removeAccount(w http.ResponseWriter, r *http.Request, id string) error {
	if a.o.Added == nil {
		return writeJSON(w, http.StatusServiceUnavailable, codeErr{"adding accounts is not configured", "not_configured"})
	}
	a.addMu.Lock()
	defer a.addMu.Unlock()
	c := a.set.Get(id)
	if c == nil {
		return writeJSON(w, http.StatusNotFound, codeErr{"not found", "not_found"})
	}
	if !c.Account.Added {
		return writeJSON(w, http.StatusConflict, codeErr{"account " + id + " is in accounts.json; remove it there", "not_removable"})
	}
	if _, err := a.o.Added.Remove(id); err != nil {
		return err
	}
	a.set.remove(id)
	delay := a.o.CloseDelay
	if delay <= 0 {
		delay = defaultCloseDelay
	}
	time.AfterFunc(delay, func() { c.DB.Close() })
	p := stateOf(r).principal
	stateOf(r).actor = p.Name
	a.o.Log("[accounts] " + p.Name + " removed " + id)
	return writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// accountsWrite routes the dashboard's account writes. A wa-hub token or an
// MCP client gets 404, as for pairing.
func (a *app) accountsWrite(w http.ResponseWriter, r *http.Request, id string) error {
	p := stateOf(r).principal
	if p == nil || p.Kind != "access" {
		return notFound(w)
	}
	if !sameOrigin(r) {
		return fail(w, http.StatusForbidden, "cross-site request")
	}
	if id == "" {
		return a.addAccount(w, r)
	}
	return a.removeAccount(w, r, id)
}

func (a *app) viewOf(ctx context.Context, c *AccountCtx, p *tokens.Principal) accountView {
	v := accountView{ID: c.Account.ID, Label: c.Account.Label, Added: c.Account.Added, Scopes: p.Scopes}
	if v.Scopes == nil {
		v.Scopes = []string{}
	}
	v.Policy.Timezone, v.Policy.Media, v.Policy.Groups = c.Account.Policy.Timezone, c.Account.Policy.Media, c.Account.Policy.Groups
	v.Policy.Send = c.Account.Policy.Send
	// The advisor is the dashboard's: a token never sees it as on.
	v.Policy.Advisor = c.Account.Policy.Advisor && a.o.Advisor != nil && p.Kind == "access"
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
