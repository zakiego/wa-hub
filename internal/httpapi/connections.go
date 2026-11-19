package httpapi

import (
	"net/http"
	"strings"
)

// connections lists and revokes the OAuth grants (MCP clients signed in
// through the consent page), for the dashboard.
//
//	GET    /app/api/connections        { connections: [...], mcpUrl }
//	DELETE /app/api/connections/{id}   { ok: true }, 404 when not in force
func (a *app) connections(w http.ResponseWriter, r *http.Request, path string) error {
	if a.oauth == nil {
		return fail(w, http.StatusServiceUnavailable, "OAuth is not configured")
	}
	id := strings.TrimPrefix(strings.TrimPrefix(path, "/app/api/connections"), "/")
	switch {
	case id == "" && r.Method == http.MethodGet:
		grants, err := a.o.OAuth.Grants(r.Context(), a.now())
		if err != nil {
			return err
		}
		return writeJSON(w, http.StatusOK, map[string]any{"connections": grants, "mcpUrl": a.oauth.Resource(r)})
	case id != "" && !strings.Contains(id, "/") && r.Method == http.MethodDelete:
		ok, err := a.o.OAuth.RevokeGrant(r.Context(), id, a.now())
		if err != nil {
			return err
		}
		if !ok {
			return fail(w, http.StatusNotFound, "not found")
		}
		a.o.Log("[oauth] revoked grant " + id + " by " + stateOf(r).principal.Name)
		return writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
	return notFound(w)
}
