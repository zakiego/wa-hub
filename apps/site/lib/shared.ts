import { createGetUrl } from "fumadocs-core/source"

export const appName = "wa-hub"
export const siteUrl = "https://wa-hub.zakiego.com"
export const githubUrl = "https://github.com/zakiego/wa-hub"
export const headline = "Every WhatsApp number you run in one inbox you host"
export const siteDescription =
  "A self-hosted WhatsApp archive for several numbers. It keeps every chat and serves it over a REST API, an MCP server and a dashboard where you read and answer."
export const siteImage = {
  url: "/og.png?v=1",
  width: 1200,
  height: 630,
  alt: `wa-hub: ${headline}`,
}
export const docsRoute = "/docs"
export const docsImageRoute = "/og/docs"
export const docsContentRoute = "/llms.mdx/docs"

const getContentUrl = createGetUrl(docsContentRoute)

export function getPageMarkdownUrl(page: { slugs: string[]; locale?: string }) {
  const segments = [...page.slugs, "content.md"]
  return { segments, url: getContentUrl(segments, page.locale) }
}

const getImageUrl = createGetUrl(docsImageRoute)

export function getPageImageUrl(page: { slugs: string[]; locale?: string }) {
  const segments = [...page.slugs, "image.png"]
  return { segments, url: getImageUrl(segments, page.locale) }
}
