import type { MetadataRoute } from "next"
import { siteUrl } from "@/lib/shared"

export const dynamic = "force-static"

export default function robots(): MetadataRoute.Robots {
  return {
    // The API and MCP share the app's host, and neither is pages.
    rules: [{ userAgent: "*", allow: "/", disallow: ["/v1/", "/mcp", "/api/v1/", "/oauth/"] }],
    sitemap: `${siteUrl}/sitemap.xml`,
  }
}
