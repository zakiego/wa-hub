package httpapi

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/hubdb"
	"github.com/zakiego/wa-hub/internal/jsstr"
	"github.com/zakiego/wa-hub/internal/tokens"
)

// manage is who may reach wa-hub, for the dashboard only (ADR 0009). Two
// lists on one page:
//
//	GET    /app/api/connections          { connections, keys, mcpUrl }
//	PATCH  /app/api/connections/{id}     { send }       an OAuth grant's write access
//	DELETE /app/api/connections/{id}     revoke one
//	POST   /app/api/keys                 { name, accounts, send?, triage? } -> { key, token }, the token shown once
//	PATCH  /app/api/keys/{id}            { send?, triage? }
//	DELETE /app/api/keys/{id}
//
// Everything a client gets starts read-only: an OAuth grant is made with
// the read scope alone (internal/oauth), and a key is minted without send
// unless asked.
func (a *app) manage(w http.ResponseWriter, r *http.Request, segs []string) error {
	who := stateOf(r).principal.Name
	id := ""
	if len(segs) >= 2 {
		id = segs[1]
	}
	m := r.Method
	switch {
	case segs[0] == "connections" && len(segs) == 1 && m == http.MethodGet:
		return a.listConnections(w, r)
	case segs[0] == "connections" && len(segs) == 2 && id != "":
		if a.oauth == nil {
			return fail(w, http.StatusServiceUnavailable, "OAuth is not configured")
		}
		switch m {
		case http.MethodDelete:
			ok, err := a.o.OAuth.RevokeGrant(r.Context(), id, a.now())
			if err != nil {
				return err
			}
			if !ok {
				return fail(w, http.StatusNotFound, "not found")
			}
			a.o.Log("[oauth] revoked grant " + id + " by " + who)
			return writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		case http.MethodPatch:
			send, ok := body(r)["send"].(bool)
			if !ok {
				return fail(w, http.StatusBadRequest, "send must be true or false")
			}
			scopes := []string{tokens.ScopeRead}
			if send {
				scopes = append(scopes, tokens.ScopeSend)
			}
			found, err := a.o.OAuth.SetGrantScopes(r.Context(), id, scopes)
			if err != nil {
				return err
			}
			if !found {
				return fail(w, http.StatusNotFound, "not found")
			}
			a.o.Log(fmt.Sprintf("[oauth] grant %s scopes set to %s by %s", id, strings.Join(scopes, ","), who))
			return writeJSON(w, http.StatusOK, map[string]any{"ok": true, "scopes": scopes})
		}
	case segs[0] == "keys":
		if a.o.Hub == nil {
			return fail(w, http.StatusServiceUnavailable, "API keys are not configured")
		}
		switch {
		case len(segs) == 1 && m == http.MethodPost:
			return a.createKey(w, r, who)
		case len(segs) == 2 && id != "" && m == http.MethodPatch:
			return a.patchKey(w, r, id, who)
		case len(segs) == 2 && id != "" && m == http.MethodDelete:
			if err := a.o.Hub.RevokeKey(r.Context(), id); err != nil {
				return notFoundOr(w, err)
			}
			a.o.Log("[keys] revoked " + id + " by " + who)
			return writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		}
	}
	return notFound(w)
}

func notFoundOr(w http.ResponseWriter, err error) error {
	if errors.Is(err, hubdb.ErrNotFound) {
		return fail(w, http.StatusNotFound, "not found")
	}
	return err
}

func (a *app) listConnections(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	out := map[string]any{"connections": []any{}, "keys": []hubdb.Key{}}
	if a.oauth == nil && a.o.Hub == nil {
		return fail(w, http.StatusServiceUnavailable, "OAuth is not configured")
	}
	if a.oauth != nil {
		grants, err := a.o.OAuth.Grants(ctx, a.now())
		if err != nil {
			return err
		}
		out["connections"] = grants
		out["mcpUrl"] = a.oauth.Resource(r)
	}
	if a.o.Hub != nil {
		keys, err := a.o.Hub.Keys(ctx)
		if err != nil {
			return err
		}
		out["keys"] = keys
	}
	return writeJSON(w, http.StatusOK, out)
}

// keyAccounts reads the accounts a key is for: a list of known ids, or "*".
func (a *app) keyAccounts(v any) ([]string, bool) {
	if s, ok := v.(string); ok && s == "*" {
		return []string{"*"}, true
	}
	list, ok := v.([]any)
	if !ok || len(list) == 0 {
		return nil, false
	}
	var out []string
	for _, item := range list {
		id, ok := item.(string)
		if !ok || !accounts.IDRe.MatchString(id) || a.set.Get(id) == nil {
			return nil, false
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out, true
}

func scopesOf(in map[string]any, have []string) []string {
	want := slices.Clone(have)
	set := func(scope string, key string) {
		v, ok := in[key].(bool)
		if !ok {
			return
		}
		want = slices.DeleteFunc(want, func(s string) bool { return s == scope })
		if v {
			want = append(want, scope)
		}
	}
	set(tokens.ScopeSend, "send")
	set(tokens.ScopeTriage, "triage")
	return want
}

func (a *app) createKey(w http.ResponseWriter, r *http.Request, who string) error {
	in := body(r)
	name := textField(in, "name")
	if name == "" || jsstr.Len(name) > 60 {
		return fail(w, http.StatusBadRequest, "name is 1 to 60 characters")
	}
	accs, ok := a.keyAccounts(in["accounts"])
	if !ok {
		return fail(w, http.StatusBadRequest, `accounts is a list of account ids, or "*"`)
	}
	token, key, err := a.o.Hub.CreateKey(r.Context(), name, accs, scopesOf(in, nil), who)
	if err != nil {
		return err
	}
	a.o.Log(fmt.Sprintf("[keys] %s made %s (%s): accounts %s; scopes %s", who, key.ID, name, strings.Join(key.Accounts, ","), strings.Join(key.Scopes, ",")))
	return writeJSON(w, http.StatusCreated, map[string]any{"key": key, "token": token})
}

func (a *app) patchKey(w http.ResponseWriter, r *http.Request, id, who string) error {
	ctx := r.Context()
	keys, err := a.o.Hub.Keys(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(keys, func(k hubdb.Key) bool { return k.ID == id })
	if i < 0 {
		return fail(w, http.StatusNotFound, "not found")
	}
	in := body(r)
	if _, ok := in["send"].(bool); !ok {
		if _, ok := in["triage"].(bool); !ok {
			return fail(w, http.StatusBadRequest, "send or triage must be true or false")
		}
	}
	scopes := scopesOf(in, keys[i].Scopes)
	if err := a.o.Hub.SetKeyScopes(ctx, id, scopes); err != nil {
		return notFoundOr(w, err)
	}
	a.o.Log(fmt.Sprintf("[keys] %s scopes set to %s by %s", id, strings.Join(scopes, ","), who))
	return writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
