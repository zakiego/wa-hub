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

// manage is who may reach wa-hub and what the advisor may reach, for the
// dashboard only (ADR 0009). Three lists on one page:
//
//	GET    /app/api/connections          { connections, keys, servers, mcpUrl, advisor }
//	PATCH  /app/api/connections/{id}     { send }       an OAuth grant's write access
//	DELETE /app/api/connections/{id}     revoke one
//	POST   /app/api/keys                 { name, accounts, send?, triage? } -> { key, token }, the token shown once
//	PATCH  /app/api/keys/{id}            { send?, triage? }
//	DELETE /app/api/keys/{id}
//	POST   /app/api/servers              { name, url, auth?, allowWrite? } -> { server, tools, readOnly }
//	PATCH  /app/api/servers/{name}       { enabled?, allowWrite? }
//	POST   /app/api/servers/{name}/test  -> { tools, readOnly }
//	DELETE /app/api/servers/{name}
//
// Everything a client gets starts read-only: an OAuth grant is made with
// the read scope alone (internal/oauth), a key is minted without send
// unless asked, and an MCP server hands the advisor only its read-only
// tools until allowWrite is on.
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
	case segs[0] == "servers":
		if a.o.Hub == nil {
			return fail(w, http.StatusServiceUnavailable, "MCP servers are not configured")
		}
		switch {
		case len(segs) == 1 && m == http.MethodPost:
			return a.saveServer(w, r, who)
		case len(segs) == 2 && id != "" && m == http.MethodPatch:
			in := body(r)
			var enabled, allowWrite *bool
			if v, ok := in["enabled"].(bool); ok {
				enabled = &v
			}
			if v, ok := in["allowWrite"].(bool); ok {
				allowWrite = &v
			}
			if enabled == nil && allowWrite == nil {
				return fail(w, http.StatusBadRequest, "enabled or allowWrite must be true or false")
			}
			if err := a.o.Hub.SetServer(r.Context(), id, enabled, allowWrite); err != nil {
				return notFoundOr(w, err)
			}
			if allowWrite != nil {
				a.o.Log(fmt.Sprintf("[servers] %s allowWrite=%t by %s", id, *allowWrite, who))
			}
			return writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		case len(segs) == 2 && id != "" && m == http.MethodDelete:
			if err := a.o.Hub.DeleteServer(r.Context(), id); err != nil {
				return notFoundOr(w, err)
			}
			a.o.Log("[servers] removed " + id + " by " + who)
			return writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		case len(segs) == 3 && segs[2] == "test" && m == http.MethodPost:
			return a.testServer(w, r, id)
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
	out := map[string]any{"connections": []any{}, "keys": []hubdb.Key{}, "servers": []hubdb.Server{}}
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
		servers, err := a.o.Hub.Servers(ctx)
		if err != nil {
			return err
		}
		out["keys"], out["servers"] = keys, servers
	}
	adv := map[string]any{"on": a.o.Advisor != nil}
	if a.o.Advisor != nil {
		adv["model"] = a.o.Advisor.Model()
	}
	out["advisor"] = adv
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

func (a *app) saveServer(w http.ResponseWriter, r *http.Request, who string) error {
	ctx := r.Context()
	in := body(r)
	v := hubdb.Server{
		Name:       strings.ToLower(textField(in, "name")),
		URL:        textField(in, "url"),
		AuthHeader: textField(in, "auth"),
		Enabled:    true,
		CreatedBy:  who,
	}
	v.AllowWrite, _ = in["allowWrite"].(bool)
	if len(v.URL) > 2000 || len(v.AuthHeader) > 4000 {
		return fail(w, http.StatusBadRequest, "url or auth is too long")
	}
	if err := a.o.Hub.SaveServer(ctx, v); err != nil {
		if errors.Is(err, hubdb.ErrExists) {
			return fail(w, http.StatusConflict, "an MCP server with this name exists; remove it first")
		}
		return fail(w, http.StatusBadRequest, err.Error())
	}
	a.o.Log(fmt.Sprintf("[servers] %s saved %s (%s) allowWrite=%t", who, v.Name, v.URL, v.AllowWrite))
	out := map[string]any{"ok": true}
	if a.o.Advisor != nil {
		// Saved either way; the probe only says whether it answers.
		if saved, err := a.serverNamed(r, v.Name); err == nil && saved != nil {
			if total, ro, err := a.o.Advisor.Probe(ctx, *saved); err != nil {
				out["error"] = err.Error()
			} else {
				out["tools"], out["readOnly"] = total, ro
			}
		}
	}
	return writeJSON(w, http.StatusCreated, out)
}

func (a *app) serverNamed(r *http.Request, name string) (*hubdb.Server, error) {
	all, err := a.o.Hub.Servers(r.Context())
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].Name == name {
			return &all[i], nil
		}
	}
	return nil, nil
}

func (a *app) testServer(w http.ResponseWriter, r *http.Request, name string) error {
	if a.o.Advisor == nil {
		return fail(w, http.StatusServiceUnavailable, "the advisor is not configured")
	}
	v, err := a.serverNamed(r, name)
	if err != nil {
		return err
	}
	if v == nil {
		return fail(w, http.StatusNotFound, "not found")
	}
	total, ro, err := a.o.Advisor.Probe(r.Context(), *v)
	if err != nil {
		return writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
	}
	return writeJSON(w, http.StatusOK, map[string]any{"ok": true, "tools": total, "readOnly": ro})
}
