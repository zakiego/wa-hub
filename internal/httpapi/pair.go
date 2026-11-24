package httpapi

import (
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/pairing"
	"github.com/zakiego/wa-hub/internal/queries"
)

// pair is relinking a parked account from the dashboard (internal/pairing).
// Dashboard only: a wa-hub token or an MCP client gets 404, so neither can
// start a pairing or read a code.
//
//	GET    /app/api/accounts/{account}/pair    { pair, relinkable, socket, previous, now }
//	POST   /app/api/accounts/{account}/pair    { phone, newNumber? }  201 { pair, now }
//	DELETE /app/api/accounts/{account}/pair?id=  { ok: true }, 404 when not in flight
//
// A POST is refused (409, with a code the dashboard reads) unless the socket
// is parked for a reason a pairing fixes or a request is already in flight
// (it is then replaced), when the number differs from the one the archive
// holds and newNumber isn't set, and when another account holds the number
// or is pairing it: never two of ours on one number.
func (a *app) pair(w http.ResponseWriter, r *http.Request, c *AccountCtx) error {
	st := stateOf(r)
	if st.principal == nil || st.principal.Kind != "access" {
		return notFound(w)
	}
	switch r.Method {
	case http.MethodGet:
		return a.pairState(w, r, c)
	case http.MethodPost, http.MethodDelete:
		if !sameOrigin(r) {
			return fail(w, http.StatusForbidden, "cross-site request")
		}
		st.actor = st.principal.Name
		if r.Method == http.MethodPost {
			return a.pairStart(w, r, c, st.actor)
		}
		return a.pairCancel(w, r, c)
	}
	return notFound(w)
}

// sameOrigin refuses a write a browser sent from another site, as the OAuth
// consent page does: Sec-Fetch-Site first, then Origin against the host.
// Neither header means a client that is not a browser, which carries no
// Access cookie for a forged request to ride on.
func sameOrigin(r *http.Request) bool {
	if site := r.Header.Get("sec-fetch-site"); site != "" {
		return site == "same-origin"
	}
	if o := r.Header.Get("origin"); o != "" {
		u, err := url.Parse(o)
		return err == nil && u.Host == r.Host
	}
	return true
}

// pairMu makes the check that no other account holds a number and the write
// of the request one step: the accounts are separate databases, but one app
// process serves them all.
var pairMu sync.Mutex

type pairErr struct {
	Error    string  `json:"error"`
	Code     string  `json:"code"`
	Previous *string `json:"previous,omitempty"`
}

func (a *app) pairState(w http.ResponseWriter, r *http.Request, c *AccountCtx) error {
	ctx := r.Context()
	t := a.now()
	h, err := queries.HealthOf(ctx, c.DB, c.Account.ID, t)
	if err != nil {
		return err
	}
	// Reading ends a request past its deadline, so its number goes even
	// while the ingest is down.
	p, err := pairing.Sweep(ctx, c.DB, c.Account.ID, t)
	if err != nil {
		return err
	}
	prev, err := previousNumber(r, c.DB, c.Account.ID)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, struct {
		Pair       *pairing.Request `json:"pair"`
		Relinkable bool             `json:"relinkable"`
		Socket     string           `json:"socket"`
		Previous   *string          `json:"previous"`
		Now        int64            `json:"now"`
	}{p, pairing.Relinkable(h.Socket, h.Detail), h.Socket, prev, t})
}

// previousNumber is the number the archive was paired with, digits, or nil.
func previousNumber(r *http.Request, q db.Sql, account string) (*string, error) {
	row, err := q.Get(r.Context(), "SELECT me_wa_id FROM accounts WHERE id = ?", account)
	if err != nil {
		return nil, err
	}
	return db.StrP(row, "me_wa_id"), nil
}

func (a *app) pairStart(w http.ResponseWriter, r *http.Request, c *AccountCtx, actor string) error {
	ctx := r.Context()
	t := a.now()
	if ct := r.Header.Get("content-type"); !strings.HasPrefix(strings.ToLower(ct), "application/json") {
		return writeJSON(w, http.StatusUnsupportedMediaType, pairErr{"send JSON", "content_type", nil})
	}
	m := body(r)
	phone, err := pairing.NormalizePhone(textField(m, "phone"))
	if err != nil {
		return writeJSON(w, http.StatusBadRequest, pairErr{err.Error(), "phone", nil})
	}
	newNumber, _ := m["newNumber"].(bool)
	pairMu.Lock()
	defer pairMu.Unlock()

	h, err := queries.HealthOf(ctx, c.DB, c.Account.ID, t)
	if err != nil {
		return err
	}
	cur, err := pairing.Sweep(ctx, c.DB, c.Account.ID, t)
	if err != nil {
		return err
	}
	if !pairing.Relinkable(h.Socket, h.Detail) && !cur.Active() {
		return writeJSON(w, http.StatusConflict, pairErr{"this account is not waiting to be linked", "not_relinkable", nil})
	}
	prev, err := previousNumber(r, c.DB, c.Account.ID)
	if err != nil {
		return err
	}
	if prev != nil && *prev != phone && !newNumber {
		return writeJSON(w, http.StatusConflict, pairErr{"this archive was linked to another number", "number_differs", prev})
	}
	for i := range a.o.Accounts {
		o := &a.o.Accounts[i]
		if o.Account.ID == c.Account.ID {
			continue
		}
		busy, err := holdsNumber(r, o, phone, t)
		if err != nil {
			return err
		}
		if busy {
			return writeJSON(w, http.StatusConflict, pairErr{"account " + o.Account.ID + " already uses this number", "number_in_use", nil})
		}
	}
	p, err := pairing.Create(ctx, c.DB, c.Account.ID, phone, actor, t)
	if err != nil {
		return err
	}
	a.o.Log("[pair] " + c.Account.ID + ": pairing requested by " + actor + " for " + pairing.Masked(phone))
	return writeJSON(w, http.StatusCreated, struct {
		Pair *pairing.Request `json:"pair"`
		Now  int64            `json:"now"`
	}{p, t})
}

// holdsNumber reports whether account o is linked to phone, or pairing it.
func holdsNumber(r *http.Request, o *AccountCtx, phone string, now int64) (bool, error) {
	prev, err := previousNumber(r, o.DB, o.Account.ID)
	if err != nil {
		return false, err
	}
	if prev != nil && *prev == phone {
		return true, nil
	}
	p, err := pairing.Sweep(r.Context(), o.DB, o.Account.ID, now)
	if err != nil {
		return false, err
	}
	return p.Active() && p.Phone != nil && *p.Phone == phone, nil
}

func (a *app) pairCancel(w http.ResponseWriter, r *http.Request, c *AccountCtx) error {
	id, _ := query(r, "id")
	if id == "" {
		return fail(w, http.StatusBadRequest, "id is required")
	}
	ok, err := pairing.Cancel(r.Context(), c.DB, c.Account.ID, id, a.now())
	if err != nil {
		return err
	}
	if !ok {
		return fail(w, http.StatusNotFound, "not found")
	}
	a.o.Log("[pair] " + c.Account.ID + ": pairing cancelled by " + stateOf(r).actor)
	return writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
