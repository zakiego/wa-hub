import { describe, expect, it } from "vitest"
import { isAppPath } from "./routing.ts"

describe("isAppPath", () => {
  it("sends the app's paths to the origin", () => {
    for (const p of [
      "/app",
      "/app/",
      "/app/assets/index-abc.js",
      "/app/api/accounts",
      "/app/oauth/authorize",
      "/v1/accounts",
      "/v1/accounts/personal/chats/12/messages",
      "/api/v1/changes",
      "/mcp",
      "/livez",
      "/health",
      "/health/personal",
      "/oauth/register",
      "/oauth/token",
      "/.well-known/oauth-protected-resource",
      "/.well-known/oauth-protected-resource/mcp",
      "/.well-known/oauth-authorization-server",
    ]) {
      expect(isAppPath(p), p).toBe(true)
    }
  })

  it("serves everything else from the site", () => {
    for (const p of ["/", "/docs", "/docs/mcp", "/docs/api", "/_next/static/x.js", "/og.png", "/robots.txt", "/sitemap.xml", "/llms.txt", "/api/search", "/apple-icon.png", "/v10", "/mcpx", "/healthz", "/application"]) {
      expect(isAppPath(p), p).toBe(false)
    }
  })
})
