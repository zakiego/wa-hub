// Which paths on wa-hub.zakiego.com belong to the app on the server (through
// the tunnel) and which to the static site on Cloudflare Pages.
//
// The app owns:
//   /app/*            the dashboard, its API and the OAuth consent page
//   /v1/*             the REST API
//   /api/v1/*         the changes feed
//   /mcp              the MCP server (streamable HTTP)
//   /livez, /health   the healthchecks
//   /oauth/*          OAuth registration, tokens and revocation for MCP clients
//   /.well-known/*    OAuth discovery for MCP clients like claude.ai
//
// Everything else ("/", /docs, /_next, /og, /api/search, robots.txt...) is the site.
const APP_PREFIXES = ["/app", "/v1", "/api/v1", "/mcp", "/livez", "/health", "/oauth", "/.well-known"]

const underAny = (pathname: string, prefixes: string[]) =>
  prefixes.some((p) => pathname === p || pathname.startsWith(`${p}/`))

export function isAppPath(pathname: string): boolean {
  return underAny(pathname, APP_PREFIXES)
}
