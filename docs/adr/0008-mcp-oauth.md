# 0008: OAuth for MCP clients

Date: 2026-11-19. Status: accepted. Builds on 0004.

## Context

claude.ai's custom connector takes only a URL. It can't send `Authorization: Bearer wah_...`, so the bearer tokens from 0004 can't connect Claude on the web, phone or desktop. The MCP spec's answer is OAuth 2.1: the server says where to sign in, the client registers itself, the person approves, and the client gets its own token. 0004 named this as a later phase.

## Decision

wa-hub is its own OAuth 2.1 authorization server, for `/mcp` only, in `internal/oauth`. No library: the flow is small and the Go standard library covers it.

- Discovery: `/.well-known/oauth-protected-resource[/mcp]` (RFC 9728) and `/.well-known/oauth-authorization-server` (RFC 8414). The issuer is the origin, so there's no path-inserted form to serve. `/mcp`'s 401 carries `resource_metadata`.
- Open dynamic client registration at `/oauth/register` (RFC 7591). Redirects must be https, http on loopback, or an app scheme. Clients that never get a grant are dropped after a week (clients cache their id), and at 500 clients the oldest of those make room for a new one. The consent page warns when the redirect isn't https on claude.ai or claude.com, or loopback.
- The consent page is `/app/oauth/authorize`, under the Cloudflare Access app that already guards `/app`, so Access does the sign-in. The handler checks the Access identity again, like `/app/api`. It's server-rendered by Go, not a dashboard route, so the authorize query never passes through the client router. The person picks which accounts the client reads. The scope is `read` only; MCP has no write tools.
- Authorization code with PKCE S256, required. Codes live 5 minutes and work once; a second use revokes what the first one got. Access tokens live an hour, refresh tokens 30 days and rotate on every use. All are opaque random strings (`wao_at_`, `wao_rt_`, `wao_ac_`), stored as SHA-256, so revoking is a row update.
- OAuth tokens work on `/mcp` alone. `/v1` keeps 0004's tokens only.
- State is one SQLite file, `DATA_DIR/oauth.db`, on a new volume `wa-hub_app-data`. Not Lumbung: it's the app's own small table set, it needs no backup beyond "reconnect", and keeping it local avoids a third Lumbung token.
- The dashboard's Status page lists grants in force (`GET /app/api/connections`) with a revoke button (`DELETE /app/api/connections/{id}`), and shows the URL to paste.
- `WA_HUB_PUBLIC_URL` pins the origin in metadata; without it the origin comes from the request, for dev. `WA_HUB_OAUTH=off` turns it all off. OAuth is on only when Access (or the dev identity) is, since the consent page needs someone signed in.

## Consequences

Claude connects with `https://wa-hub.zakiego.com/mcp` and no secret, and every connected client shows up on the Status page where it can be cut off. A lost `wa-hub_app-data` volume only means reconnecting each client. Bearer tokens from 0004 keep working for vorneo's Worker and scripts.

The Access app must keep covering `/app` and must not cover `/.well-known`, `/oauth` or `/mcp`: claude.ai calls those from its servers.
