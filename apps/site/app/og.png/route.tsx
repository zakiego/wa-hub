import { ogImage } from "@/lib/og"
import { headline } from "@/lib/shared"

// Exported as out/og.png, so it's served with an image/png content type.
export const dynamic = "force-static"

export function GET() {
  return ogImage({
    title: headline,
    description: "Self-hosted. Every chat over REST, MCP and a dashboard.",
  })
}
